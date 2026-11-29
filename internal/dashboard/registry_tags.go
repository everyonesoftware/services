package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"services/internal/groups"
	"services/internal/updates"
)

const maxPendingPublicationRepositories = 512

type runningRegistryImage struct {
	key, repository string
	digests         []string
}

func registryTagIdentity(c groups.Container) runningRegistryImage {
	if c.ID == "" || !immutableImageID.MatchString(c.ImageID) || c.State != "running" || c.MonitorStatus == "missing" {
		return runningRegistryImage{}
	}
	repository, digests := updates.GHCRRepositoryDigests(c.Image, c.RepoDigests)
	if len(digests) == 0 {
		return runningRegistryImage{}
	}
	slices.Sort(digests)
	key := digestID(c.Image + "\x00" + c.ImageID + "\x00" + strings.Join(digests, "\x00"))
	return runningRegistryImage{key: key, repository: repository, digests: digests}
}

func (s *Server) liveRegistryTagContainers(ctx context.Context) ([]groups.Container, error) {
	if live, ok := s.actionSource.(interface {
		ContainersContext(context.Context) ([]groups.Container, error)
	}); ok {
		return live.ContainersContext(ctx)
	}
	return s.actionContainers()
}

func (s *Server) attachRegistryTags(containers []groups.Container) {
	for i := range containers {
		c := &containers[i]
		c.RegistryTags = nil
		if key := registryTagIdentity(*c).key; key != "" {
			if result, ok := s.registryTagCache.get(key); ok {
				c.RegistryTags = &result
			}
		}
	}
}

type registryTagSweepRequest struct {
	scheduled    bool
	observed     []groups.Container
	repositories map[string]struct{} // nil means all projects
}

// PollRegistryTags starts from the update monitor's fresh Engine observation.
func (s *Server) PollRegistryTags(ctx context.Context, observed []groups.Container) {
	s.checkRegistryTags(ctx, registryTagSweepRequest{scheduled: true, observed: observed})
}

// Coalesce concurrent requests. Tag discovery is optional and may finish after
// the update response; inventory polling reads the results once committed.
func (s *Server) queueRegistryTags(ctx context.Context) {
	select {
	case s.registryTagQueue <- struct{}{}:
		go func() {
			defer func() { <-s.registryTagQueue }()
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
			defer cancel()
			s.checkRegistryTags(ctx, registryTagSweepRequest{})
		}()
	default:
	}
}

// Keep repository notifications separate from the all-project queue. Notices
// arriving during a sweep are coalesced into the next batch, not dropped.
func (s *Server) queuePublishedRegistryTags(repository string) {
	if s.source == nil && s.actionSource == nil {
		return
	}
	s.publicationTagsMu.Lock()
	defer s.publicationTagsMu.Unlock()
	if s.publicationTagsPending == nil {
		s.publicationTagsPending = make(map[string]struct{})
	}
	// Bound pending work; the normal scheduled scan remains the fallback.
	if len(s.publicationTagsPending) < maxPendingPublicationRepositories {
		s.publicationTagsPending[repository] = struct{}{}
	}
	if !s.publicationTagsActive {
		s.publicationTagsActive = true
		go s.refreshPublishedRegistryTags()
	}
}

func (s *Server) refreshPublishedRegistryTags() {
	for {
		s.publicationTagsMu.Lock()
		batch := s.publicationTagsPending
		s.publicationTagsPending = nil
		if len(batch) == 0 {
			s.publicationTagsActive = false
			s.publicationTagsMu.Unlock()
			return
		}
		s.publicationTagsMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		s.checkRegistryTags(ctx, registryTagSweepRequest{repositories: batch})
		cancel()
	}
}

func (s *Server) checkRegistryTags(ctx context.Context, request registryTagSweepRequest) {
	startedAt := time.Now()
	if !request.scheduled {
		select {
		case s.registryTagSweep <- struct{}{}:
		case <-ctx.Done():
			return
		}
	} else {
		select {
		case s.registryTagSweep <- struct{}{}:
		default:
			return
		}
	}
	defer func() { <-s.registryTagSweep }()
	sweep, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	containers := request.observed
	if !request.scheduled {
		var err error
		containers, err = s.liveRegistryTagContainers(sweep)
		if err != nil {
			return
		}
	}
	type scan struct {
		key, reference string
		digests        []string
		ids            []string
		attempted      bool
		result         groups.RegistryTags
	}
	byKey := make(map[string]*scan)
	attempts := make(map[string]time.Time)
	var jobs []*scan
	for _, c := range containers {
		image := registryTagIdentity(c)
		key := image.key
		if key == "" {
			continue
		}
		attempts[key] = s.registryTagAttempts[key]
		if request.repositories != nil {
			if _, requested := request.repositories[image.repository]; !requested {
				continue
			}
		}
		if saved, ok := s.registryTagCache.get(key); ok && (saved.CheckedAt.After(startedAt) || (request.scheduled && startedAt.Sub(saved.CheckedAt) < 6*time.Hour)) {
			continue
		}
		job := byKey[key]
		if job == nil {
			job = &scan{key: key, reference: c.Image, digests: image.digests}
			byKey[key] = job
			jobs = append(jobs, job)
		}
		job.ids = append(job.ids, c.ID)
	}
	// Put never-attempted and least-recently-attempted images first, even
	// when an earlier lookup failed. Keep history only for current images.
	slices.SortStableFunc(jobs, func(a, b *scan) int { return attempts[a.key].Compare(attempts[b.key]) })
	queue := make(chan *scan, len(jobs))
	for _, job := range jobs {
		queue <- job
	}
	close(queue)
	var workers sync.WaitGroup
	for range min(2, len(jobs)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for job := range queue {
				select {
				case s.registryTagRequests <- struct{}{}:
				case <-sweep.Done():
					return
				}
				// The caller can observe its cancellation before it propagates
				// to the sweep timeout context. Don't start another lookup then.
				if ctx.Err() == nil && sweep.Err() == nil {
					job.attempted = true
					job.result, _ = s.lookupRegistryTagResult(sweep, job.reference, job.digests)
				}
				<-s.registryTagRequests
			}
		}()
	}
	workers.Wait()
	for _, job := range jobs {
		if job.attempted {
			attempts[job.key] = startedAt
		}
	}
	s.registryTagAttempts = attempts
	jobs = slices.DeleteFunc(jobs, func(job *scan) bool { return job.result.CheckedAt.IsZero() })
	if len(jobs) == 0 || ctx.Err() != nil {
		return
	}
	// Validate against a fresh Engine read, including after the sweep budget expires.
	verify, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	latest, err := s.liveRegistryTagContainers(verify)
	if err != nil || verify.Err() != nil {
		return
	}
	liveKeys := make(map[string]string)
	for _, job := range jobs {
		for _, id := range job.ids {
			liveKeys[id] = ""
		}
	}
	for _, c := range latest {
		if _, requested := liveKeys[c.ID]; requested {
			liveKeys[c.ID] = registryTagIdentity(c).key
		}
	}
	results := make(map[string]groups.RegistryTags)
	for _, job := range jobs {
		for _, id := range job.ids {
			if liveKeys[id] == job.key {
				results[job.key] = job.result
				break
			}
		}
	}
	if err := s.registryTagCache.save(results); err != nil {
		log.Printf("Could not save registry tag cache: %v", err)
	}
}

func (s *Server) lookupRegistryTagResult(ctx context.Context, reference string, digests []string) (groups.RegistryTags, error) {
	checkedAt := time.Now().UTC()
	tags, complete, err := s.registryTagsLookup(ctx, reference, digests)
	if err != nil {
		return groups.RegistryTags{}, err
	}
	if tags == nil {
		tags = []string{}
	}
	return groups.RegistryTags{Tags: tags, Complete: complete, CheckedAt: checkedAt}, nil
}

func (s *Server) refreshRegistryTags(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.sameOriginAllowed(r) {
		http.Error(w, "Cross-origin action rejected", http.StatusForbidden)
		return
	}
	var intent struct {
		Reference      string `json:"reference"`
		RunningImageID string `json:"runningImageId"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&intent); err != nil || d.Decode(new(any)) != io.EOF || !immutableImageID.MatchString(intent.RunningImageID) || intent.Reference == "" {
		http.Error(w, "Invalid registry tag request", http.StatusBadRequest)
		return
	}
	select {
	case s.registryTagRequests <- struct{}{}:
		defer func() { <-s.registryTagRequests }()
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "Too many concurrent registry tag checks; try again", http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id := r.PathValue("id")
	const stale = "The running container or image changed. Refresh its details and try again."
	readRunningDigests := func() (string, []string, bool) {
		containers, err := s.liveRegistryTagContainers(ctx)
		if err != nil || ctx.Err() != nil {
			http.Error(w, "Docker engine unavailable", http.StatusServiceUnavailable)
			return "", nil, false
		}
		for _, c := range containers {
			if c.ID != id {
				continue
			}
			if c.Image != intent.Reference || c.ImageID != intent.RunningImageID || c.State != "running" || c.MonitorStatus == "missing" {
				http.Error(w, stale, http.StatusConflict)
				return "", nil, false
			}
			image := registryTagIdentity(c)
			return image.key, image.digests, true
		}
		http.Error(w, "Container not found; refresh its details and try again", http.StatusNotFound)
		return "", nil, false
	}
	key, digests, ok := readRunningDigests()
	if !ok {
		return
	}
	if len(digests) == 0 {
		http.Error(w, "Tag matching needs a GHCR repository digest for the running image", http.StatusUnprocessableEntity)
		return
	}
	result, err := s.lookupRegistryTagResult(ctx, intent.Reference, digests)
	if err != nil {
		http.Error(w, "Could not verify tags in GHCR. The repository must be publicly readable.", http.StatusBadGateway)
		return
	}
	// Registry scanning may outlive the Docker observation used to start it.
	latestKey, _, ok := readRunningDigests()
	if !ok {
		return
	}
	if key != latestKey {
		http.Error(w, stale, http.StatusConflict)
		return
	}
	if err := s.registryTagCache.save(map[string]groups.RegistryTags{key: result}); err != nil {
		log.Printf("Could not save registry tag cache: %v", err)
		http.Error(w, "Could not save registry tags", http.StatusServiceUnavailable)
		return
	}
	authJSON(w, http.StatusOK, result)
}
