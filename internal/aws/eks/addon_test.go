package eks_test

import (
	"context"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func TestAddonLifecycle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "dev")
	name := sdkaws.String(model.AddonObservability)

	out, err := f.c.CreateAddon(ctx, &sdkeks.CreateAddonInput{ClusterName: sdkaws.String("dev"), AddonName: name})
	if err != nil {
		t.Fatalf("CreateAddon: %v", err)
	}
	if out.Addon.Status != types.AddonStatusCreating || sdkaws.ToString(out.Addon.AddonVersion) != model.Addons[model.AddonObservability].Version {
		t.Errorf("addon = %+v", out.Addon)
	}
	if _, err := f.c.CreateAddon(ctx, &sdkeks.CreateAddonInput{ClusterName: sdkaws.String("dev"), AddonName: name}); code(err) != "ResourceInUseException" {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := f.c.CreateAddon(ctx, &sdkeks.CreateAddonInput{ClusterName: sdkaws.String("dev"), AddonName: sdkaws.String("aws-efs-csi-driver")}); code(err) != "CottonCloudNotImplemented" {
		t.Errorf("unknown add-on: %v", err)
	}

	f.st.UpdateStatus(model.KindEKSAddon, "dev/"+*name, store.StatusUpdate{Phase: store.PhaseActive})
	d, err := f.c.DescribeAddon(ctx, &sdkeks.DescribeAddonInput{ClusterName: sdkaws.String("dev"), AddonName: name})
	if err != nil || d.Addon.Status != types.AddonStatusActive {
		t.Fatalf("describe: %+v, %v", d, err)
	}
	l, err := f.c.ListAddons(ctx, &sdkeks.ListAddonsInput{ClusterName: sdkaws.String("dev")})
	if err != nil || len(l.Addons) != 1 || l.Addons[0] != *name {
		t.Errorf("list: %+v, %v", l, err)
	}
	v, err := f.c.DescribeAddonVersions(ctx, &sdkeks.DescribeAddonVersionsInput{AddonName: name})
	if err != nil || len(v.Addons) != 1 || len(v.Addons[0].AddonVersions) != 1 {
		t.Errorf("versions: %+v, %v", v, err)
	}

	// An update is in progress until the reconciler converges.
	up, err := f.c.UpdateAddon(ctx, &sdkeks.UpdateAddonInput{ClusterName: sdkaws.String("dev"), AddonName: name, ConfigurationValues: sdkaws.String("{}")})
	if err != nil || up.Update.Status != types.UpdateStatusInProgress {
		t.Fatalf("update: %+v, %v", up, err)
	}
	o, _ := f.st.Get(model.KindEKSAddon, "dev/"+*name)
	f.st.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
	du, err := f.c.DescribeUpdate(ctx, &sdkeks.DescribeUpdateInput{Name: sdkaws.String("dev"), AddonName: name, UpdateId: up.Update.Id})
	if err != nil || du.Update.Status != types.UpdateStatusSuccessful {
		t.Errorf("describe update: %+v, %v", du, err)
	}

	// Deleting the cluster deletes its add-ons.
	if _, err := f.c.DeleteCluster(ctx, &sdkeks.DeleteClusterInput{Name: sdkaws.String("dev")}); err != nil {
		t.Fatal(err)
	}
	o, err = f.st.Get(model.KindEKSAddon, "dev/"+*name)
	if err != nil || !o.Deleting {
		t.Errorf("add-on after cluster delete: %+v, %v", o, err)
	}
}
