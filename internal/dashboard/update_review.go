package dashboard

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"services/internal/groups"
	"services/internal/operations"
)

func (s *Server) reviewProjectUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.sameOriginAllowed(r) {
		http.Error(w, "Cross-origin action rejected", http.StatusForbidden)
		return
	}
	project := r.PathValue("name")
	if !composeProjectName.MatchString(project) {
		http.Error(w, "Invalid Compose project", http.StatusBadRequest)
		return
	}
	checker, ok := s.updates.(ImmediateUpdateChecker)
	if !ok {
		http.Error(w, "Update checks are not configured", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	members, err := s.liveProjectReviewContainers(ctx, project)
	if err != nil {
		http.Error(w, "Docker engine unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(members) == 0 {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}
	check := checker.CheckNow
	if interactive, ok := checker.(interface {
		CheckProjectReview(context.Context, []groups.Container) error
	}); ok {
		check = interactive.CheckProjectReview
	}
	if err := check(ctx, members); err != nil {
		http.Error(w, "Couldn’t verify the configured images with the registry", http.StatusBadGateway)
		return
	}
	fresh, err := s.liveProjectReviewContainers(ctx, project)
	if err != nil {
		http.Error(w, "Docker engine unavailable", http.StatusServiceUnavailable)
		return
	}
	if !groups.SameUpdateInventory(members, fresh) {
		http.Error(w, "Docker inventory changed during the check; review again", http.StatusConflict)
		return
	}
	// CheckNow annotated one coherent registry snapshot. The second Docker
	// read verified that its image identities are still valid; don't re-read
	// the shared registry cache and replace that snapshot.
	for _, c := range members {
		if c.State == "running" && (c.UpdateStatus == "checking" || c.UpdateStatus == "error") {
			http.Error(w, "Couldn’t verify the configured images with the registry", http.StatusBadGateway)
			return
		}
	}
	projects := s.imageChangeProjects(members)
	w.Header().Set("Cache-Control", "no-store")
	writeOperationJSON(w, http.StatusOK, struct {
		Project groups.Project `json:"project"`
	}{Project: projects[0]})
}

func (s *Server) liveProjectReviewContainers(ctx context.Context, project string) ([]groups.Container, error) {
	var containers []groups.Container
	var err error
	if live, ok := s.actionSource.(interface {
		ProjectContainersContext(context.Context, string) ([]groups.Container, error)
	}); ok {
		containers, err = live.ProjectContainersContext(ctx, project)
	} else {
		containers, err = s.liveRegistryTagContainers(ctx)
	}
	return groups.UpdateProjectInventory(containers, project), err
}

func readUpdateTargets(w http.ResponseWriter, r *http.Request) ([]operations.UpdateTarget, bool) {
	var body struct {
		Targets []operations.UpdateTarget `json:"targets"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil || d.Decode(new(any)) != io.EOF || !operations.ValidUpdateTargets(body.Targets) {
		http.Error(w, "A fresh update review with exact target digests is required. Refresh or use a current Services client.", http.StatusBadRequest)
		return nil, false
	}
	return body.Targets, true
}
