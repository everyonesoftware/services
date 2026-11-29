package composeupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"services/internal/groups"
)

func reviewedFixture(t *testing.T) (*Updater, []groups.Container, *selectionRunner, NetworkRuntime, *[]string, *UpdatePlan) {
	t.Helper()
	u, members, r, ctx, events, plan := networkFixture(t)
	wrapped := &selectionRunner{networkRunner: r, inputs: new([][]byte)}
	u.runner = wrapped
	runtime := ctx.Value(networkRuntimeKey{}).(NetworkRuntime)
	runtime.CheckNamespaceConsumers = func(context.Context, string) error { return nil }
	inspect := runtime.Inspect
	runtime.Inspect = func(ctx context.Context, ref string) (NetworkContainer, error) {
		c, err := inspect(ctx, ref)
		c.Image = testRunningImage(c.Service)
		return c, err
	}
	return u, members, wrapped, runtime, events, plan
}

func testRunningImage(service string) string { return fmt.Sprintf("sha256:%064x", service) }

func snapshotService(t *testing.T, input []byte, service string) (string, map[string]string) {
	t.Helper()
	var model struct {
		Services map[string]struct {
			Image  string
			Labels map[string]string
		}
	}
	if err := json.Unmarshal(input, &model); err != nil {
		t.Fatal(err)
	}
	return model.Services[service].Image, model.Services[service].Labels
}

func TestReviewedDigestAlreadyRunningDoesNotRestart(t *testing.T) {
	u, members, runner, runtime, events, plan := reviewedFixture(t)
	digest := "sha256:" + strings.Repeat("a", 64)
	ctx := WithReviewedDigests(WithNetworkRuntime(context.Background(), runtime), map[string]string{"vpn": digest})
	err := u.UpdateProjectVerified(ctx, members, func(ref string) (string, error) {
		if !strings.HasSuffix(ref, "vpn@"+digest) {
			return "", fmt.Errorf("unexpected lookup %s", ref)
		}
		return testRunningImage("vpn"), nil
	}, func(groups.Container, string) error { t.Fatal("no-op must not verify a replacement"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*events, ","); got != "pull:vpn,persist" {
		t.Fatalf("events %s", got)
	}
	if len(*runner.inputs) != 1 {
		t.Fatal("expected private pull only")
	}
	image, _ := snapshotService(t, (*runner.inputs)[0], "vpn")
	if image != "docker.io/library/vpn@"+digest || !slices.Contains(runner.calls[0].args, "--policy") || !slices.Contains(runner.calls[0].args, "always") {
		t.Fatalf("pull is not bound to manifest: %s, %v", image, runner.calls[0].args)
	}
	if len(plan.Services) != 1 || plan.Services[0].Reason != "already running" || plan.Services[0].ExpectedImage != testRunningImage("vpn") {
		t.Fatalf("unexpected no-op plan: %+v", plan)
	}
}
