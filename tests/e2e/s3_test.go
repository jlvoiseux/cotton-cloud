//go:build e2e

package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/aws/s3control"
)

// Milestone 2: the S3 store runs, the bootstrap creates the state bucket,
// and a stack keeps its state there with native locking.
func TestRemoteStateOnCottonS3(t *testing.T) {
	h := start(t)

	boot := h.copyStack(filepath.Join("..", "..", "platform", "bootstrap"))
	h.tofu(boot, "init")
	h.tofu(boot, "apply", "-auto-approve", "-var", "s3_use_path_style=true")
	h.requireNoChanges(boot, "-var", "s3_use_path_style=true")

	stack := h.copyStack(filepath.Join("testdata", "remote-state"))
	h.tofu(stack, "init", "-backend-config=use_path_style=true")
	h.tofu(stack, "apply", "-auto-approve")
	if out := h.tofu(stack, "output", "-raw", "marker"); out != "stored remotely" {
		t.Errorf("output = %q", out)
	}
	// The state is in the bucket: a second working copy sees it.
	other := h.copyStack(filepath.Join("testdata", "remote-state"))
	h.tofu(other, "init", "-backend-config=use_path_style=true")
	if out := h.tofu(other, "state", "list"); !strings.Contains(out, "terraform_data.marker") {
		t.Errorf("state not shared through S3:\n%s", out)
	}
	h.tofu(stack, "destroy", "-auto-approve")

	// Emptying the bucket is the bootstrap's job in real life; force it here.
	h.tofu(boot, "destroy", "-auto-approve", "-var", "s3_use_path_style=true", "-var", "force_destroy=true")
	if left := h.managedObjects(s3control.Kind); len(left) != 0 {
		t.Errorf("bucket tags left behind: %v", left)
	}
}
