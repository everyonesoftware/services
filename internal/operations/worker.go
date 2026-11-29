package operations

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"services/internal/composeupdate"
	"services/internal/groups"
	"services/internal/updates"
)

type Source interface {
	Containers() ([]groups.Container, error)
}
type Checker interface {
	CheckNow(context.Context, []groups.Container) error
}
type VerifiedUpdater interface {
	Pull(context.Context, groups.Container) error
	UpdateProjectVerified(context.Context, []groups.Container, func(string) (string, error), func(groups.Container, string) error) error
}
type Executor struct {
	Store            *Store
	Source           Source
	Checker          Checker
	Updater          VerifiedUpdater
	Engine           *Engine
	Storage          StorageMount
	Project, Service string
	allowUnreviewed  bool // Only legacy execution fixtures may bypass reviewed intents.
}

var reviewedImageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (w *Executor) Execute(parent context.Context, id string) (result error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	ok, err := w.Store.BeginExecution(id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("operation execution already claimed or not running; refusing replay")
	}
	var logMu sync.Mutex
	var logErr error
	phase := "preparing"
	defer func() {
		if recovered := recover(); recovered != nil {
			result = fmt.Errorf("worker panic: %v", recovered)
		}
		logMu.Lock()
		defer logMu.Unlock()
		if logErr != nil {
			result = fmt.Errorf("persist operation progress: %w", logErr)
		}
		attention := result != nil && (phase == "applying" || phase == "verifying" || logErr != nil)
		if err := w.Store.Finish(id, result, attention); err != nil {
			result = fmt.Errorf("persist terminal result: %w", err)
		}
	}()
	o, err := w.Store.Get(id)
	if err != nil {
		return err
	}
	progress := func(line string) {
		logMu.Lock()
		defer logMu.Unlock()
		if strings.HasPrefix(line, "phase: ") {
			phase = strings.TrimPrefix(line, "phase: ")
			if e := w.Store.Change(id, func(v *Operation) { v.Phase = phase }); e != nil {
				logErr = e
				cancel()
			}
		}
		if e := w.Store.Message(id, line); e != nil {
			logErr = e
			cancel()
		}
	}
	ctx = composeupdate.WithProgress(ctx, progress)
	containers, err := w.Source.Containers()
	if err != nil {
		return fmt.Errorf("fresh Docker preflight: %w", err)
	}
	containers = groups.UpdateProjectInventory(containers, o.Project)
	chooseSource := o.Action == ChangeImageAction
	action := o.PublicAction()
	reviewedAction := o.Action == reviewedProjectAction || o.Action == reviewedContainerAction
	legacyAction := o.Action == "update project" || o.Action == "update"
	if reviewedAction && !ValidUpdateTargets(o.UpdateTargets) || legacyAction && !w.allowUnreviewed {
		return errors.New("This queued update has no verified review; review again")
	}
	if !chooseSource {
		if w.Checker == nil {
			return errors.New("fresh registry checking is not configured")
		}
		// Registry reservations expire after three minutes. Bound this entire
		// batch below that lease, independently of the Compose operation limit.
		checkCtx, cancelCheck := context.WithTimeout(ctx, 2*time.Minute)
		err = w.Checker.CheckNow(checkCtx, containers)
		cancelCheck()
		if err != nil {
			return fmt.Errorf("fresh registry preflight: %w", err)
		}
		if reviewedAction {
			latest, err := w.Source.Containers()
			if err != nil {
				return fmt.Errorf("recheck Docker inventory: %w", err)
			}
			fresh := groups.UpdateProjectInventory(latest, o.Project)
			if !groups.SameUpdateInventory(containers, fresh) {
				return errors.New("Docker inventory changed during the registry check; review again")
			}
		}
	}
	members := []groups.Container{}
	var target *groups.Container
	for _, c := range containers {
		if c.Project != o.Project {
			continue
		}
		members = append(members, c)
		if c.ID == o.Target {
			copy := c
			target = &copy
		}
	}
	if len(members) == 0 {
		return errors.New("project no longer exists")
	}
	if action != "update project" {
		if target == nil {
			return errors.New("target container no longer exists")
		}
		if target.State != "running" {
			return errors.New("target container is not running")
		}
		if o.Action == "pull" {
			if !target.UpdateAvailable {
				return errors.New("container has no available update")
			}
			progress("phase: pulling")
			return w.Updater.Pull(ctx, *target)
		}
		if chooseSource {
			intent := o.ImageChange
			if o.Project == w.Project || target.OneShot || w.Project == "" {
				return errors.New("target is not eligible for an explicit image change")
			}
			if intent == nil || !reviewedImageID.MatchString(intent.RunningImageID) || updates.PublicTagKey(intent.Reference) == "" ||
				!(intent.Source == "local" && reviewedImageID.MatchString(intent.LocalImageID) || intent.Source == "registry" && intent.LocalImageID == "") {
				return errors.New("invalid reviewed image change")
			}
			if target.Image != intent.Reference {
				return errors.New("configured image changed; review again")
			}
			ctx = composeupdate.WithImageSelection(ctx, composeupdate.ImageSelection{
				Source: intent.Source, Service: target.Service, Reference: intent.Reference,
				RunningImageID: intent.RunningImageID, LocalImageID: intent.LocalImageID,
			})
		} else if action != "update" {
			return errors.New("unknown operation action")
		}
		if len(o.UpdateTargets) == 0 {
			// Explicit source changes select only the bound service.
			for i := range members {
				members[i].UpdateAvailable = members[i].Service == target.Service
			}
		}
	}
	var reviewed map[string]string
	if reviewedAction {
		var alreadyCurrent map[string]bool
		reviewed, alreadyCurrent, err = matchReviewedTargets(members, o.UpdateTargets, target)
		if err != nil {
			return err
		}
		if len(reviewed) == 0 {
			progress("Already current: the running images match the registry; no containers were restarted")
			return nil
		}
		ctx = composeupdate.WithReviewedDigests(ctx, reviewed)
		ctx = composeupdate.WithAlreadyCurrentServices(ctx, alreadyCurrent)
	}
	self := o.Project == w.Project
	if self && w.Service == "" {
		return errors.New("Services service identity is not configured")
	}
	progress("Starting Compose " + action + " for " + o.Project)
	ctx = composeupdate.WithNetworkRuntime(ctx, composeupdate.NetworkRuntime{
		CheckNamespaceConsumers: w.Engine.CheckNamespaceConsumers,
		CheckNamespaceScope:     w.Engine.checkNamespaceScope,
		Inspect: func(ctx context.Context, reference string) (composeupdate.NetworkContainer, error) {
			actual, err := w.Engine.Inspect(ctx, reference)
			return composeupdate.NetworkContainer{ID: actual.ID, Image: actual.Image, Name: actual.Name,
				Project: actual.Config.Labels["com.docker.compose.project"], Service: actual.Config.Labels["com.docker.compose.service"],
				Running: actual.State.Running, NetworkMode: actual.HostConfig.NetworkMode}, err
		},
		Persist: func(plan composeupdate.UpdatePlan) error {
			return w.Store.Change(id, func(operation *Operation) {
				operation.Plan = &plan
				operation.ExpectedImages = map[string]string{}
				for _, service := range plan.Services {
					operation.ExpectedImages[service.Service] = service.ExpectedImage
				}
			})
		},
	})
	err = w.Updater.UpdateProjectVerified(ctx, members, func(reference string) (string, error) {
		image, err := w.Engine.ImageID(ctx, reference)
		if err != nil || chooseSource {
			// Explicit choices persist only the final, fully validated plan.
			return image, err
		}
		for _, member := range members {
			if self && member.Service == w.Service && member.UpdateAvailable && (member.Image == reference || composeupdate.ReviewedDigestReference(member.Image, reviewed[member.Service]) == reference) {
				old, err := w.Engine.Inspect(ctx, member.ID)
				if err != nil {
					return "", err
				}
				// Reattaching the installed immutable image does not introduce a
				// new worker protocol or storage capability requirement.
				if old.Image != image {
					checkReference := reference
					if len(reviewed) != 0 {
						checkReference = image
					}
					if err := w.Engine.validateWorkerImage(ctx, checkReference, w.Storage.Type == "bind"); err != nil {
						return "", err
					}
				}
			}
		}
		if len(reviewed) != 0 {
			return image, nil // The planner persists one final validated plan.
		}
		err = w.Store.Change(id, func(operation *Operation) {
			if operation.ExpectedImages == nil {
				operation.ExpectedImages = map[string]string{}
			}
			for _, member := range members {
				if member.UpdateAvailable && member.Image == reference {
					operation.ExpectedImages[member.Service] = image
				}
			}
		})
		return image, err
	}, func(c groups.Container, expected string) error {
		verifyCtx, stop := context.WithTimeout(ctx, 5*time.Minute)
		defer stop()
		return w.Engine.Verify(verifyCtx, c.ID, c.Name, expected, self && c.Service == w.Service)
	})
	if err == nil {
		progress("Compose operation completed successfully")
		if len(reviewed) != 0 {
			refresh, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			var changed []groups.Container
			for _, member := range members {
				if reviewed[member.Service] != "" {
					changed = append(changed, member)
				}
			}
			if w.Checker.CheckNow(refresh, changed) != nil {
				progress("The image was verified locally, but the registry could not be rechecked")
			}
		}
	}
	return err
}
