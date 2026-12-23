package vpc

import (
	"context"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// closed reports whether the last rules given to a node drop connections to
// subnet.
func closed(t *testing.T, d *runtime.FakeDocker, node, subnet string) bool {
	t.Helper()
	last := ""
	for _, cmd := range d.Execs[node] {
		if len(cmd) == 3 && strings.Contains(cmd[2], isolationChain) {
			last = cmd[2]
		}
	}
	if last == "" {
		t.Fatalf("%s was given no rules", node)
	}
	return strings.Contains(last, "-d "+subnet+" -m conntrack --ctstate NEW -j DROP")
}

// Nodes are kept out of every VPC but their own and those a peering
// attaches them to.
func TestIsolation(t *testing.T) {
	const tools, dev, prod = "10.0.1.0/24", "10.0.2.0/24", "10.0.3.0/24"
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	d.Subnets = map[string][]string{"t-vpc-tools": {tools}, "t-vpc-dev": {dev}, "t-vpc-prod": {prod}, "other": {"10.0.9.0/24"}}
	for _, id := range []string{"tools", "dev", "prod"} {
		d.EnsureNetwork(ctx, "t-vpc-"+id, runtime.ManagedLabels("t", model.KindVPC, "vpc-"+id))
	}
	d.EnsureNetwork(ctx, "other", nil)
	const node, db = "k3d-t-tools-server-0", "t-rds-tools"
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: node, Network: "t-vpc-tools", Labels: role("server")})
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: db, Network: "t-vpc-tools"})

	iso := &Isolation{Instance: "t", Docker: d}
	vpcs := &Reconciler{Instance: "t", Docker: d, Regional: &regional.Set{Instance: "t"}, Isolation: iso}
	pass := func() {
		t.Helper()
		if out, err := vpcs.Reconcile(ctx, &store.Object{Kind: model.KindVPC, ID: "vpc-tools"}); err != nil || out.RequeueAfter != 0 {
			t.Fatalf("%+v %v", out, err)
		}
	}
	pass()
	if closed(t, d, node, tools) || !closed(t, d, node, dev) || !closed(t, d, node, prod) || closed(t, d, node, "10.0.9.0/24") {
		t.Errorf("rules: %v", d.Execs[node])
	}
	if len(d.Execs[db]) != 0 {
		t.Errorf("a database was given rules: %v", d.Execs[db])
	}

	peerings := &PeeringReconciler{Instance: "t", Docker: d, Isolation: iso}
	spec := model.VPCPeeringSpec{RequesterVPC: "vpc-tools", AccepterVPC: "vpc-dev", State: "active"}
	out, err := peerings.Reconcile(ctx, peering(t, spec, model.VPCPeeringStatus{}))
	if err != nil {
		t.Fatal(err)
	}
	if closed(t, d, node, dev) || !closed(t, d, node, prod) {
		t.Error("the peering did not open dev, and dev only")
	}
	pass()
	if closed(t, d, node, dev) {
		t.Error("the next pass of the VPC closed the peering")
	}
	if err := peerings.Finalize(ctx, peering(t, spec, out.Status.(model.VPCPeeringStatus))); err != nil {
		t.Fatal(err)
	}
	if !closed(t, d, node, dev) {
		t.Error("dev still open after the peering's end")
	}
}

// A node that cannot take its rules yet is tried again soon; its VPC is not
// failed.
func TestIsolationRetries(t *testing.T) {
	ctx := context.Background()
	d := runtime.NewFakeDocker()
	d.EnsureNetwork(ctx, "t-vpc-tools", runtime.ManagedLabels("t", model.KindVPC, "vpc-tools"))
	d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "n", Network: "t-vpc-tools", Labels: role("agent")})
	d.ExecExit = 4
	r := &Reconciler{Instance: "t", Docker: d, Regional: &regional.Set{Instance: "t"}, Isolation: &Isolation{Instance: "t", Docker: d}}
	out, err := r.Reconcile(ctx, &store.Object{Kind: model.KindVPC, ID: "vpc-tools"})
	if err != nil || out.Phase != "" || out.RequeueAfter == 0 {
		t.Errorf("%+v %v, want active and another pass soon", out, err)
	}
}
