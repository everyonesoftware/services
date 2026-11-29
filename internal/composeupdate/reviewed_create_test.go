package composeupdate

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"services/internal/groups"
)

type reviewedCreateRunner struct {
	*selectionRunner
	beforeCreate func([]string, []byte)
}

func (r reviewedCreateRunner) RunInput(ctx context.Context, dir string, args []string, input []byte) error {
	if slices.Contains(args, "up") {
		r.beforeCreate(args, input)
	}
	return r.selectionRunner.RunInput(ctx, dir, args, input)
}

func TestReviewedDigestPinsCreationAndNetworkDependents(t *testing.T) {
	u, members, runner, runtime, events, plan := reviewedFixture(t)
	members[2].State = "exited"
	members[3].UpdateAvailable = true // Not authorized by the reviewed map.
	digest := "sha256:" + strings.Repeat("b", 64)
	newImage, wrongImage := testRunningImage("new-vpn"), testRunningImage("late-retag")
	created := map[string]string{}
	lookups := 0
	u.runner = reviewedCreateRunner{runner, func(args []string, input []byte) {
		service := args[len(args)-1]
		// At creation the configured tag has moved; only the literal image ID
		// in stdin can select the original image instead of the new tag target.
		image, labels := snapshotService(t, input, service)
		if !fullImageID.MatchString("sha256:" + image) {
			created[service] = wrongImage
		} else {
			created[service] = "sha256:" + image
		}
		if labels[groups.PinnedComposeImageLabel] != service+":latest" || labels[groups.PinnedComposeFilesLabel] == "" || labels[groups.PinnedComposeWorkingDirLabel] == "" {
			t.Errorf("missing source metadata for %s: %v", service, labels)
		}
		if !slices.Contains(args, "--no-deps") || !slices.Contains(args, "--no-build") || !slices.Contains(args, "never") {
			t.Errorf("creation may alter unapproved scope: %v", args)
		}
	}}
	inspect := runtime.Inspect
	runtime.Inspect = func(ctx context.Context, ref string) (NetworkContainer, error) {
		c, err := inspect(ctx, ref)
		if c.ID == "new-"+c.Service {
			c.Image = created[c.Service]
		}
		return c, err
	}
	var checked []string
	runtime.CheckNamespaceScope = func(_ context.Context, target string, networkEdges map[string]string) error {
		checked = append(checked, target)
		if len(networkEdges) != 1 || networkEdges["old-services"] != "old-vpn" {
			t.Errorf("unverified network scope: %v", networkEdges)
		}
		return nil
	}
	ctx := WithReviewedDigests(WithNetworkRuntime(context.Background(), runtime), map[string]string{"vpn": digest})
	err := u.UpdateProjectVerified(ctx, members, func(ref string) (string, error) {
		lookups++
		if ref != "docker.io/library/vpn@"+digest {
			return "", fmt.Errorf("unexpected image lookup %s", ref)
		}
		return newImage, nil
	}, func(c groups.Container, id string) error {
		if id != created[c.Service] {
			return fmt.Errorf("created %s with %s, expected %s", c.Service, created[c.Service], id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*events, ","); got != "pull:vpn,persist,stop:services,up:vpn,up:services" {
		t.Fatalf("events %s", got)
	}
	if len(plan.Services) != 3 || plan.Services[0].ExpectedImage != newImage || plan.Services[1].ExpectedImage != testRunningImage("services") || plan.Services[2].Reason != "preserve stopped" {
		t.Fatalf("unexpected persisted scope: %+v", plan)
	}
	if !slices.Contains(checked, "old-vpn") || !slices.Contains(checked, "old-services") || lookups != 1 {
		t.Fatalf("checked = %v, image lookups = %d", checked, lookups)
	}
}

func TestReviewedDigestSkipsIndependentAlreadyRunningBranch(t *testing.T) {
	u, members, runner, runtime, events, plan := reviewedFixture(t)
	digest := "sha256:" + strings.Repeat("b", 64)
	newImage := testRunningImage("new-unrelated")
	var created string
	u.runner = reviewedCreateRunner{runner, func(args []string, input []byte) {
		if service := args[len(args)-1]; service != "unrelated" {
			t.Fatalf("unexpected recreation of %s", service)
		}
		image, _ := snapshotService(t, input, "unrelated")
		created = "sha256:" + image
	}}
	inspect := runtime.Inspect
	runtime.Inspect = func(ctx context.Context, ref string) (NetworkContainer, error) {
		c, err := inspect(ctx, ref)
		if c.ID == "new-unrelated" {
			c.Image = created
		}
		return c, err
	}
	approved := map[string]string{"vpn": digest, "unrelated": digest}
	ctx := WithReviewedDigests(WithNetworkRuntime(context.Background(), runtime), approved)
	delete(approved, "vpn") // The operation owns a copy of the reviewed selection.
	err := u.UpdateProjectVerified(ctx, members, func(ref string) (string, error) {
		switch ref {
		case "docker.io/library/vpn@" + digest:
			return testRunningImage("vpn"), nil
		case "docker.io/library/unrelated@" + digest:
			return newImage, nil
		default:
			return "", fmt.Errorf("unexpected image lookup %s", ref)
		}
	}, func(groups.Container, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*events, ","); got != "pull:unrelated,persist,up:unrelated" {
		t.Fatalf("unexpected mutations: %s", got)
	}
	if pull := runner.calls[0].args; !slices.Equal(pull[len(pull)-2:], []string{"vpn", "unrelated"}) {
		t.Fatalf("wrong pull scope: %v", pull)
	}
	if len(plan.Services) != 2 || plan.Services[0].Reason != "already running" || plan.Services[1].ExpectedImage != newImage {
		t.Fatalf("unexpected plan: %+v", plan.Services)
	}
}
