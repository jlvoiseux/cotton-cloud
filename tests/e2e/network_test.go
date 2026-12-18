//go:build e2e

package e2e

import (
	"context"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
)

// Milestone 3: VPCs become isolated Docker networks with the regional
// services attached; subnets and IAM are records; re-plan is clean;
// destroy removes networks and records.
func TestNetworkAndRecords(t *testing.T) {
	h := start(t)
	dir := h.copyStack("tests/e2e/testdata/network")
	h.tofu(dir, "init")
	h.tofu(dir, "apply", "-auto-approve")
	h.requireNoChanges(dir)

	ctx := context.Background()
	for _, out := range []string{"dev_vpc_id", "prod_vpc_id"} {
		vpcID := h.tofu(dir, "output", "-raw", out)
		network := model.VPCNetworkName(instance, vpcID)
		s3, err := h.app.Docker.InspectContainer(ctx, h.app.Regional.ContainerName("s3"))
		if err != nil || s3 == nil {
			t.Fatalf("s3 container: %v", err)
		}
		if _, ok := s3.Networks[network]; !ok {
			t.Errorf("s3 not attached to %s (attached: %v)", network, s3.Networks)
		}
	}

	h.tofu(dir, "destroy", "-auto-approve")
	h.waitFor("VPC networks removed", 30e9, func() bool {
		return len(h.managedObjects(model.KindVPC)) == 0
	})
	if left := h.managedObjects(model.KindVPC, model.KindSubnet, model.KindIAMRole, model.KindIAMPolicyAttachment); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	s3, _ := h.app.Docker.InspectContainer(ctx, h.app.Regional.ContainerName("s3"))
	if len(s3.Networks) != 1 {
		t.Errorf("s3 still attached to %v", s3.Networks)
	}
}
