// Package autoscaler serves the cluster autoscaler's externalgrpc cloud
// provider: the upstream cluster-autoscaler, running in a cluster, scales
// that cluster's node groups through Cotton Cloud.
//
// A node group takes part when it carries the auto-discovery tags the
// AWS provider of the autoscaler uses (k8s.io/cluster-autoscaler/enabled),
// between its min and max sizes. Growing raises its desired size; the
// node group reconciler adds the nodes. Shrinking removes the very node
// the autoscaler drained (model.EKSNodegroupSpec.RemoveNode).
//
// Each cluster gets its own listener: the autoscaler's config names an
// address only, so the port tells clusters apart.
package autoscaler

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/autoscaler/protos"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// TagEnabled marks a node group for the autoscaler, as on AWS.
const TagEnabled = "k8s.io/cluster-autoscaler/enabled"

// ProviderPrefix is k3s's node provider id prefix.
const ProviderPrefix = "k3s://"

// Enabled reports whether a node group is autoscaled.
func Enabled(tags map[string]string) bool {
	v, ok := tags[TagEnabled]
	return ok && v != "false"
}

// Server is one cluster's cloud provider.
type Server struct {
	protos.UnimplementedCloudProviderServer
	Instance string
	Cluster  string
	Store    *store.Store
}

type group struct {
	o      *store.Object
	spec   model.EKSNodegroupSpec
	status model.EKSNodegroupStatus
}

func (s *Server) groups() ([]group, error) {
	objs, err := s.Store.ListChildren(model.KindEKSNodegroup, s.Cluster)
	if err != nil {
		return nil, err
	}
	var out []group
	for _, o := range objs {
		if o.Deleting || !Enabled(o.Tags) {
			continue
		}
		g := group{o: o}
		o.DecodeSpec(&g.spec)
		o.DecodeStatus(&g.status)
		out = append(out, g)
	}
	return out, nil
}

func (s *Server) group(id string) (group, error) {
	gs, err := s.groups()
	if err != nil {
		return group{}, status.Error(codes.Internal, err.Error())
	}
	for _, g := range gs {
		if g.o.ID == id {
			return g, nil
		}
	}
	return group{}, status.Errorf(codes.NotFound, "node group %s is not autoscaled in cluster %s", id, s.Cluster)
}

func (g group) proto() *protos.NodeGroup {
	return &protos.NodeGroup{Id: g.o.ID, MinSize: int32(g.spec.MinSize), MaxSize: int32(g.spec.MaxSize),
		Debug: fmt.Sprintf("%s desired=%d nodes=%v", g.o.ID, g.spec.DesiredSize, g.spec.NodeIndices())}
}

func (s *Server) NodeGroups(ctx context.Context, _ *protos.NodeGroupsRequest) (*protos.NodeGroupsResponse, error) {
	gs, err := s.groups()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	res := &protos.NodeGroupsResponse{}
	for _, g := range gs {
		res.NodeGroups = append(res.NodeGroups, g.proto())
	}
	return res, nil
}

func nodeName(n *protos.ExternalGrpcNode) string {
	if id := n.GetProviderID(); strings.HasPrefix(id, ProviderPrefix) {
		return strings.TrimPrefix(id, ProviderPrefix)
	}
	return n.GetName()
}

// index returns the node's index in g, or -1.
func (s *Server) index(g group, name string) int {
	prefix := strings.TrimSuffix(model.K3dNodeName(s.Instance, g.spec.Cluster, g.spec.Name, 0), "0")
	if !strings.HasPrefix(name, prefix) {
		return -1
	}
	i, err := strconv.Atoi(strings.TrimPrefix(name, prefix))
	if err != nil {
		return -1
	}
	return i
}

func (s *Server) NodeGroupForNode(ctx context.Context, req *protos.NodeGroupForNodeRequest) (*protos.NodeGroupForNodeResponse, error) {
	gs, err := s.groups()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	name := nodeName(req.GetNode())
	for _, g := range gs {
		if i := s.index(g, name); i >= 0 {
			return &protos.NodeGroupForNodeResponse{NodeGroup: g.proto()}, nil
		}
	}
	// Not autoscaled (the system group, the server node): an empty id.
	return &protos.NodeGroupForNodeResponse{NodeGroup: &protos.NodeGroup{}}, nil
}

func (s *Server) NodeGroupTargetSize(ctx context.Context, req *protos.NodeGroupTargetSizeRequest) (*protos.NodeGroupTargetSizeResponse, error) {
	g, err := s.group(req.GetId())
	if err != nil {
		return nil, err
	}
	return &protos.NodeGroupTargetSizeResponse{TargetSize: int32(g.spec.DesiredSize)}, nil
}

// resize changes a group's spec. The API may change it at the same time:
// the change is retried on the latest spec rather than lost.
func (s *Server) resize(id string, change func(g group, spec *model.EKSNodegroupSpec) error) error {
	g, err := s.group(id)
	if err != nil {
		return err
	}
	err = store.MutateSpec(s.Store, model.KindEKSNodegroup, g.o.ID, func(o *store.Object, spec *model.EKSNodegroupSpec) error {
		if o.Deleting || !Enabled(o.Tags) {
			return status.Errorf(codes.NotFound, "node group %s is not autoscaled in cluster %s", id, s.Cluster)
		}
		g := group{o: o, spec: *spec}
		o.DecodeStatus(&g.status)
		return change(g, spec)
	})
	if _, ok := status.FromError(err); !ok {
		return status.Error(codes.Internal, err.Error())
	}
	return err
}

func (s *Server) NodeGroupIncreaseSize(ctx context.Context, req *protos.NodeGroupIncreaseSizeRequest) (*protos.NodeGroupIncreaseSizeResponse, error) {
	err := s.resize(req.GetId(), func(g group, spec *model.EKSNodegroupSpec) error {
		n := spec.DesiredSize + int(req.GetDelta())
		if req.GetDelta() <= 0 {
			return status.Errorf(codes.InvalidArgument, "size increase must be positive, got %d", req.GetDelta())
		}
		if n > spec.MaxSize {
			return status.Errorf(codes.InvalidArgument, "size increase too large: desired %d, max %d", n, spec.MaxSize)
		}
		spec.Resize(n)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &protos.NodeGroupIncreaseSizeResponse{}, nil
}

func (s *Server) NodeGroupDeleteNodes(ctx context.Context, req *protos.NodeGroupDeleteNodesRequest) (*protos.NodeGroupDeleteNodesResponse, error) {
	err := s.resize(req.GetId(), func(g group, spec *model.EKSNodegroupSpec) error {
		for _, n := range req.GetNodes() {
			name := nodeName(n)
			i := s.index(g, name)
			if i < 0 {
				return status.Errorf(codes.InvalidArgument, "node %s is not in node group %s", name, g.o.ID)
			}
			if i == 0 && len(spec.Ports) > 0 {
				return status.Errorf(codes.FailedPrecondition, "node %s publishes the group's fixed ports and stays", name)
			}
			if spec.DesiredSize-1 < spec.MinSize {
				return status.Errorf(codes.FailedPrecondition, "node group %s is at its minimum size %d", g.o.ID, spec.MinSize)
			}
			if !spec.RemoveNode(i) {
				return status.Errorf(codes.NotFound, "node %s is not one of the group's nodes", name)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &protos.NodeGroupDeleteNodesResponse{}, nil
}

func (s *Server) NodeGroupDecreaseTargetSize(ctx context.Context, req *protos.NodeGroupDecreaseTargetSizeRequest) (*protos.NodeGroupDecreaseTargetSizeResponse, error) {
	err := s.resize(req.GetId(), func(g group, spec *model.EKSNodegroupSpec) error {
		d := int(req.GetDelta())
		if d >= 0 {
			return status.Errorf(codes.InvalidArgument, "size decrease must be negative, got %d", d)
		}
		// Only nodes that have not registered may go this way.
		registered := 0
		for _, i := range spec.NodeIndices() {
			if g.o.Phase == store.PhaseActive && contains(g.status.Nodes, model.K3dNodeName(s.Instance, spec.Cluster, spec.Name, i)) {
				registered++
			}
		}
		n := spec.DesiredSize + d
		if n < registered || n < spec.MinSize {
			return status.Errorf(codes.FailedPrecondition, "attempt to delete existing nodes: target %d, registered %d, min %d", n, registered, spec.MinSize)
		}
		spec.Resize(n)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &protos.NodeGroupDecreaseTargetSizeResponse{}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (s *Server) NodeGroupNodes(ctx context.Context, req *protos.NodeGroupNodesRequest) (*protos.NodeGroupNodesResponse, error) {
	g, err := s.group(req.GetId())
	if err != nil {
		return nil, err
	}
	res := &protos.NodeGroupNodesResponse{}
	for _, i := range g.spec.NodeIndices() {
		name := model.K3dNodeName(s.Instance, g.spec.Cluster, g.spec.Name, i)
		state := protos.InstanceStatus_instanceCreating
		if g.o.Phase == store.PhaseActive && contains(g.status.Nodes, name) {
			state = protos.InstanceStatus_instanceRunning
		}
		res.Instances = append(res.Instances, &protos.Instance{Id: ProviderPrefix + name,
			Status: &protos.InstanceStatus{InstanceState: state}})
	}
	return res, nil
}

// NodeGroupTemplateNodeInfo describes a node the group would add, so the
// autoscaler can scale a group up from zero.
func (s *Server) NodeGroupTemplateNodeInfo(ctx context.Context, req *protos.NodeGroupTemplateNodeInfoRequest) (*protos.NodeGroupTemplateNodeInfoResponse, error) {
	g, err := s.group(req.GetId())
	if err != nil {
		return nil, err
	}
	if g.status.MemoryBytes == 0 {
		return nil, status.Errorf(codes.Unavailable, "node group %s has not been sized yet", g.o.ID)
	}
	arch, _ := model.NodeArch(g.spec.AMIType)
	name := model.K3dNodeName(s.Instance, g.spec.Cluster, g.spec.Name, 0) + "-template"
	labels := map[string]string{
		"kubernetes.io/arch": arch, "kubernetes.io/os": "linux", "kubernetes.io/hostname": name,
		"beta.kubernetes.io/arch": arch, "beta.kubernetes.io/os": "linux",
	}
	for k, v := range g.status.Labels {
		labels[k] = v
	}
	cpu := resource.NewMilliQuantity(int64(g.status.VCPUs*1000), resource.DecimalSI)
	mem := resource.NewQuantity(g.status.MemoryBytes, resource.BinarySI)
	allocMem := mem.DeepCopy()
	allocMem.Sub(resource.MustParse("256Mi"))
	pods := resource.MustParse("110")
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       corev1.NodeSpec{ProviderID: ProviderPrefix + name, Taints: g.status.Taints},
		Status: corev1.NodeStatus{
			Capacity:    corev1.ResourceList{corev1.ResourceCPU: *cpu, corev1.ResourceMemory: *mem, corev1.ResourcePods: pods},
			Allocatable: corev1.ResourceList{corev1.ResourceCPU: *cpu, corev1.ResourceMemory: allocMem, corev1.ResourcePods: pods},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	b, err := node.Marshal()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &protos.NodeGroupTemplateNodeInfoResponse{NodeInfo: b}, nil
}

func (s *Server) GPULabel(context.Context, *protos.GPULabelRequest) (*protos.GPULabelResponse, error) {
	return &protos.GPULabelResponse{Label: "k8s.amazonaws.com/accelerator"}, nil
}

func (s *Server) GetAvailableGPUTypes(context.Context, *protos.GetAvailableGPUTypesRequest) (*protos.GetAvailableGPUTypesResponse, error) {
	return &protos.GetAvailableGPUTypesResponse{}, nil
}

func (s *Server) Cleanup(context.Context, *protos.CleanupRequest) (*protos.CleanupResponse, error) {
	return &protos.CleanupResponse{}, nil
}

func (s *Server) Refresh(context.Context, *protos.RefreshRequest) (*protos.RefreshResponse, error) {
	return &protos.RefreshResponse{}, nil
}
