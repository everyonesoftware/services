package githubapp

import (
	"context"
	"strings"
	"testing"
)

// Adding native delivery must not make automatic publisher removal delete or
// rewrite the shared build/release jobs. Existing notification hooks stay usable.
func TestNativeSharedWorkflowRecognizedButRemovalRequiresManualReview(t *testing.T) {
	app, _ := testApp(t)
	files := fixtureFiles(t)
	sha := baseSHA
	c := fakeClient(t, planTransport(t, files, &sha, nil))
	install, err := c.PlanWorkflow(context.Background(), app, repository)
	if err != nil || !install.Supported || len(install.Files) != 0 {
		t.Fatalf("existing hook unrecognized: %+v %v", install, err)
	}
	removal, err := c.PlanWorkflowRemoval(context.Background(), app, repository)
	if err != nil || removal.Supported || len(removal.Files) != 0 || !strings.Contains(strings.Join(removal.Problems, " "), "manual review") {
		t.Fatalf("shared workflow removal was not blocked: %+v %v", removal, err)
	}
	for _, job := range []string{"  android:", "  windows:", "  release:", "  publish:", "  notify:"} {
		if !strings.Contains(files[".github/workflows/verify-and-publish.yml"], job) {
			t.Fatalf("shared fixture missing %s", job)
		}
	}
}
