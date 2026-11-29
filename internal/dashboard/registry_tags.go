package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"services/internal/groups"
	"services/internal/updates"
)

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
	readRunningDigests := func() ([]string, bool) {
		var containers []groups.Container
		var err error
		if live, ok := s.actionSource.(interface {
			ContainersContext(context.Context) ([]groups.Container, error)
		}); ok {
			containers, err = live.ContainersContext(ctx)
		} else {
			containers, err = s.actionContainers()
		}
		if err != nil || ctx.Err() != nil {
			http.Error(w, "Docker engine unavailable", http.StatusServiceUnavailable)
			return nil, false
		}
		for _, c := range containers {
			if c.ID != id {
				continue
			}
			if c.Image != intent.Reference || c.ImageID != intent.RunningImageID || c.State != "running" || c.MonitorStatus == "missing" {
				http.Error(w, stale, http.StatusConflict)
				return nil, false
			}
			digests := updates.GHCRRepositoryDigests(c.Image, c.RepoDigests)
			slices.Sort(digests)
			return digests, true
		}
		http.Error(w, "Container not found; refresh its details and try again", http.StatusNotFound)
		return nil, false
	}
	digests, ok := readRunningDigests()
	if !ok {
		return
	}
	if len(digests) == 0 {
		http.Error(w, "Tag matching needs a GHCR repository digest for the running image", http.StatusUnprocessableEntity)
		return
	}
	tags, complete, err := s.registryTagsLookup(ctx, intent.Reference, digests)
	if err != nil {
		http.Error(w, "Could not verify tags in GHCR. The repository must be publicly readable.", http.StatusBadGateway)
		return
	}
	// Registry scanning may outlive the Docker observation used to start it.
	latestDigests, ok := readRunningDigests()
	if !ok {
		return
	}
	if !slices.Equal(digests, latestDigests) {
		http.Error(w, stale, http.StatusConflict)
		return
	}
	authJSON(w, http.StatusOK, struct {
		Tags      []string  `json:"tags"`
		Complete  bool      `json:"complete"`
		CheckedAt time.Time `json:"checkedAt"`
	}{tags, complete, time.Now().UTC()})
}
