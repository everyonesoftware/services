package composeupdate

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"services/internal/groups"
)

type selectionRunner struct {
	*networkRunner
	pullError error
	afterPull func()
	inputs    *[][]byte
}

func (r selectionRunner) RunInput(ctx context.Context, dir string, args []string, input []byte) error {
	*r.inputs = append(*r.inputs, input)
	return r.Run(ctx, dir, args)
}

func (r selectionRunner) Output(ctx context.Context, dir string, args []string) ([]byte, error) {
	if slices.Contains(args, "ps") && args[len(args)-1] == "--no-trunc" {
		var rows []map[string]string
		for _, service := range []string{"vpn", "services", "child", "unrelated"} {
			id := "old-" + service
			if r.replaced[service] {
				id = "new-" + service
			}
			rows = append(rows, map[string]string{"ID": id, "Project": "shop", "Service": service})
		}
		return json.Marshal(rows)
	}
	return r.networkRunner.Output(ctx, dir, args)
}

func (r selectionRunner) Run(ctx context.Context, dir string, args []string) error {
	if slices.Contains(args, "pull") {
		if r.pullError != nil {
			*r.events = append(*r.events, "pull failed")
			return r.pullError
		}
		if r.afterPull != nil {
			r.afterPull()
		}
	}
	return r.networkRunner.Run(ctx, dir, args)
}

func TestChooseSourceCompose(t *testing.T) {
	chosen := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, service, source, reviewed, image, wantError                       string
		events                                                                  string
		pullError, configDrift, nameDrift, tagDrift, containerDrift, imageMount bool
	}{
		{name: "local only recreates target", service: "child", source: "local", reviewed: chosen, image: chosen, events: "persist,up:child"},
		{name: "local already running skips recreation", service: "vpn", source: "local", reviewed: "sha256:vpn", image: "sha256:vpn", events: "persist"},
		{name: "registry already running skips recreation", service: "child", source: "registry", image: "sha256:child", events: "pull:child,persist"},
		{name: "registry refreshes configured tag", service: "child", source: "registry", image: chosen, events: "pull:child,persist,up:child"},
		{name: "registry pull error leaves containers alone", service: "child", source: "registry", pullError: true, wantError: "registry unavailable", events: "pull failed"},
		{name: "reviewed local tag drift", service: "child", source: "local", reviewed: chosen, image: "sha256:different", wantError: "local image changed"},
		{name: "registry config changed during pull", service: "child", source: "registry", image: chosen, configDrift: true, wantError: "configuration drift", events: "pull:child"},
		{name: "container name changed during pull", service: "child", source: "registry", image: chosen, nameDrift: true, wantError: "configuration drift", events: "pull:child"},
		{name: "registry tag changed before apply", service: "child", source: "registry", image: chosen, tagDrift: true, wantError: "image tag changed", events: "pull:child,persist"},
		{name: "target replaced between plan persistence and apply", service: "child", source: "local", reviewed: chosen, image: chosen, containerDrift: true, wantError: "inventory changed", events: "persist"},
		{name: "environment drift before apply", service: "child", source: "local", reviewed: chosen, image: chosen, wantError: "configuration drift", events: "persist"},
		{name: "image volume could implicitly pull", service: "child", source: "local", reviewed: chosen, image: chosen, imageMount: true, wantError: "image-backed volume"},
		{name: "running sidecars not authorized", service: "vpn", source: "local", reviewed: chosen, image: chosen, wantError: "network dependent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, members, r, ctx, events, persisted := networkFixture(t)
			var inputs [][]byte
			wrapped := selectionRunner{networkRunner: r, inputs: &inputs}
			if tc.pullError {
				wrapped.pullError = errors.New("registry unavailable")
			}
			if tc.configDrift {
				wrapped.afterPull = func() { r.config = strings.Replace(r.config, "child:latest", "child:other", 1) }
			}
			if tc.nameDrift {
				wrapped.afterPull = func() {
					r.config = strings.Replace(r.config, `"image":"child:latest"`, `"image":"child:latest","container_name":"replacement"`, 1)
				}
			}
			if tc.imageMount {
				r.config = strings.Replace(r.config, `"image":"child:latest"`, `"image":"child:latest","volumes":[{"type":"image","source":"other:image","target":"/data"}]`, 1)
			}
			u.runner = wrapped
			ref := tc.service + ":latest"
			runtime := ctx.Value(networkRuntimeKey{}).(NetworkRuntime)
			runtime.CheckNamespaceConsumers = func(context.Context, string) error { return nil }
			if tc.containerDrift {
				persist := runtime.Persist
				runtime.Persist = func(plan UpdatePlan) error {
					r.replaced[tc.service] = true
					return persist(plan)
				}
			}
			if tc.name == "environment drift before apply" {
				persist := runtime.Persist
				runtime.Persist = func(plan UpdatePlan) error {
					r.config = strings.Replace(r.config, `"image":"child:latest"`, `"image":"child:latest","environment":{"CHANGED":"fixture"}`, 1)
					return persist(plan)
				}
			}
			inspect := runtime.Inspect
			runtime.Inspect = func(ctx context.Context, ref string) (NetworkContainer, error) {
				c, err := inspect(ctx, ref)
				if c.Service == tc.service && c.ID == "new-"+tc.service {
					c.Image = tc.image
				}
				return c, err
			}
			ctx = WithNetworkRuntime(ctx, runtime)
			for i := range members {
				members[i].UpdateAvailable = members[i].Service == tc.service
			}
			ctx = WithImageSelection(ctx, ImageSelection{Source: tc.source, Service: tc.service, Reference: ref, RunningImageID: "sha256:" + tc.service, LocalImageID: tc.reviewed})
			lookups, verified := 0, 0
			err := u.UpdateProjectVerified(ctx, members, func(got string) (string, error) {
				if got != ref {
					return "sha256:" + strings.TrimSuffix(got, ":latest"), nil
				}
				lookups++
				if tc.tagDrift && lookups > 1 {
					return "sha256:changed", nil
				}
				return tc.image, nil
			}, func(c groups.Container, id string) error {
				verified++
				if c.Service != tc.service || id != tc.image {
					t.Fatalf("verified %s with %s", c.Service, id)
				}
				return nil
			})
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Errorf("error = %v, want %q", err, tc.wantError)
			}
			if got := strings.Join(*events, ","); got != tc.events {
				t.Errorf("events = %q, want %q", got, tc.events)
			}
			if strings.Contains(tc.events, "persist") && (len(persisted.Services) != 1 || persisted.Services[0].ExpectedImage != tc.image) {
				t.Errorf("persisted reviewed target = %+v", persisted)
			}
			if strings.Contains(tc.events, "up:") && verified != 1 {
				t.Errorf("verifications = %d, want one", verified)
			}
			if strings.Contains(tc.events, "up:") {
				if len(inputs) == 0 {
					t.Fatal("Compose apply received no pinned snapshot")
				}
				var model struct {
					Services map[string]struct{ Image string }
				}
				if err := json.Unmarshal(inputs[len(inputs)-1], &model); err != nil || model.Services[tc.service].Image != strings.TrimPrefix(tc.image, "sha256:") {
					t.Fatalf("Compose apply did not receive an exact image ID for %s: %v", tc.service, err)
				}
			}
			for _, call := range r.calls {
				arg := strings.Join(call.args, " ")
				if slices.Contains(call.args, "pull") && !strings.HasSuffix(arg, "pull --policy always "+tc.service) {
					t.Errorf("missing forced registry refresh: %s", arg)
				}
				if slices.Contains(call.args, "up") && (!strings.Contains(arg, "--pull never --no-build") || !slices.Contains(call.args, "--no-deps") || !slices.Contains(call.args, "--remove-orphans=false")) {
					t.Errorf("unexpected recreation scope: %s", arg)
				}
			}
		})
	}
}
