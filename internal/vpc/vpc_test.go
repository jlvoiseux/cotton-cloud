package vpc

import (
	"context"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func TestVPCNetworkWithRegionalServices(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	set := &regional.Set{Instance: "t", Services: map[string]regional.Service{
		"s3": {Name: "s3", Image: "x", ContainerPort: 8333, Hostname: "s3.cotton.internal"},
	}}
	d.EnsureNetwork(ctx, set.NetworkName(), nil)
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-s3", Network: set.NetworkName()})

	r := &Reconciler{Instance: "t", Docker: d, Regional: set}
	o := &store.Object{Kind: model.KindVPC, ID: "vpc-1"}
	out, err := r.Reconcile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status.(model.VPCStatus).Network != "t-vpc-1" {
		t.Errorf("status = %+v", out.Status)
	}
	if aliases := d.Container("t-s3").Networks["t-vpc-1"]; len(aliases) != 1 || aliases[0] != "s3.cotton.internal" {
		t.Errorf("s3 aliases on the VPC network = %v", aliases)
	}

	// Network removal fails while something else is attached, then succeeds.
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-db", Network: "t-vpc-1"})
	if err := r.Finalize(ctx, o); err == nil {
		t.Error("finalize removed a network still in use")
	}
	d.RemoveContainer(ctx, "t-db")
	if err := r.Finalize(ctx, o); err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if _, ok := d.Networks["t-vpc-1"]; ok {
		t.Error("network still there")
	}
}

func TestRegionalServiceNotUpYetIsAttachedLater(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	set := &regional.Set{Instance: "t", Services: map[string]regional.Service{"s3": {Name: "s3", Hostname: "s3.cotton.internal"}}}
	r := &Reconciler{Instance: "t", Docker: d, Regional: set}
	out, err := r.Reconcile(ctx, &store.Object{Kind: model.KindVPC, ID: "vpc-1"})
	if err != nil || out.RequeueAfter == 0 {
		t.Errorf("out = %+v, err %v; want a requeue to attach s3 later", out, err)
	}
}

// A regional service recreated since is attached again on the next pass.
func TestRegionalServiceRecreatedIsReattached(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	set := &regional.Set{Instance: "t", Services: map[string]regional.Service{"s3": {Name: "s3", Hostname: "s3.cotton.internal"}}}
	d.EnsureNetwork(ctx, set.NetworkName(), nil)
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-s3", Network: set.NetworkName()})
	r := &Reconciler{Instance: "t", Docker: d, Regional: set}
	o := &store.Object{Kind: model.KindVPC, ID: "vpc-1"}
	out, err := r.Reconcile(ctx, o)
	if err != nil || out.RequeueAfter == 0 {
		t.Fatalf("out = %+v, err %v; want a resync", out, err)
	}
	d.RemoveContainer(ctx, "t-s3")
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-s3", Network: set.NetworkName()})
	if _, err := r.Reconcile(ctx, o); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Container("t-s3").Networks["t-vpc-1"]; !ok {
		t.Error("s3 not attached again")
	}
}
