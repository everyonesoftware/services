package composeupdate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"services/internal/groups"
)

func TestReviewedDigestRefusesDriftBeforeContainerMutation(t *testing.T) {
	for _, tc := range []struct{ name, wantError, events string }{
		{"config during pull", "configuration drift", "pull:child"},
		{"inventory after persist", "inventory changed", "pull:child,persist"},
		{"namespace after persist", "unexpected PID consumer", "pull:child,persist"},
		{"approved service stopped", "running project scope", ""},
		{"alternate image platform", "explicit platform", ""},
		{"image-backed mount", "image-backed volume", "pull:child"},
		{"shared IPC config", "IPC sharing", "pull:child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, members, runner, runtime, events, _ := reviewedFixture(t)
			digest := "sha256:" + strings.Repeat("b", 64)
			approved := map[string]string{"child": digest}
			switch tc.name {
			case "config during pull":
				runner.afterPull = func() {
					runner.config = strings.Replace(runner.config, `"image":"child:latest"`, `"image":"child:latest","container_name":"later"`, 1)
				}
			case "inventory after persist":
				persist := runtime.Persist
				runtime.Persist = func(plan UpdatePlan) error { runner.replaced["unrelated"] = true; return persist(plan) }
			case "namespace after persist":
				runtime.CheckNamespaceConsumers = func(context.Context, string) error { return errors.New("unexpected PID consumer") }
			case "approved service stopped":
				approved["unrelated"] = digest
				members[3].State = "exited"
			case "alternate image platform":
				runner.config = strings.Replace(runner.config, `"image":"child:latest"`, `"image":"child:latest","platform":"linux/arm64"`, 1)
			case "image-backed mount":
				runner.config = strings.Replace(runner.config, `"image":"child:latest"`, `"image":"child:latest","volumes":[{"type":"image","source":"unreviewed:latest","target":"/data"}]`, 1)
			case "shared IPC config":
				runner.config = strings.Replace(runner.config, `"image":"child:latest"`, `"image":"child:latest","ipc":"service:services"`, 1)
			}
			ctx := WithReviewedDigests(WithNetworkRuntime(context.Background(), runtime), approved)
			err := u.UpdateProjectVerified(ctx, members, func(string) (string, error) { return testRunningImage("new-child"), nil }, func(groups.Container, string) error { t.Error("unexpected verification"); return nil })
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("error = %v, want %s", err, tc.wantError)
			}
			if got := strings.Join(*events, ","); got != tc.events {
				t.Errorf("events %s, want %s", got, tc.events)
			}
		})
	}
}

func TestReviewedDigestAlreadyRunningDependentCannotBeRestarted(t *testing.T) {
	u, members, _, runtime, events, _ := reviewedFixture(t)
	digest := "sha256:" + strings.Repeat("b", 64)
	ctx := WithReviewedDigests(WithNetworkRuntime(context.Background(), runtime), map[string]string{"vpn": digest, "services": digest})
	err := u.UpdateProjectVerified(ctx, members, func(ref string) (string, error) {
		if strings.Contains(ref, "/services@") {
			return testRunningImage("services"), nil
		}
		return testRunningImage("new-vpn"), nil
	}, func(groups.Container, string) error { t.Error("unexpected verification"); return nil })
	if err == nil || !strings.Contains(err.Error(), "already-running reviewed service services") {
		t.Fatalf("error = %v", err)
	}
	if got := strings.Join(*events, ","); got != "pull:services" {
		t.Fatalf("unexpected writes: %s", got)
	}
}

func TestReviewedDependentAlreadyCurrentAtPreflightCannotBeRestarted(t *testing.T) {
	u, members, _, runtime, events, _ := reviewedFixture(t)
	digest := "sha256:" + strings.Repeat("b", 64)
	ctx := WithReviewedDigests(WithNetworkRuntime(context.Background(), runtime), map[string]string{"vpn": digest})
	alreadyCurrent := map[string]bool{"services": true}
	ctx = WithAlreadyCurrentServices(ctx, alreadyCurrent)
	delete(alreadyCurrent, "services") // The operation owns its preflight result.
	err := u.UpdateProjectVerified(ctx, members, func(ref string) (string, error) {
		if ref != "docker.io/library/vpn@"+digest {
			t.Fatalf("unexpected image lookup %s", ref)
		}
		return testRunningImage("new-vpn"), nil
	}, func(groups.Container, string) error { t.Error("unexpected verification"); return nil })
	if err == nil || !strings.Contains(err.Error(), "already-running reviewed service services") {
		t.Errorf("error = %v, want refusal to reattach already-running reviewed service", err)
	}
	if got := strings.Join(*events, ","); got != "pull:vpn" {
		t.Errorf("expected only the provider pull, got %s", got)
	}
}
