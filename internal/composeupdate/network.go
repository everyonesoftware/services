package composeupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"services/internal/groups"
)

// NetworkContainer is a fresh Engine observation, never cached dashboard data.
type NetworkContainer struct {
	ID, Image, Name, Project, Service, NetworkMode string
	Running                                        bool
}

// PlannedService records only identities and reasons, never resolved Compose secrets.
type PlannedService struct {
	Service       string `json:"service"`
	OldID         string `json:"oldId"`
	OldImage      string `json:"oldImage"`
	ExpectedImage string `json:"expectedImage"`
	Provider      string `json:"provider,omitempty"`
	ProviderOldID string `json:"providerOldId,omitempty"`
	Reason        string `json:"reason"`
	Running       bool   `json:"running"`
}
type UpdatePlan struct {
	Services []PlannedService `json:"services"`
}
type NetworkRuntime struct {
	Inspect                 func(context.Context, string) (NetworkContainer, error)
	Persist                 func(UpdatePlan) error
	CheckNamespaceConsumers func(context.Context, string) error
	// CheckNamespaceScope verifies daemon-wide namespace consumers. Network
	// edges map authorized running consumer IDs to their exact provider IDs.
	// No PID or IPC edges are authorized.
	CheckNamespaceScope func(ctx context.Context, target string, networkEdges map[string]string) error
}
type networkRuntimeKey struct{}

func WithNetworkRuntime(ctx context.Context, r NetworkRuntime) context.Context {
	return context.WithValue(ctx, networkRuntimeKey{}, r)
}

type privateOutputRunner interface {
	Output(context.Context, string, []string) ([]byte, error)
}
type resolvedService struct {
	Image         string `json:"image"`
	NetworkMode   string `json:"network_mode"`
	PID           string `json:"pid"`
	IPC           string `json:"ipc"`
	ContainerName string `json:"container_name"`
	Volumes       []struct {
		Type string `json:"type"`
	} `json:"volumes"`
	PreStart json.RawMessage `json:"pre_start"`
	Scale    *int            `json:"scale"`
	Deploy   struct {
		Replicas *int `json:"replicas"`
	} `json:"deploy"`
}

func (u *Updater) networkPlan(ctx context.Context, snapshot composeSnapshot, containers []groups.Container) (UpdatePlan, NetworkRuntime, error) {
	fail := func(err error) (UpdatePlan, NetworkRuntime, error) { return UpdatePlan{}, NetworkRuntime{}, err }
	runtime, ok := ctx.Value(networkRuntimeKey{}).(NetworkRuntime)
	if !ok || runtime.Inspect == nil || runtime.Persist == nil {
		return fail(fmt.Errorf("network-aware runtime is not configured"))
	}
	var services map[string]resolvedService
	if json.Unmarshal(snapshot["services"], &services) != nil || len(services) == 0 {
		return fail(fmt.Errorf("invalid resolved Compose config"))
	}
	byName := map[string]groups.Container{}
	observed := map[string]NetworkContainer{}
	providers := map[string]string{}
	selected := map[string]bool{}
	selection, explicit := ctx.Value(imageSelectionKey{}).(ImageSelection)
	reviewed := reviewedDigests(ctx)
	for _, c := range containers {
		if _, exists := byName[c.Service]; exists {
			return fail(fmt.Errorf("ambiguous Compose service %s", c.Service))
		}
		cfg, exists := services[c.Service]
		if !exists || cfg.Image == "" || cfg.Image != c.Image {
			return fail(fmt.Errorf("Compose image configuration drift for %s", c.Service))
		}
		if explicit && c.Service == selection.Service {
			if err := checkPinnedImageInputs(cfg); err != nil {
				return fail(err)
			}
		}
		actual, e := runtime.Inspect(ctx, c.ID)
		if e != nil {
			return fail(fmt.Errorf("inspect service %s: %w", c.Service, e))
		}
		if actual.ID != c.ID || actual.Project != c.Project || actual.Service != c.Service || !strings.HasPrefix(actual.Image, "sha256:") {
			return fail(fmt.Errorf("unverified service identity %s", c.Service))
		}
		if len(reviewed) > 0 && (!fullImageID.MatchString(actual.Image) ||
			(c.ImageID != "" && c.ImageID != actual.Image) || (c.State == "running") != actual.Running ||
			strings.TrimPrefix(actual.Name, "/") != strings.TrimPrefix(c.Name, "/")) {
			return fail(fmt.Errorf("Compose service inventory drift for %s; review again", c.Service))
		}
		byName[c.Service] = c
		observed[c.Service] = actual
		_, approved := reviewed[c.Service]
		if actual.Running && ((len(reviewed) > 0 && approved) || (len(reviewed) == 0 && c.UpdateAvailable)) {
			selected[c.Service] = true
		}
	}
	for name, c := range byName {
		mode := services[name].NetworkMode
		actual := observed[name]
		provider := ""
		switch {
		case strings.HasPrefix(mode, "service:"):
			provider = strings.TrimPrefix(mode, "service:")
			if _, ok := byName[provider]; !ok {
				return fail(fmt.Errorf("missing namespace provider for %s", name))
			}
		case strings.HasPrefix(mode, "container:"):
			ref := strings.TrimPrefix(mode, "container:")
			for n, candidate := range byName {
				if ref == strings.TrimPrefix(candidate.Name, "/") || ref == services[n].ContainerName {
					if provider != "" {
						return fail(fmt.Errorf("ambiguous namespace provider for %s", name))
					}
					provider = n
				}
			}
			if provider == "" {
				return fail(fmt.Errorf("external or literal container namespace for %s", name))
			}
		default:
			if strings.HasPrefix(actual.NetworkMode, "container:") {
				return fail(fmt.Errorf("namespace configuration drift for %s", name))
			}
		}
		if provider != "" {
			if !strings.HasPrefix(actual.NetworkMode, "container:") {
				return fail(fmt.Errorf("namespace configuration drift for %s", name))
			}
			// A deliberately stopped consumer can still refer to a retired
			// provider. We neither start nor recreate it; only running consumers
			// must prove their current namespace attachment.
			if actual.Running {
				target, e := runtime.Inspect(ctx, strings.TrimPrefix(actual.NetworkMode, "container:"))
				if e != nil || target.ID != observed[provider].ID {
					return fail(fmt.Errorf("stale namespace for %s", name))
				}
			}
			providers[c.Service] = provider
		}
	}
	// Validate the entire namespace graph, including currently unselected branches.
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	state := map[string]int{}
	order := []string{}
	var visit func(string) error
	visit = func(n string) error {
		if state[n] == 1 {
			return fmt.Errorf("network namespace cycle at %s", n)
		}
		if state[n] == 2 {
			return nil
		}
		state[n] = 1
		if p := providers[n]; p != "" {
			if err := visit(p); err != nil {
				return err
			}
		}
		state[n] = 2
		order = append(order, n)
		return nil
	}
	for _, n := range names {
		if err := visit(n); err != nil {
			return fail(err)
		}
	}
	if len(selected) == 0 {
		return fail(fmt.Errorf("project has no running services with available image updates"))
	}
	affected := map[string]bool{}
	for n := range selected {
		affected[n] = true
	}
	for _, n := range order {
		if affected[providers[n]] {
			affected[n] = true
		}
	}
	for _, n := range order {
		if affected[n] && observed[n].Running && providers[n] != "" && !observed[providers[n]].Running {
			return fail(fmt.Errorf("namespace provider is stopped for %s", n))
		}
	}
	plan := UpdatePlan{}
	for _, n := range order {
		if !affected[n] {
			continue
		}
		cfg := services[n]
		if cfg.Scale != nil && cfg.Deploy.Replicas != nil && *cfg.Scale != *cfg.Deploy.Replicas {
			return fail(fmt.Errorf("conflicting replica declarations for %s", n))
		}
		if (cfg.Scale != nil && *cfg.Scale != 1) || (cfg.Deploy.Replicas != nil && *cfg.Deploy.Replicas != 1) {
			return fail(fmt.Errorf("unsupported desired replica count for %s: require exactly one", n))
		}
		reason := "network reattachment"
		if selected[n] {
			reason = "image update"
		}
		a := observed[n]
		if !a.Running {
			reason = "preserve stopped"
		}
		plan.Services = append(plan.Services, PlannedService{Service: n, OldID: a.ID, OldImage: a.Image, ExpectedImage: a.Image, Provider: providers[n], ProviderOldID: observed[providers[n]].ID, Reason: reason, Running: a.Running})
	}
	return plan, runtime, nil
}

func checkPinnedImageInputs(cfg resolvedService) error {
	// These can fetch or start additional images despite --pull never.
	for _, volume := range cfg.Volumes {
		if volume.Type == "image" {
			return fmt.Errorf("image-backed volume not supported for a pinned image change")
		}
	}
	if len(cfg.PreStart) != 0 && string(cfg.PreStart) != "null" && string(cfg.PreStart) != "[]" {
		return fmt.Errorf("pre-start hooks not supported for a pinned image change")
	}
	return nil
}

// verifyServiceCardinality reads private, full-ID inventory including stopped
// containers. Compose versions emit either a JSON array or a stream of objects.
// The sole member must be the exact container whose identity we verified.
func (u *Updater) verifyServiceCardinality(ctx context.Context, directory string, args []string, project, service, id string) error {
	members, err := u.readInventory(ctx, directory, args, service)
	if err != nil {
		return fmt.Errorf("%s: %w", service, err)
	}
	if len(members) != 1 || members[0] != (inventoryMember{ID: id, Project: project, Service: service}) {
		return fmt.Errorf("replica cardinality or identity mismatch for %s: require exactly the verified container", service)
	}
	return nil
}

func (u *Updater) verifyProjectInventory(ctx context.Context, directory string, args []string, expected []groups.Container) error {
	actual, err := u.readInventory(ctx, directory, args)
	if err != nil {
		return err
	}
	remaining := make(map[inventoryMember]bool, len(expected))
	for _, c := range expected {
		remaining[inventoryMember{ID: c.ID, Project: c.Project, Service: c.Service}] = true
	}
	for _, m := range actual {
		if !remaining[m] {
			return fmt.Errorf("Compose project inventory changed; review again")
		}
		delete(remaining, m)
	}
	if len(remaining) != 0 {
		return fmt.Errorf("Compose project inventory changed; review again")
	}
	return nil
}

type inventoryMember struct {
	ID      string `json:"ID"`
	Project string `json:"Project"`
	Service string `json:"Service"`
}

func (u *Updater) readInventory(ctx context.Context, directory string, args []string, services ...string) ([]inventoryMember, error) {
	output, ok := u.runner.(privateOutputRunner)
	if !ok {
		return nil, fmt.Errorf("private Compose inventory reader is not configured")
	}
	command := append(append([]string{}, args...), "ps", "--all", "--format", "json", "--no-trunc")
	data, err := output.Output(ctx, directory, append(command, services...))
	if err != nil {
		return nil, fmt.Errorf("read Compose replica inventory failed")
	}
	var members []inventoryMember
	data = bytes.TrimSpace(data)
	if bytes.HasPrefix(data, []byte("[")) {
		if json.Unmarshal(data, &members) != nil {
			return nil, fmt.Errorf("invalid Compose replica inventory")
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var m inventoryMember
			err := decoder.Decode(&m)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("invalid Compose replica inventory")
			}
			members = append(members, m)
		}
	}
	return members, nil
}

func verifyNamespace(ctx context.Context, r NetworkRuntime, c NetworkContainer, provider NetworkContainer) error {
	if !strings.HasPrefix(c.NetworkMode, "container:") {
		return fmt.Errorf("replacement has no container namespace")
	}
	target, err := r.Inspect(ctx, strings.TrimPrefix(c.NetworkMode, "container:"))
	if err != nil || target.ID != provider.ID {
		return fmt.Errorf("replacement namespace does not resolve to current provider")
	}
	return nil
}
