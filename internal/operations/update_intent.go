package operations

import (
	"cmp"
	"fmt"
	"slices"

	"services/internal/groups"
	"services/internal/updates"
)

// UpdateTarget is the configured reference and immutable manifest approved for one Compose service.
type UpdateTarget struct {
	Service   string `json:"service"`
	Reference string `json:"reference"`
	Digest    string `json:"digest"`
}

// Older workers must reject reviewed entries instead of substituting a mutable tag.
const reviewedProjectAction = "reviewed update project"
const reviewedContainerAction = "reviewed update"

func (o Operation) PublicAction() string {
	switch o.Action {
	case reviewedProjectAction:
		return "update project"
	case reviewedContainerAction:
		return "update"
	default:
		return o.Action
	}
}

func ValidUpdateTargets(targets []UpdateTarget) bool {
	if len(targets) == 0 || len(targets) > 128 {
		return false
	}
	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		if target.Service == "" || len(target.Service) > 255 || seen[target.Service] || updates.PublicTagKey(target.Reference) == "" || !reviewedImageID.MatchString(target.Digest) {
			return false
		}
		seen[target.Service] = true
	}
	return true
}

func (s *Store) SubmitReviewedUpdate(project, action, target, key string, targets []UpdateTarget) (Operation, error) {
	if !ValidUpdateTargets(targets) || !(action == "update project" && target == "" || action == "update" && target != "" && len(targets) == 1) {
		return Operation{}, ErrConflict
	}
	targets = slices.Clone(targets)
	slices.SortFunc(targets, func(a, b UpdateTarget) int { return cmp.Compare(a.Service, b.Service) })
	if action == "update project" {
		action = reviewedProjectAction
	} else {
		action = reviewedContainerAction
	}
	return s.submit(project, action, target, key, nil, targets)
}

func matchReviewedTargets(members []groups.Container, targets []UpdateTarget, selected *groups.Container) (map[string]string, map[string]bool, error) {
	approved := make(map[string]UpdateTarget, len(targets))
	for _, target := range targets {
		if selected != nil && selected.Service != target.Service {
			return nil, nil, fmt.Errorf("container no longer matches the reviewed service; review again")
		}
		approved[target.Service] = target
	}
	seen := make(map[string]bool, len(targets))
	changes := make(map[string]string, len(targets))
	current := make(map[string]bool)
	for i := range members {
		c := &members[i]
		c.UpdateAvailable = false
		target, ok := approved[c.Service]
		if !ok || c.State != "running" {
			continue
		}
		if c.Image != target.Reference || c.MonitorStatus == "missing" || c.OneShot {
			return nil, nil, fmt.Errorf("service %s no longer matches its review; review again", c.Service)
		}
		seen[c.Service] = true
		if c.UpdateStatus == "current" && c.CurrentDigest == target.Digest {
			current[c.Service] = true
			continue
		}
		if c.UpdateStatus != "available" || c.ProposedDigest != target.Digest {
			return nil, nil, fmt.Errorf("registry target for %s changed or could not be verified; review again", c.Service)
		}
		changes[c.Service] = target.Digest
		c.UpdateAvailable = true
	}
	for _, target := range targets {
		if !seen[target.Service] {
			return nil, nil, fmt.Errorf("reviewed service %s is no longer running; review again", target.Service)
		}
	}
	return changes, current, nil
}
