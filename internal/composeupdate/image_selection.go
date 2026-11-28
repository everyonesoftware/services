package composeupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"services/internal/groups"
)

// ImageSelection binds a verified update to a single explicitly reviewed source.
type ImageSelection struct {
	Source, Service, Reference, RunningImageID, LocalImageID string
}

type imageSelectionKey struct{}

func WithImageSelection(ctx context.Context, selection ImageSelection) context.Context {
	return context.WithValue(ctx, imageSelectionKey{}, selection)
}

func (u *Updater) prepareImageSelection(ctx context.Context, dir string, args []string, members []groups.Container, snapshot composeSnapshot, plan UpdatePlan, runtime NetworkRuntime, selection ImageSelection, imageID func(string) (string, error)) (UpdatePlan, bool, error) {
	fail := func(err error) (UpdatePlan, bool, error) { return UpdatePlan{}, false, err }
	var target PlannedService
	for _, p := range plan.Services {
		if p.Reason == "image update" {
			if p.Service != selection.Service {
				return fail(fmt.Errorf("unreviewed image change for %s", p.Service))
			}
			target = p
		}
	}
	if target.OldID == "" || target.OldImage != selection.RunningImageID {
		return fail(fmt.Errorf("running image changed; review again"))
	}
	for _, member := range members {
		if member.Service == selection.Service && member.Image != selection.Reference {
			return fail(fmt.Errorf("configured image changed; review again"))
		}
	}
	if err := u.verifyProjectInventory(ctx, dir, args, members); err != nil {
		return fail(err)
	}
	switch selection.Source {
	case "local":
		if !strings.HasPrefix(selection.LocalImageID, "sha256:") {
			return fail(fmt.Errorf("reviewed local image has no immutable ID"))
		}
	case "registry":
		if selection.LocalImageID != "" {
			return fail(fmt.Errorf("unexpected local image in registry selection"))
		}
		reportProgress(ctx, "phase: pulling")
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		input, err := json.Marshal(snapshot)
		if err != nil {
			return fail(fmt.Errorf("encode private Compose snapshot"))
		}
		if err := u.runSnapshot(ctx, dir, args, input, "pull", "--policy", "always", selection.Service); err != nil {
			return fail(err)
		}
	default:
		return fail(fmt.Errorf("unknown image source"))
	}
	image, err := imageID(selection.Reference)
	if err != nil {
		return fail(err)
	}
	if !strings.HasPrefix(image, "sha256:") {
		return fail(fmt.Errorf("selected image has no immutable ID"))
	}
	if selection.Source == "local" && image != selection.LocalImageID {
		return fail(fmt.Errorf("reviewed local image changed; review again"))
	}
	// A registry pull can take minutes. Validate its original scope again
	// before persisting the resolved target.
	if selection.Source == "registry" {
		if err := u.revalidateImageSelection(ctx, dir, args, members, snapshot, plan, runtime, target); err != nil {
			return fail(err)
		}
	}
	noRestart := image == target.OldImage
	if noRestart {
		target.Reason = "already running"
	} else {
		for _, p := range plan.Services {
			if p.Service != target.Service && p.Running {
				return fail(fmt.Errorf("recreating %s would require recreating running network dependent %s; review a project update instead", target.Service, p.Service))
			}
		}
	}
	target.ExpectedImage = image
	return UpdatePlan{Services: []PlannedService{target}}, noRestart, nil
}

func (u *Updater) revalidateImageSelection(ctx context.Context, dir string, args []string, members []groups.Container, snapshot composeSnapshot, plan UpdatePlan, runtime NetworkRuntime, target PlannedService) error {
	if err := u.verifyProjectInventory(ctx, dir, args, members); err != nil {
		return err
	}
	freshSnapshot, err := readComposeSnapshot(ctx, u.runner, dir, args)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(snapshot, freshSnapshot) {
		return fmt.Errorf("Compose configuration drift; review again")
	}
	fresh, _, err := u.networkPlan(ctx, freshSnapshot, members)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(plan, fresh) {
		return fmt.Errorf("Compose execution scope changed; review again")
	}
	if target.Provider != "" {
		for _, member := range members {
			if member.Service == target.Provider {
				provider, err := runtime.Inspect(ctx, member.Name)
				if err != nil || provider.ID != target.ProviderOldID || !provider.Running || provider.Project != member.Project || provider.Service != member.Service {
					return fmt.Errorf("namespace provider changed; review again")
				}
				break
			}
		}
	}
	return nil
}
