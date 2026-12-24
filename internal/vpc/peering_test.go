package vpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func peering(t *testing.T, spec model.VPCPeeringSpec, status model.VPCPeeringStatus) *store.Object {
	s, _ := json.Marshal(spec)
	st, _ := json.Marshal(status)
	return &store.Object{Kind: model.KindVPCPeering, ID: "pcx-1", Spec: s, Status: st}
}

// role labels a container as k3d labels the nodes of a cluster of the
// tools VPC.
func role(r string) map[string]string {
	return map[string]string{"k3d.role": r, "k3d.cluster.network": "t-vpc-tools"}
}

// guarded reports whether a node's guard was set (op -I: its chain drops
// new connections from the accepter's network except from the peers, the
// fake's node address) or removed (op -D).
func guarded(d *runtime.FakeDocker, node, op string) bool {
	for _, cmd := range d.Execs[node] {
		if len(cmd) != 3 || !strings.Contains(cmd[2], "-t mangle "+op+" PREROUTING") {
			continue
		}
		if op == "-D" || strings.Contains(cmd[2], "-s 172.18.0.2 -j RETURN") && strings.Contains(cmd[2], "--ctstate NEW -j DROP") {
			return true
		}
	}
	return false
}

func TestPeering(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	for _, n := range []string{"t-vpc-tools", "t-vpc-dev"} {
		d.EnsureNetwork(ctx, n, nil)
	}
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-tools-server-0", Network: "t-vpc-tools", Labels: role("server")})
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-tools-serverlb", Network: "t-vpc-tools",
		Labels: role("loadbalancer")})
	// A node another peering attached to the tools VPC is not its own.
	d.EnsureNetwork(ctx, "t-vpc-other", nil)
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-other-server-0", Network: "t-vpc-other",
		Labels: map[string]string{"k3d.role": "server", "k3d.cluster.network": "t-vpc-other"}})
	d.Connect(ctx, "t-vpc-tools", "k3d-t-other-server-0", nil)
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-s3", Network: "t-vpc-tools"})
	d.Connect(ctx, "t-vpc-dev", "t-s3", nil)
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-dev-db", Network: "t-vpc-dev"})
	r := &PeeringReconciler{Instance: "t", Docker: d}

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
	if len(st.Attached) != 1 || st.Attached[0] != "k3d-t-tools-server-0" {
		t.Errorf("attached = %v", st.Attached)
	}
	if _, ok := d.Container("k3d-t-tools-server-0").Networks["t-vpc-dev"]; !ok {
		t.Error("tools node not on the dev network")
	}
	if !guarded(d, "k3d-t-tools-server-0", "-I") {
		t.Errorf("tools node not guarded against connections from dev: %v", d.Execs)
	}
	if _, ok := d.Container("t-dev-db").Networks["t-vpc-tools"]; ok {
		t.Error("peering is not one-way")
	}
	// A node added later is picked up; one removed is forgotten.
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-tools-agent-1", Network: "t-vpc-tools", Labels: role("agent")})
	out, _ = r.Reconcile(ctx, peering(t, spec, st))
	if st = out.Status.(model.VPCPeeringStatus); len(st.Attached) != 2 {
		t.Errorf("attached = %v", st.Attached)
	}
	if err := r.Finalize(ctx, peering(t, spec, st)); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Container("k3d-t-tools-agent-1").Networks["t-vpc-dev"]; ok || !guarded(d, "k3d-t-tools-agent-1", "-D") {
		t.Error("still attached, or still guarded, after delete")
	}
}

// Databases of the requester stay out of the accepter's reach; one an
// older peering attached is detached.
func TestPeeringLeavesDatabasesOut(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	for _, n := range []string{"t-vpc-tools", "t-vpc-dev"} {
		d.EnsureNetwork(ctx, n, nil)
	}
	for _, db := range []string{"t-docdb-tools-docdb", "t-rds-old"} {
		d.EnsureContainer(ctx, runtime.ContainerSpec{Name: db, Network: "t-vpc-tools", Aliases: []string{db + ".cotton.internal"}})
	}
	d.Connect(ctx, "t-vpc-dev", "t-rds-old", nil)
	r := &PeeringReconciler{Instance: "t", Docker: d}
	spec := model.VPCPeeringSpec{RequesterVPC: "vpc-tools", AccepterVPC: "vpc-dev", State: "active"}
	out, err := r.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{Attached: []string{"t-rds-old"}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Status.(model.VPCPeeringStatus).Attached; len(got) != 0 {
		t.Errorf("attached = %v", got)
	}
	for _, db := range []string{"t-docdb-tools-docdb", "t-rds-old"} {
		if _, ok := d.Container(db).Networks["t-vpc-dev"]; ok {
			t.Errorf("%s on the accepter network", db)
		}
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
		d.EnsureContainer(ctx, runtime.ContainerSpec{Name: c, Network: "t-vpc-tools", Labels: role("agent")})
	}
	r := &PeeringReconciler{Instance: "t", Docker: failConnect{d, "c"}}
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

// A node attached before its peering recorded it, or whose guard fails,
// leaves no node unguarded.
func TestPeeringGuardsEveryNode(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	for _, n := range []string{"t-vpc-tools", "t-vpc-dev"} {
		d.EnsureNetwork(ctx, n, nil)
	}
	for _, c := range []string{"a", "b"} {
		d.EnsureContainer(ctx, runtime.ContainerSpec{Name: c, Network: "t-vpc-tools", Labels: role("agent")})
	}
	d.Connect(ctx, "t-vpc-dev", "b", nil) // by a pass cut short
	d.ExecFunc = func(name string, _ []string) (int, string) {
		if name == "a" {
			return 4, "iptables: no chain"
		}
		return 0, ""
	}
	r := &PeeringReconciler{Instance: "t", Docker: d}
	spec := model.VPCPeeringSpec{RequesterVPC: "vpc-tools", AccepterVPC: "vpc-dev", State: "active"}
	out, err := r.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{}))
	if err == nil || !guarded(d, "b", "-I") {
		t.Errorf("err %v, b guarded: %v", err, guarded(d, "b", "-I"))
	}
	if got := out.Status.(model.VPCPeeringStatus).Attached; !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("attached = %v", got)
	}
}
