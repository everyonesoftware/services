package composeupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"

	"services/internal/groups"
	"services/internal/updates"
)

type reviewedDigestsKey struct{}
type alreadyCurrentServicesKey struct{}

// WithReviewedDigests binds the authorized manifest digests to their services.
func WithReviewedDigests(ctx context.Context, digests map[string]string) context.Context {
	return context.WithValue(ctx, reviewedDigestsKey{}, maps.Clone(digests))
}

func reviewedDigests(ctx context.Context) map[string]string {
	digests, _ := ctx.Value(reviewedDigestsKey{}).(map[string]string)
	return digests
}

// WithAlreadyCurrentServices records reviewed services already current at
// preflight, alongside WithReviewedDigests for services still needing a pull.
func WithAlreadyCurrentServices(ctx context.Context, services map[string]bool) context.Context {
	return context.WithValue(ctx, alreadyCurrentServicesKey{}, maps.Clone(services))
}

// ReviewedDigestReference returns the canonical reference used for the pull
// and image inspection, or an empty string for an invalid tag or digest.
func ReviewedDigestReference(image, digest string) string {
	key := updates.PublicTagKey(image)
	if key == "" || !fullImageID.MatchString(digest) {
		return ""
	}
	return key[:strings.LastIndexByte(key, ':')] + "@" + digest
}

func (u *Updater) updateReviewed(ctx context.Context, dir string, args []string, containers []groups.Container, members map[string]groups.Container, snapshot composeSnapshot, scope UpdatePlan, runtime NetworkRuntime, imageID func(string) (string, error), verify func(groups.Container, string) error) error {
	if err := u.verifyProjectInventory(ctx, dir, args, containers); err != nil {
		return err
	}
	digests := reviewedDigests(ctx)
	refs := make(map[string]string, len(digests))
	names := make([]string, 0, len(digests))
	for _, p := range scope.Services {
		if p.Reason != "image update" {
			continue
		}
		ref := ReviewedDigestReference(members[p.Service].Image, digests[p.Service])
		if ref == "" {
			return fmt.Errorf("invalid reviewed manifest reference for %s", p.Service)
		}
		refs[p.Service] = ref
		names = append(names, p.Service)
	}
	if len(refs) != len(digests) {
		return fmt.Errorf("reviewed services no longer match running project scope; review again")
	}
	pull, err := reviewedPullSnapshot(snapshot, refs)
	if err != nil {
		return err
	}
	reportProgress(ctx, "phase: pulling")
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := u.runSnapshot(ctx, dir, args, pull, append([]string{"pull", "--policy", "always"}, names...)...); err != nil {
		return err
	}
	images := make(map[string]string, len(refs))
	for _, p := range scope.Services {
		if p.Reason != "image update" {
			continue
		}
		id, err := imageID(refs[p.Service])
		if err != nil {
			return err
		}
		if !fullImageID.MatchString(id) {
			return fmt.Errorf("pulled image has no full immutable ID for %s", p.Service)
		}
		images[p.Service] = id
	}
	if err := u.revalidateReviewed(ctx, dir, args, containers, snapshot, scope); err != nil {
		return err
	}
	alreadyCurrent, _ := ctx.Value(alreadyCurrentServicesKey{}).(map[string]bool)
	plan, apply, err := reviewedReplacementPlan(scope, images, alreadyCurrent)
	if err != nil {
		return err
	}
	var input []byte
	if len(apply.Services) > 0 {
		input, err = pinReviewedServices(snapshot, members, apply)
		if err != nil {
			return err
		}
	}
	if err := runtime.Persist(plan); err != nil {
		return fmt.Errorf("persist execution plan: %w", err)
	}
	if err := u.revalidateReviewed(ctx, dir, args, containers, snapshot, scope); err != nil {
		return err
	}
	if len(apply.Services) == 0 {
		reportProgress(ctx, "Reviewed images are already running; no container was restarted")
		return ctx.Err()
	}
	if err := verifyReviewedNamespaces(ctx, runtime, apply); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reportProgress(ctx, "phase: applying")
	if err := ctx.Err(); err != nil {
		return err
	}
	return u.applyPlan(ctx, dir, args, members, apply, runtime, verify, input)
}

func reviewedPullSnapshot(snapshot composeSnapshot, refs map[string]string) ([]byte, error) {
	var services map[string]composeSnapshot
	if json.Unmarshal(snapshot["services"], &services) != nil {
		return nil, fmt.Errorf("invalid resolved Compose services")
	}
	for name, ref := range refs {
		service := services[name]
		if service == nil {
			return nil, fmt.Errorf("reviewed service is missing from resolved Compose config")
		}
		// Engine inspection by digest does not include an alternate platform
		// selection. Do not apply that ID to an explicitly platform-bound service.
		if platform := service["platform"]; len(platform) > 0 && string(platform) != `""` && string(platform) != "null" {
			return nil, fmt.Errorf("explicit platform is not supported for reviewed service %s", name)
		}
		service["image"], _ = json.Marshal(ref)
		service["pull_policy"] = json.RawMessage(`"always"`)
	}
	return snapshotWithServices(snapshot, services)
}

func reviewedReplacementPlan(scope UpdatePlan, images map[string]string, alreadyCurrent map[string]bool) (plan UpdatePlan, apply UpdatePlan, err error) {
	affected := map[string]bool{}
	// Scope lists providers before their dependents. Recompute the closure
	// using only changes that actually replace an image, not all reviewed rows.
	for _, p := range scope.Services {
		id, reviewed := images[p.Service]
		if alreadyCurrent[p.Service] || (reviewed && id == p.OldImage) {
			if affected[p.Provider] && p.Running {
				return UpdatePlan{}, UpdatePlan{}, fmt.Errorf("already-running reviewed service %s needs namespace reattachment; review again", p.Service)
			}
			p.Reason = "already running"
			plan.Services = append(plan.Services, p)
			continue
		}
		if !reviewed && !affected[p.Provider] {
			continue
		}
		if reviewed {
			p.ExpectedImage = id
		}
		affected[p.Service] = true
		plan.Services = append(plan.Services, p)
		apply.Services = append(apply.Services, p)
	}
	return plan, apply, nil
}

func pinReviewedServices(snapshot composeSnapshot, members map[string]groups.Container, plan UpdatePlan) ([]byte, error) {
	var services map[string]composeSnapshot
	if json.Unmarshal(snapshot["services"], &services) != nil {
		return nil, fmt.Errorf("invalid resolved Compose services")
	}
	var resolved map[string]resolvedService
	if json.Unmarshal(snapshot["services"], &resolved) != nil {
		return nil, fmt.Errorf("invalid resolved Compose services")
	}
	for _, p := range plan.Services {
		if !p.Running {
			continue
		}
		member := members[p.Service]
		if updates.PublicTagKey(member.Image) == "" {
			return nil, fmt.Errorf("configured tag cannot be recovered after recreating %s; review again", p.Service)
		}
		cfg := resolved[p.Service]
		if err := checkPinnedImageInputs(cfg); err != nil {
			return nil, fmt.Errorf("%s: %w", p.Service, err)
		}
		// The plan and post-create verification cover network attachments only.
		if sharesContainerNamespace(cfg.PID) || sharesContainerNamespace(cfg.IPC) {
			return nil, fmt.Errorf("PID or IPC sharing is not supported for reviewed service %s", p.Service)
		}
		if err := pinSnapshotService(snapshot, services, member, p.ExpectedImage); err != nil {
			return nil, err
		}
	}
	return snapshotWithServices(snapshot, services)
}

func sharesContainerNamespace(mode string) bool {
	return strings.HasPrefix(mode, "service:") || strings.HasPrefix(mode, "container:")
}

func verifyReviewedNamespaces(ctx context.Context, runtime NetworkRuntime, plan UpdatePlan) error {
	edges := map[string]string{}
	for _, p := range plan.Services {
		if p.Running && p.ProviderOldID != "" {
			edges[p.OldID] = p.ProviderOldID
		}
	}
	for _, p := range plan.Services {
		if !p.Running {
			continue
		}
		switch {
		case runtime.CheckNamespaceScope != nil:
			if err := runtime.CheckNamespaceScope(ctx, p.OldID, edges); err != nil {
				return err
			}
		case runtime.CheckNamespaceConsumers != nil:
			// The older callback may reject known dependents, but may never
			// waive daemon-wide namespace verification.
			if err := runtime.CheckNamespaceConsumers(ctx, p.OldID); err != nil {
				return err
			}
		default:
			return fmt.Errorf("daemon namespace inventory is not configured")
		}
	}
	return nil
}

func (u *Updater) revalidateReviewed(ctx context.Context, dir string, args []string, members []groups.Container, snapshot composeSnapshot, scope UpdatePlan) error {
	if err := u.verifyProjectInventory(ctx, dir, args, members); err != nil {
		return err
	}
	fresh, err := readComposeSnapshot(ctx, u.runner, dir, args)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(snapshot, fresh) {
		return fmt.Errorf("Compose configuration drift; review again")
	}
	freshScope, _, err := u.networkPlan(ctx, fresh, members)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(scope, freshScope) {
		return fmt.Errorf("Compose execution scope changed; review again")
	}
	return nil
}
