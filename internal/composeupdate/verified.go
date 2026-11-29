package composeupdate

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"services/internal/groups"
)

// UpdateProjectVerified validates the complete project, pulls first, records the
// pulled immutable image IDs, and verifies every selected replacement against
// them. Explicit source changes apply a private snapshot without creating a
// temporary Compose file or trusting a mutable tag at container creation.
// It is used only inside the independent operation helper.
func (u *Updater) UpdateProjectVerified(ctx context.Context, containers []groups.Container, imageID func(string) (string, error), verify func(groups.Container, string) error) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if imageID == nil || verify == nil || u.runner == nil {
		return fmt.Errorf("verified updater is not configured")
	}
	var directory string
	var args []string

	for i, c := range containers {
		d, a, err := u.composeArgs(c)
		if err != nil {
			return err
		}
		if i == 0 {
			directory = d
			args = a
		} else if !reflect.DeepEqual(args, a) {
			return fmt.Errorf("inconsistent Compose project metadata")
		}

	}
	snapshot, err := readComposeSnapshot(ctx, u.runner, directory, args)
	if err != nil {
		return err
	}
	plan, runtime, err := u.networkPlan(ctx, snapshot, containers)
	if err != nil {
		return err
	}
	members := map[string]groups.Container{}
	for _, c := range containers {
		members[c.Service] = c
	}
	selection, explicit := ctx.Value(imageSelectionKey{}).(ImageSelection)
	if len(reviewedDigests(ctx)) > 0 {
		if explicit {
			return fmt.Errorf("conflicting image review modes")
		}
		return u.updateReviewed(ctx, directory, args, containers, members, snapshot, plan, runtime, imageID, verify)
	}
	reviewedScope := plan
	var noRestart bool
	var input []byte
	if explicit {
		plan, noRestart, err = u.prepareImageSelection(ctx, directory, args, containers, snapshot, plan, runtime, selection, imageID)
		if err == nil && !noRestart {
			input, err = pinnedSnapshot(snapshot, members[selection.Service], plan.Services[0].ExpectedImage)
		}
	} else {
		err = u.resolveUpdateImages(ctx, directory, args, members, &plan, imageID)
	}
	if err != nil {
		return err
	}
	if err := runtime.Persist(plan); err != nil {
		return fmt.Errorf("persist execution plan: %w", err)
	}
	if explicit {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := u.revalidateImageSelection(ctx, directory, args, containers, snapshot, reviewedScope, runtime, plan.Services[0]); err != nil {
			return err
		}
		image, err := imageID(selection.Reference)
		if err != nil {
			return err
		}
		if image != plan.Services[0].ExpectedImage {
			return fmt.Errorf("image tag changed before applying; review again")
		}
		if noRestart {
			reportProgress(ctx, "Selected image is already running; no container was restarted")
			return ctx.Err()
		}
		if runtime.CheckNamespaceConsumers == nil {
			return fmt.Errorf("daemon namespace inventory is not configured")
		}
		if err := runtime.CheckNamespaceConsumers(ctx, plan.Services[0].OldID); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reportProgress(ctx, "phase: applying")
	if err := ctx.Err(); err != nil {
		return err
	}
	return u.applyPlan(ctx, directory, args, members, plan, runtime, verify, input)
}

func (u *Updater) resolveUpdateImages(ctx context.Context, directory string, args []string, members map[string]groups.Container, plan *UpdatePlan, imageID func(string) (string, error)) error {
	// Check unchanged dependents before pulling too: tag aliases must not silently
	// upgrade a service selected only for namespace repair.
	checkUnchanged := func() error {
		for _, p := range plan.Services {
			if p.Reason != "image update" && p.Running {
				image, err := imageID(members[p.Service].Image)
				if err != nil {
					return err
				}
				if image != p.OldImage {
					return fmt.Errorf("image tag drift for unchanged dependent %s", p.Service)
				}
			}
		}
		return nil
	}
	if err := checkUnchanged(); err != nil {
		return err
	}
	names := []string{}
	for _, p := range plan.Services {
		if p.Reason == "image update" {
			names = append(names, p.Service)
		}
	}
	reportProgress(ctx, "phase: pulling")
	if err := u.runner.Run(ctx, directory, append(append([]string{}, args...), append([]string{"pull"}, names...)...)); err != nil {
		return err
	}
	for i := range plan.Services {
		p := &plan.Services[i]
		if p.Reason != "image update" {
			continue
		}
		image, err := imageID(members[p.Service].Image)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(image, "sha256:") {
			return fmt.Errorf("pulled image has no immutable ID")
		}
		p.ExpectedImage = image
	}
	return checkUnchanged()
}

func (u *Updater) applyPlan(ctx context.Context, directory string, args []string, members map[string]groups.Container, plan UpdatePlan, runtime NetworkRuntime, verify func(groups.Container, string) error, snapshot []byte) error {
	// Stop consumers before their namespace is removed. Leave intentionally
	// stopped services untouched; a later explicit Compose up can reconcile them.
	for i := len(plan.Services) - 1; i >= 0; i-- {
		p := plan.Services[i]
		if !p.Running || p.Provider == "" {
			continue
		}
		affectedProvider := false
		for _, other := range plan.Services {
			if other.Service == p.Provider {
				affectedProvider = true
			}
		}
		if affectedProvider {
			var err error
			if snapshot != nil {
				err = u.runSnapshot(ctx, directory, args, snapshot, "stop", p.Service)
			} else {
				err = u.runner.Run(ctx, directory, append(append([]string{}, args...), "stop", p.Service))
			}
			if err != nil {
				return err
			}
		}
	}
	current := map[string]NetworkContainer{}
	for _, p := range plan.Services {
		if !p.Running {
			continue
		}
		apply := []string{"up", "-d", "--no-deps", "--force-recreate", "--pull", "never", "--no-build", "--wait", "--wait-timeout", "300"}
		var err error
		if snapshot != nil {
			err = u.runSnapshot(ctx, directory, args, snapshot, append(apply, "--remove-orphans=false", p.Service)...)
		} else {
			err = u.runner.Run(ctx, directory, append(append(append([]string{}, args...), apply...), p.Service))
		}
		if err != nil {
			return err
		}
		reportProgress(ctx, "phase: verifying")
		c := members[p.Service]
		if err := verify(c, p.ExpectedImage); err != nil {
			return err
		}
		actual, err := runtime.Inspect(ctx, c.Name)
		if err != nil {
			return err
		}
		if actual.ID == p.OldID || actual.Image != p.ExpectedImage || !actual.Running || actual.Project != c.Project || actual.Service != c.Service {
			return fmt.Errorf("replacement identity mismatch for %s", p.Service)
		}
		if err := u.verifyServiceCardinality(ctx, directory, args, c.Project, p.Service, actual.ID); err != nil {
			return err
		}
		if p.Provider != "" {
			provider, ok := current[p.Provider]
			if !ok {
				provider, err = runtime.Inspect(ctx, members[p.Provider].Name)
				if err != nil {
					return err
				}
				if provider.ID != p.ProviderOldID || !provider.Running || provider.Project != c.Project || provider.Service != p.Provider {
					return fmt.Errorf("unselected namespace provider changed for %s", p.Service)
				}
			}
			if err := verifyNamespace(ctx, runtime, actual, provider); err != nil {
				return fmt.Errorf("%s: %w", p.Service, err)
			}
		}
		current[p.Service] = actual
	}
	// Recheck the completed plan, including deliberately stopped services and
	// earlier replacements, rather than inferring cardinality from one name.
	for _, p := range plan.Services {
		id := p.OldID
		if p.Running {
			id = current[p.Service].ID
		}
		if err := u.verifyServiceCardinality(ctx, directory, args, members[p.Service].Project, p.Service, id); err != nil {
			return err
		}
	}
	return nil
}
