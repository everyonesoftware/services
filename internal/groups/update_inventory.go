package groups

import "slices"

// UpdateProjectInventory selects one project's live containers without
// modifying the source's backing slice.
func UpdateProjectInventory(containers []Container, project string) []Container {
	var members []Container
	for _, c := range containers {
		if c.Project == project {
			members = append(members, c)
		}
	}
	return members
}

// SameUpdateInventory checks the Docker facts that make a registry comparison
// meaningful. Inventory order and repository digest order are not identities.
func SameUpdateInventory(before, after []Container) bool {
	if len(before) != len(after) {
		return false
	}
	byID := make(map[string]Container, len(before))
	for _, c := range before {
		if _, exists := byID[c.ID]; exists || c.ID == "" {
			return false
		}
		byID[c.ID] = c
	}
	for _, fresh := range after {
		old, ok := byID[fresh.ID]
		if !ok || old.Project != fresh.Project || old.Service != fresh.Service || old.Image != fresh.Image || old.ImageID != fresh.ImageID || old.State != fresh.State || old.MonitorStatus != fresh.MonitorStatus || old.OneShot != fresh.OneShot {
			return false
		}
		left, right := slices.Clone(old.RepoDigests), slices.Clone(fresh.RepoDigests)
		slices.Sort(left)
		slices.Sort(right)
		if !slices.Equal(left, right) {
			return false
		}
		delete(byID, fresh.ID)
	}
	return true
}
