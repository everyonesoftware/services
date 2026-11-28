package dashboard

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"services/internal/groups"
	"services/internal/operations"
	"services/internal/updates"
)

var immutableImageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (s *Server) canChangeImage(c groups.Container) bool {
	return s.durable != nil && s.mutationError == nil && c.Project != s.durableProject && composeProjectName.MatchString(c.Project) && c.Service != "" && c.State == "running" && !c.OneShot && c.MonitorStatus != "missing" && c.ComposeWorkingDir != "" && len(c.ComposeConfigFiles) > 0 && immutableImageID.MatchString(c.ImageID) && updates.PublicTagKey(c.Image) != ""
}

func (s *Server) imageChangeProjects(containers []groups.Container) []groups.Project {
	projects := groups.Aggregate(containers)
	for i := range projects {
		for j := range projects[i].Containers {
			c := &projects[i].Containers[j]
			c.ImageChangeAvailable = s.canChangeImage(*c)
		}
	}
	return projects
}

func (s *Server) changeImage(w http.ResponseWriter, r *http.Request) {
	if !s.sameOriginAllowed(r) {
		http.Error(w, "Cross-origin action rejected", http.StatusForbidden)
		return
	}
	if !s.durableAvailable(w) {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 200 {
		http.Error(w, "Invalid Idempotency-Key", 400)
		return
	}
	var intent operations.ImageChange
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&intent); err != nil || d.Decode(new(any)) != io.EOF || !immutableImageID.MatchString(intent.RunningImageID) || updates.PublicTagKey(intent.Reference) == "" || !(intent.Source == "registry" && intent.LocalImageID == "" || intent.Source == "local" && immutableImageID.MatchString(intent.LocalImageID)) {
		http.Error(w, "Invalid image change request", 400)
		return
	}
	containers, err := s.actionContainers()
	if err != nil {
		http.Error(w, "Docker engine unavailable", 503)
		return
	}
	for _, c := range containers {
		if c.ID != r.PathValue("id") {
			continue
		}
		if !s.canChangeImage(c) || intent.Reference != c.Image || intent.RunningImageID != c.ImageID || intent.Source == "local" && (intent.LocalImageID != c.LocalImageID || intent.LocalImageID == c.ImageID) {
			http.Error(w, "The container or image changed, or is not eligible. Refresh and review again.", 409)
			return
		}
		op, err := s.durable.SubmitImageChange(c.Project, c.ID, keys[0], intent)
		switch {
		case errors.Is(err, operations.ErrFull):
			http.Error(w, "Compose operation queue is full", 429)
		case errors.Is(err, operations.ErrConflict):
			http.Error(w, "An image change is already queued or this request was already used. Check Docker activity.", 409)
		case err != nil:
			http.Error(w, "Could not save image change. Check Docker activity before retrying.", 503)
		default:
			writeOperationJSON(w, 202, op)
		}
		return
	}
	http.Error(w, "Container not found; refresh and review again", 404)
}
