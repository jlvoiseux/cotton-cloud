package autoscaler

import (
	"context"
	"fmt"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/autoscaler/protos"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func nodegroup(t *testing.T, st *store.Store, name string, spec model.EKSNodegroupSpec, autoscaled bool) {
	t.Helper()
	spec.Cluster, spec.Name = "dev", name
	tags := map[string]string{}
	if autoscaled {
		tags[TagEnabled] = "true"
	}
	id := model.NodegroupID("dev", name)
	if _, err := st.Create(model.KindEKSNodegroup, id, "dev", spec, tags); err != nil {
		t.Fatal(err)
	}
	var nodes []string
	for _, i := range spec.NodeIndices() {
		nodes = append(nodes, model.K3dNodeName("cc", "dev", name, i))
	}
	st.UpdateStatus(model.KindEKSNodegroup, id, store.StatusUpdate{Phase: store.PhaseActive, Status: model.EKSNodegroupStatus{
		Nodes: nodes, Labels: map[string]string{"role": name}, MemoryBytes: 2 << 30, VCPUs: 2}})
}

func client(t *testing.T, st *store.Store) protos.CloudProviderClient {
	l := &Listeners{Instance: "cc", Store: st, Host: "127.0.0.1"}
	t.Cleanup(l.Shutdown)
	port, err := l.Ensure("dev")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := l.Ensure("dev"); again != port {
		t.Errorf("second Ensure moved the port: %d, %d", port, again)
	}
	conn, err := grpc.NewClient(fmt.Sprintf("127.0.0.1:%d", port), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return protos.NewCloudProviderClient(conn)
}

func spec(st *store.Store, name string) model.EKSNodegroupSpec {
	o, _ := st.Get(model.KindEKSNodegroup, model.NodegroupID("dev", name))
	var s model.EKSNodegroupSpec
	o.DecodeSpec(&s)
	return s
}

func TestProvider(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	nodegroup(t, st, "system", model.EKSNodegroupSpec{MinSize: 1, MaxSize: 2, DesiredSize: 1}, false)
	nodegroup(t, st, "load", model.EKSNodegroupSpec{MinSize: 0, MaxSize: 3, DesiredSize: 2}, true)
	c := client(t, st)
	ctx := context.Background()

	groups, err := c.NodeGroups(ctx, &protos.NodeGroupsRequest{})
	if err != nil || len(groups.NodeGroups) != 1 || groups.NodeGroups[0].Id != "dev/load" || groups.NodeGroups[0].MaxSize != 3 {
		t.Fatalf("node groups: %v %v", groups, err)
	}
	ng, err := c.NodeGroupForNode(ctx, &protos.NodeGroupForNodeRequest{Node: &protos.ExternalGrpcNode{ProviderID: "k3s://cc-dev-load-1"}})
	if err != nil || ng.NodeGroup.Id != "dev/load" {
		t.Errorf("for node: %v %v", ng, err)
	}
	ng, _ = c.NodeGroupForNode(ctx, &protos.NodeGroupForNodeRequest{Node: &protos.ExternalGrpcNode{ProviderID: "k3s://cc-dev-system-0"}})
	if ng.NodeGroup.Id != "" {
		t.Errorf("system node in group %q", ng.NodeGroup.Id)
	}
	nodes, err := c.NodeGroupNodes(ctx, &protos.NodeGroupNodesRequest{Id: "dev/load"})
	if err != nil || len(nodes.Instances) != 2 || nodes.Instances[1].Id != "k3s://cc-dev-load-1" ||
		nodes.Instances[1].Status.InstanceState != protos.InstanceStatus_instanceRunning {
		t.Errorf("nodes: %v %v", nodes, err)
	}
	tmpl, err := c.NodeGroupTemplateNodeInfo(ctx, &protos.NodeGroupTemplateNodeInfoRequest{Id: "dev/load"})
	if err != nil {
		t.Fatal(err)
	}
	var node corev1.Node
	if err := node.Unmarshal(tmpl.NodeInfo); err != nil {
		t.Fatal(err)
	}
	if node.Labels["role"] != "load" || node.Status.Allocatable.Memory().Value() != (2<<30)-(256<<20) || node.Spec.ProviderID == "" {
		t.Errorf("template: %+v", node)
	}

	if _, err := c.NodeGroupIncreaseSize(ctx, &protos.NodeGroupIncreaseSizeRequest{Id: "dev/load", Delta: 2}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("past max: %v", err)
	}
	if _, err := c.NodeGroupIncreaseSize(ctx, &protos.NodeGroupIncreaseSizeRequest{Id: "dev/load", Delta: 1}); err != nil {
		t.Fatal(err)
	}
	if s := spec(st, "load"); s.DesiredSize != 3 {
		t.Errorf("desired = %d", s.DesiredSize)
	}
	// The autoscaler drains node 1 and deletes it: node 1, not node 2, goes.
	if _, err := c.NodeGroupDeleteNodes(ctx, &protos.NodeGroupDeleteNodesRequest{Id: "dev/load",
		Nodes: []*protos.ExternalGrpcNode{{ProviderID: "k3s://cc-dev-load-1", Name: "cc-dev-load-1"}}}); err != nil {
		t.Fatal(err)
	}
	if s := spec(st, "load"); s.DesiredSize != 2 || len(s.NodeIndices()) != 2 || s.NodeIndices()[1] != 2 {
		t.Errorf("after delete: %+v %v", s, s.NodeIndices())
	}
	if _, err := c.NodeGroupDeleteNodes(ctx, &protos.NodeGroupDeleteNodesRequest{Id: "dev/load",
		Nodes: []*protos.ExternalGrpcNode{{Name: "cc-dev-system-0"}}}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("deleting another group's node: %v", err)
	}
	// Node 2 never registered (status lists nodes 0 and 1): its target may go.
	if _, err := c.NodeGroupDecreaseTargetSize(ctx, &protos.NodeGroupDecreaseTargetSizeRequest{Id: "dev/load", Delta: -1}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := c.NodeGroupTargetSize(ctx, &protos.NodeGroupTargetSizeRequest{Id: "dev/load"}); ts.TargetSize != 1 {
		t.Errorf("target = %d", ts.TargetSize)
	}
	if _, err := c.NodeGroupDecreaseTargetSize(ctx, &protos.NodeGroupDecreaseTargetSizeRequest{Id: "dev/load", Delta: -1}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("decreasing below registered nodes: %v", err)
	}
	if _, err := c.NodeGroupTargetSize(ctx, &protos.NodeGroupTargetSizeRequest{Id: "dev/system"}); status.Code(err) != codes.NotFound {
		t.Errorf("not autoscaled: %v", err)
	}
	if _, err := c.NodeGroupGetOptions(ctx, &protos.NodeGroupAutoscalingOptionsRequest{Id: "dev/load"}); status.Code(err) != codes.Unimplemented {
		t.Errorf("options: %v", err)
	}
}

func TestFixedPortsNodeStays(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	nodegroup(t, st, "edge", model.EKSNodegroupSpec{MinSize: 0, MaxSize: 2, DesiredSize: 2,
		Ports: []model.FixedPort{{Host: 8443, Node: 30443, Protocol: "tcp"}}}, true)
	s := &Server{Instance: "cc", Cluster: "dev", Store: st}
	_, err := s.NodeGroupDeleteNodes(context.Background(), &protos.NodeGroupDeleteNodesRequest{Id: "dev/edge",
		Nodes: []*protos.ExternalGrpcNode{{Name: "cc-dev-edge-0"}}})
	if status.Code(err) != codes.FailedPrecondition {
		t.Errorf("deleting node 0 of a group with fixed ports: %v", err)
	}
}

func TestObjects(t *testing.T) {
	objs := Objects("host.k3d.internal", 4600)
	if len(objs) != 5 {
		t.Fatalf("%d objects", len(objs))
	}
}
