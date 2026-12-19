package model

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

const (
	KindEKSCluster   = "eks-cluster"
	KindEKSNodegroup = "eks-nodegroup"
	KindEKSAddon     = "eks-addon"
)

// EKSClusterSpec is an EKS cluster, realized as a k3s cluster (k3d) on its
// VPC's Docker network. Fields without behavior are kept so DescribeCluster
// returns what was asked for.
type EKSClusterSpec struct {
	ARN                    string   `json:"arn"`
	Version                string   `json:"version"`
	RoleARN                string   `json:"roleArn"`
	VPCID                  string   `json:"vpcId"`
	SubnetIDs              []string `json:"subnetIds"`
	SecurityGroupIDs       []string `json:"securityGroupIds"`
	ClusterSecurityGroupID string   `json:"clusterSecurityGroupId"`
	EndpointPublicAccess   bool     `json:"endpointPublicAccess"`
	EndpointPrivateAccess  bool     `json:"endpointPrivateAccess"`
	PublicAccessCIDRs      []string `json:"publicAccessCidrs"`
	ServiceIPv4CIDR        string   `json:"serviceIpv4Cidr"`
	AuthenticationMode     string   `json:"authenticationMode"`
	BootstrapAdmin         bool     `json:"bootstrapClusterCreatorAdminPermissions"`
	BootstrapAddons        bool     `json:"bootstrapSelfManagedAddons"`
	LoggingTypes           []string `json:"loggingTypes"` // enabled control plane log types
	UpgradeSupportType     string   `json:"upgradeSupportType"`
	OIDCIssuer             string   `json:"oidcIssuer"`
	CreatedAt              float64  `json:"createdAt"` // epoch seconds
	// APIPort is the Kubernetes API's port on the Mac, fixed when the
	// cluster is created (TagAPIPort, or the first free one of
	// APIPortFirst..APIPortLast) and kept when it is recreated.
	APIPort int `json:"apiPort,omitempty"`
	// Disable lists k3s components turned off besides the defaults
	// (TagDisable).
	Disable []string `json:"disable,omitempty"`
	// SingleNode lets the control plane run workloads (TagSingleNode).
	SingleNode bool `json:"singleNode,omitempty"`
}

// Cluster tags that configure Cotton Cloud, read when the cluster is
// created.
const (
	// TagAPIPort fixes the Kubernetes API's port on the Mac.
	TagAPIPort = "cotton.cloud/api-port"
	// TagDisable turns off more k3s components: a comma-separated subset
	// of DisableableComponents.
	TagDisable = "cotton.cloud/k3s-disable"
	// TagSingleNode ("true") leaves the control plane schedulable, so a
	// cluster can run without node groups.
	TagSingleNode = "cotton.cloud/single-node"
)

// API ports are allocated from this range when a cluster names none.
const (
	APIPortFirst = 6440
	APIPortLast  = 6499
)

// DefaultDisabled are the k3s components no cluster runs: EKS has no
// ingress controller, no service load balancer and no default storage
// (volumes come from the aws-ebs-csi-driver add-on).
var DefaultDisabled = []string{"traefik", "servicelb", "local-storage"}

// DisableableComponents can be turned off with TagDisable.
var DisableableComponents = map[string]bool{"metrics-server": true, "network-policy": true}

// ClusterHostname is a cluster's API server name on its VPC network (and
// on peered ones), in its certificate.
func ClusterHostname(cluster string) string {
	return strings.ToLower(cluster) + ".eks.cotton.internal"
}

// K3dServerName is the server node's container.
func K3dServerName(instance, cluster string) string {
	return "k3d-" + K3dClusterName(instance, cluster) + "-server-0"
}

type EKSClusterStatus struct {
	K3dCluster string `json:"k3dCluster"`
	Endpoint   string `json:"endpoint"` // https://127.0.0.1:<port>, from the Mac
	CAData     string `json:"caData"`   // base64 of the CA PEM, as EKS returns it
}

// K3dClusterName is the k3d cluster behind an EKS cluster.
func K3dClusterName(instance, cluster string) string {
	return instance + "-" + cluster
}

// K3sImages maps the EKS versions Cotton Cloud supports to k3s images (all
// published for arm64).
var K3sImages = map[string]string{
	"1.31": "rancher/k3s:v1.31.14-k3s1",
	"1.32": "rancher/k3s:v1.32.11-k3s1",
	"1.33": "rancher/k3s:v1.33.6-k3s1",
	"1.34": "rancher/k3s:v1.34.3-k3s1",
}

// DefaultEKSVersion is used when CreateCluster names no version.
const DefaultEKSVersion = "1.33"

func K3sImage(version string) (string, error) {
	img, ok := K3sImages[version]
	if !ok {
		return "", fmt.Errorf("unsupported Kubernetes version %q (supported: 1.31 to 1.34)", version)
	}
	return img, nil
}

// EKSNodegroupSpec is a managed node group, realized as k3d agent nodes of
// its cluster. Its id is "<cluster>/<nodegroup>", its parent the cluster.
type EKSNodegroupSpec struct {
	ARN            string            `json:"arn"`
	Cluster        string            `json:"cluster"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	NodeRole       string            `json:"nodeRole"`
	SubnetIDs      []string          `json:"subnetIds"`
	InstanceTypes  []string          `json:"instanceTypes"`
	AMIType        string            `json:"amiType"`
	CapacityType   string            `json:"capacityType"`
	DiskSize       int               `json:"diskSize"`
	MinSize        int               `json:"minSize"`
	MaxSize        int               `json:"maxSize"`
	DesiredSize    int               `json:"desiredSize"`
	MaxUnavailable int               `json:"maxUnavailable"`
	Labels         map[string]string `json:"labels"`
	Taints         []Taint           `json:"taints"`
	// UDP is the UDP port range published by every node, if any.
	UDP *NodePorts `json:"udp,omitempty"`
	// Ports are fixed ports node 0 publishes on 127.0.0.1 (TagPorts).
	Ports []FixedPort `json:"ports,omitempty"`
	// Skip are node indices left out: the cluster autoscaler removes the
	// node it drained, which is not always the last one, and a node's
	// index fixes its name and host ports. See NodeIndices.
	Skip      []int   `json:"skip,omitempty"`
	CreatedAt float64 `json:"createdAt"`
}

// NodeIndices are the group's nodes: the first DesiredSize indices not in
// Skip.
func (s EKSNodegroupSpec) NodeIndices() []int {
	skip := map[int]bool{}
	for _, i := range s.Skip {
		skip[i] = true
	}
	var out []int
	for i := 0; len(out) < s.DesiredSize; i++ {
		if !skip[i] {
			out = append(out, i)
		}
	}
	return out
}

// Resize sets the desired size, filling the lowest holes first when it
// grows, and drops holes past the last node.
func (s *EKSNodegroupSpec) Resize(desired int) {
	slices.Sort(s.Skip)
	for grow := desired - s.DesiredSize; grow > 0 && len(s.Skip) > 0; grow-- {
		s.Skip = s.Skip[1:]
	}
	s.DesiredSize = desired
	s.trimSkip()
}

// RemoveNode takes node i out of the group, one fewer desired.
func (s *EKSNodegroupSpec) RemoveNode(i int) bool {
	if !slices.Contains(s.NodeIndices(), i) {
		return false
	}
	s.Skip = append(s.Skip, i)
	slices.Sort(s.Skip)
	s.DesiredSize--
	s.trimSkip()
	return true
}

func (s *EKSNodegroupSpec) trimSkip() {
	idx := s.NodeIndices()
	last := -1
	if len(idx) > 0 {
		last = idx[len(idx)-1]
	}
	var keep []int
	for _, i := range s.Skip {
		if i < last {
			keep = append(keep, i)
		}
	}
	s.Skip = keep
}

// Taint is a node taint as the EKS API spells it (effect NO_SCHEDULE,
// NO_EXECUTE or PREFER_NO_SCHEDULE).
type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

// KubeEffects maps EKS taint effects to Kubernetes ones.
var KubeEffects = map[string]string{
	"NO_SCHEDULE":        "NoSchedule",
	"NO_EXECUTE":         "NoExecute",
	"PREFER_NO_SCHEDULE": "PreferNoSchedule",
}

// NodePorts is a container port range published on every node of a group.
// Ports are fixed when a node is created, and several nodes cannot publish
// the same host port, so node i publishes HostStart + i*Count onwards,
// mapped to Start onwards. Node 0 maps HostStart to Start.
type NodePorts struct {
	Start     int `json:"start"`
	Count     int `json:"count"`
	HostStart int `json:"hostStart"`
}

// HostRange is the host ports the group's nodes may publish, up to maxSize
// nodes: [first, last].
func (p NodePorts) HostRange(maxSize int) (int, int) {
	return p.HostStart, p.HostStart + maxSize*p.Count - 1
}

// Node group tags that configure Cotton Cloud. They are read when the node
// group is created.
const (
	// TagUDPPorts is the container port range "7000-7099" (Agones's
	// portRange) published over UDP on every node.
	TagUDPPorts = "cotton.cloud/udp-ports"
	// TagUDPHostPort is the first host port, for node 0. Default: the start
	// of the range.
	TagUDPHostPort = "cotton.cloud/udp-host-port"
	// TagPorts lists ports node 0 of the group publishes on the Mac's
	// 127.0.0.1, separated by spaces: "HOST:NODE/PROTO" or "PORT/PROTO"
	// (the same port on both sides), PROTO tcp or udp. The node port is
	// a Service's nodePort (30000-32767) or a pod's hostPort: kube-proxy
	// forwards a nodePort from node 0 to the pod wherever it runs.
	// Example: "1666:31666/tcp 80:30080/tcp 443:30443/tcp".
	TagPorts = "cotton.cloud/ports"
)

// FixedPort is one port node 0 publishes.
type FixedPort struct {
	Host     int    `json:"host"`
	Node     int    `json:"node"`
	Protocol string `json:"protocol"` // tcp or udp
}

func (p FixedPort) String() string {
	return fmt.Sprintf("%d:%d/%s", p.Host, p.Node, p.Protocol)
}

// ParsePorts reads TagPorts.
func ParsePorts(v string) ([]FixedPort, error) {
	var out []FixedPort
	seen := map[string]bool{}
	for _, f := range strings.Fields(v) {
		bad := fmt.Errorf("tag %s: want HOST:NODE/PROTO or PORT/PROTO, got %q", TagPorts, f)
		ports, proto, ok := strings.Cut(f, "/")
		if !ok || (proto != "tcp" && proto != "udp") {
			return nil, bad
		}
		host, node, hasNode := strings.Cut(ports, ":")
		if !hasNode {
			node = host
		}
		h, err1 := strconv.Atoi(host)
		n, err2 := strconv.Atoi(node)
		if err1 != nil || err2 != nil || h < 1 || h > 65535 || n < 1 || n > 65535 {
			return nil, bad
		}
		key := fmt.Sprintf("%d/%s", h, proto)
		if seen[key] {
			return nil, fmt.Errorf("tag %s: host port %s listed twice", TagPorts, key)
		}
		seen[key] = true
		out = append(out, FixedPort{Host: h, Node: n, Protocol: proto})
	}
	return out, nil
}

// MaxNodePorts bounds a node group's port range: Docker publishes each
// port separately.
const MaxNodePorts = 1000

// ParseUDPPorts reads TagUDPPorts and TagUDPHostPort: nil without them.
func ParseUDPPorts(tags map[string]string) (*NodePorts, error) {
	rng, ok := tags[TagUDPPorts]
	if !ok {
		if _, ok := tags[TagUDPHostPort]; ok {
			return nil, fmt.Errorf("tag %s needs %s", TagUDPHostPort, TagUDPPorts)
		}
		return nil, nil
	}
	bad := fmt.Errorf("tag %s: want a port range like 7000-7099, got %q", TagUDPPorts, rng)
	lo, hi, ok := strings.Cut(rng, "-")
	if !ok {
		return nil, bad
	}
	start, err1 := strconv.Atoi(lo)
	end, err2 := strconv.Atoi(hi)
	if err1 != nil || err2 != nil || start < 1 || end > 65535 || end < start {
		return nil, bad
	}
	p := &NodePorts{Start: start, Count: end - start + 1, HostStart: start}
	if p.Count > MaxNodePorts {
		return nil, fmt.Errorf("tag %s: at most %d ports", TagUDPPorts, MaxNodePorts)
	}
	if h, ok := tags[TagUDPHostPort]; ok {
		if p.HostStart, err1 = strconv.Atoi(h); err1 != nil || p.HostStart < 1 {
			return nil, fmt.Errorf("tag %s: want a port, got %q", TagUDPHostPort, h)
		}
	}
	return p, nil
}

// NodegroupTags is what a node group's tags configure, read when the group
// is created.
type NodegroupTags struct {
	UDP   *NodePorts
	Ports []FixedPort
}

// ParseNodegroupTags reads and checks a node group's Cotton Cloud tags,
// TagMemory included (the reconciler reads it through Scaled).
func ParseNodegroupTags(tags map[string]string) (NodegroupTags, error) {
	var out NodegroupTags
	var err error
	if out.UDP, err = ParseUDPPorts(tags); err != nil {
		return out, err
	}
	if out.Ports, err = ParsePorts(tags[TagPorts]); err != nil {
		return out, err
	}
	_, err = parseMemoryTag(tags)
	return out, err
}

// SystemReserved is kept from a node's memory for k3s itself: allocatable
// memory is the node's cap minus this.
const SystemReserved = "256Mi"

type EKSNodegroupStatus struct {
	Nodes []string `json:"nodes"` // Kubernetes node names
	// Labels and Taints are what the group last applied to its nodes, so
	// the ones it drops can be removed.
	Labels map[string]string `json:"labels,omitempty"`
	Taints []corev1.Taint    `json:"taints,omitempty"`
	// MemoryBytes and VCPUs are each node's caps.
	MemoryBytes int64   `json:"memoryBytes,omitempty"`
	VCPUs       float64 `json:"vcpus,omitempty"`
}

// NodegroupID is the store id of a node group.
func NodegroupID(cluster, nodegroup string) string {
	return cluster + "/" + nodegroup
}

// K3dNodeName is the k3d agent (container and Kubernetes node) of index i
// in a node group. Kubernetes node names are lowercase DNS labels.
func K3dNodeName(instance, cluster, nodegroup string, i int) string {
	return strings.ToLower(strings.ReplaceAll(fmt.Sprintf("%s-%s-%s-%d", instance, cluster, nodegroup, i), "_", "-"))
}

// NodeIndex is the index of the node group's node called name, or -1 when
// name is not one of the group's.
func NodeIndex(instance, cluster, nodegroup, name string) int {
	prefix := strings.TrimSuffix(K3dNodeName(instance, cluster, nodegroup, 0), "0")
	i, err := strconv.Atoi(strings.TrimPrefix(name, prefix))
	if err != nil || i < 0 || K3dNodeName(instance, cluster, nodegroup, i) != name {
		return -1
	}
	return i
}

// Kubernetes labels Cotton Cloud puts on every node of a group.
const (
	KubeLabelNodegroup    = "eks.amazonaws.com/nodegroup"
	KubeLabelCapacityType = "eks.amazonaws.com/capacityType"
	// KubeLabelHostPortOffset is what to add to a hostPort in the node's UDP
	// range to reach it from the Mac.
	KubeLabelHostPortOffset = "cotton.cloud/host-port-offset"
)

// EKSAddonSpec is an EKS add-on. Its id is "<cluster>/<addon>", its parent
// the cluster.
type EKSAddonSpec struct {
	ARN                   string  `json:"arn"`
	Cluster               string  `json:"cluster"`
	Name                  string  `json:"name"`
	Version               string  `json:"version"`
	ConfigurationValues   string  `json:"configurationValues,omitempty"`
	ServiceAccountRoleARN string  `json:"serviceAccountRoleArn,omitempty"`
	CreatedAt             float64 `json:"createdAt"`
}

// Add-ons Cotton Cloud serves. The observability add-on installs the
// collector shipping to the regional stack; the others name components
// k3s already runs, so they are records.
const (
	AddonObservability = "amazon-cloudwatch-observability"
	// AddonEBSCSI serves the volume classes (StorageClassGP3 and others).
	AddonEBSCSI = "aws-ebs-csi-driver"
	// AddonPodIdentity gives pods credentials of their association's role.
	AddonPodIdentity = "eks-pod-identity-agent"
)

var Addons = map[string]struct {
	Version string
	Builtin bool // provided by k3s: a record
}{
	AddonObservability: {"v4.3.0-eksbuild.1", false},
	AddonEBSCSI:        {"v1.45.0-eksbuild.2", false},
	"coredns":          {"v1.12.1-eksbuild.2", true},
	"kube-proxy":       {"v1.33.0-eksbuild.2", true},
	"vpc-cni":          {"v1.19.5-eksbuild.1", true},
	AddonPodIdentity:   {"v1.3.7-eksbuild.2", false},
	"metrics-server":   {"v0.7.2-eksbuild.3", true},
}

// EKS records of who may do what.
const (
	// KindEKSPodIdentity is a pod identity association: pods of a service
	// account get credentials of a role. Its id is "<cluster>/<association
	// id>", its parent the cluster.
	KindEKSPodIdentity = "eks-pod-identity-association"
	// KindEKSAccessEntry is an access entry, a record (every EKS token is
	// an admin on Cotton Cloud). Its id is "<cluster>|<principal ARN>".
	KindEKSAccessEntry = "eks-access-entry"
)

// EKSPodIdentitySpec is a pod identity association.
type EKSPodIdentitySpec struct {
	Cluster            string  `json:"cluster"`
	ID                 string  `json:"id"`
	ARN                string  `json:"arn"`
	Namespace          string  `json:"namespace"`
	ServiceAccount     string  `json:"serviceAccount"`
	RoleARN            string  `json:"roleArn"`
	TargetRoleARN      string  `json:"targetRoleArn,omitempty"`
	DisableSessionTags bool    `json:"disableSessionTags"`
	CreatedAt          float64 `json:"createdAt"`
}

// EKSAccessEntrySpec is an access entry with its access policies.
type EKSAccessEntrySpec struct {
	Cluster          string               `json:"cluster"`
	PrincipalARN     string               `json:"principalArn"`
	ARN              string               `json:"arn"`
	KubernetesGroups []string             `json:"kubernetesGroups"`
	Username         string               `json:"username"`
	Type             string               `json:"type"`
	Policies         []EKSAccessPolicyRef `json:"policies,omitempty"`
	CreatedAt        float64              `json:"createdAt"`
}

// EKSAccessPolicyRef is an access policy associated with an entry.
type EKSAccessPolicyRef struct {
	PolicyARN    string   `json:"policyArn"`
	ScopeType    string   `json:"scopeType"`
	Namespaces   []string `json:"namespaces,omitempty"`
	AssociatedAt float64  `json:"associatedAt"`
}

// EKSAccessPolicies are the access policies EKS offers.
var EKSAccessPolicies = []string{
	"AmazonEKSAdminPolicy", "AmazonEKSClusterAdminPolicy", "AmazonEKSEditPolicy", "AmazonEKSViewPolicy",
	"AmazonEKSAdminViewPolicy", "AmazonEKSAutoNodePolicy", "AmazonEKSBlockStoragePolicy",
	"AmazonEKSComputePolicy", "AmazonEKSLoadBalancingPolicy", "AmazonEKSNetworkingPolicy",
}
