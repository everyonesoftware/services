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
	containers, err := s.liveRegistryTagContainers(ctx)
	if err != nil {
		http.Error(w, "Docker engine unavailable", http.StatusServiceUnavailable)
		return
	}
	members := groups.UpdateProjectInventory(containers, project)
	if len(members) == 0 {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}
	if err := checker.CheckNow(ctx, members); err != nil {
		http.Error(w, "Couldn’t verify the configured images with the registry", http.StatusBadGateway)
		return
	}
	containers, err = s.liveRegistryTagContainers(ctx)
	if err != nil {
		http.Error(w, "Docker engine unavailable", http.StatusServiceUnavailable)
		return
	}
	fresh := groups.UpdateProjectInventory(containers, project)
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
