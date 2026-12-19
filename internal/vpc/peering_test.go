package vpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func peering(t *testing.T, spec model.VPCPeeringSpec, status model.VPCPeeringStatus) *store.Object {
	s, _ := json.Marshal(spec)
	st, _ := json.Marshal(status)
	return &store.Object{Kind: model.KindVPCPeering, ID: "pcx-1", Spec: s, Status: st}
}

func TestPeering(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	set := &regional.Set{Instance: "t", Services: map[string]regional.Service{"s3": {Name: "s3", Hostname: "s3.cotton.internal"}}}
	for _, n := range []string{"t-vpc-tools", "t-vpc-dev"} {
		d.EnsureNetwork(ctx, n, nil)
	}
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-tools-server-0", Network: "t-vpc-tools"})
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-tools-serverlb", Network: "t-vpc-tools",
		Labels: map[string]string{"k3d.role": "loadbalancer"}})
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-s3", Network: "t-vpc-tools"})
	d.Connect(ctx, "t-vpc-dev", "t-s3", nil)
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-dev-db", Network: "t-vpc-dev"})
	r := &PeeringReconciler{Instance: "t", Docker: d, Regional: set}

	spec := model.VPCPeeringSpec{RequesterVPC: "vpc-tools", AccepterVPC: "vpc-dev", State: "pending-acceptance"}
	if _, err := r.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{})); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Container("k3d-t-tools-server-0").Networks["t-vpc-dev"]; ok {
		t.Fatal("attached before acceptance")
	}
	spec.State = "active"
	out, err := r.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{}))
	if err != nil {
		t.Fatal(err)
	}
	st := out.Status.(model.VPCPeeringStatus)
	if len(st.Attached) != 1 || st.Attached[0] != "k3d-t-tools-server-0" || out.RequeueAfter == 0 {
		t.Errorf("attached = %v (requeue %v)", st.Attached, out.RequeueAfter)
	}
	if _, ok := d.Container("k3d-t-tools-server-0").Networks["t-vpc-dev"]; !ok {
		t.Error("tools node not on the dev network")
	}
	if _, ok := d.Container("t-dev-db").Networks["t-vpc-tools"]; ok {
		t.Error("peering is not one-way")
	}
	// A node added later is picked up; one removed is forgotten.
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-tools-agent-1", Network: "t-vpc-tools"})
	out, _ = r.Reconcile(ctx, peering(t, spec, st))
	if st = out.Status.(model.VPCPeeringStatus); len(st.Attached) != 2 {
		t.Errorf("attached = %v", st.Attached)
	}
	if err := r.Finalize(ctx, peering(t, spec, st)); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Container("k3d-t-tools-agent-1").Networks["t-vpc-dev"]; ok {
		t.Error("still attached after delete")
	}
}

func TestPeeringPassesAliases(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	for _, n := range []string{"t-vpc-tools", "t-vpc-dev"} {
		d.EnsureNetwork(ctx, n, nil)
	}
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-docdb-tools-docdb", Network: "t-vpc-tools",
		Aliases: []string{"tools-docdb.docdb.cotton.internal"}})
	r := &PeeringReconciler{Instance: "t", Docker: d, Regional: &regional.Set{Instance: "t"}}
	spec := model.VPCPeeringSpec{RequesterVPC: "vpc-tools", AccepterVPC: "vpc-dev", State: "active"}
	if _, err := r.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{})); err != nil {
		t.Fatal(err)
	}
	got := d.Container("t-docdb-tools-docdb").Networks["t-vpc-dev"]
	if len(got) != 1 || got[0] != "tools-docdb.docdb.cotton.internal" {
		t.Errorf("aliases on the accepter network = %v", got)
	}
}

// failConnect fails to attach one container.
type failConnect struct {
	*runtime.FakeDocker
	name string
}

func (f failConnect) Connect(ctx context.Context, network, container string, aliases []string) error {
	if container == f.name {
		return errors.New("connect failed")
	}
	return f.FakeDocker.Connect(ctx, network, container, aliases)
}

// A pass that fails partway records what it attached, for Finalize.
func TestPeeringPartialFailure(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	for _, n := range []string{"t-vpc-tools", "t-vpc-dev"} {
		d.EnsureNetwork(ctx, n, nil)
	}
	for _, c := range []string{"a", "b", "c"} {
		d.EnsureContainer(ctx, runtime.ContainerSpec{Name: c, Network: "t-vpc-tools"})
	}
	r := &PeeringReconciler{Instance: "t", Docker: failConnect{d, "c"}, Regional: &regional.Set{Instance: "t"}}
	spec := model.VPCPeeringSpec{RequesterVPC: "vpc-tools", AccepterVPC: "vpc-dev", State: "active"}
	out, err := r.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{Attached: []string{"old"}}))
	if err == nil {
		t.Fatal("no error")
	}
	got := out.Status.(model.VPCPeeringStatus).Attached
	if !slices.Equal(got, []string{"old", "a", "b"}) {
		t.Errorf("attached = %v", got)
	}
}
