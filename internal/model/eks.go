package model

import (
	"fmt"
	"strings"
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
	UDP       *NodePorts `json:"udp,omitempty"`
	CreatedAt float64    `json:"createdAt"`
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
)

// MaxNodePorts bounds a node group's port range: Docker publishes each
// port separately.
const MaxNodePorts = 1000

type EKSNodegroupStatus struct {
	Nodes []string `json:"nodes"` // Kubernetes node names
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
const AddonObservability = "amazon-cloudwatch-observability"

var Addons = map[string]struct {
	Version string
	Builtin bool // provided by k3s: a record
}{
	AddonObservability:       {"v4.3.0-eksbuild.1", false},
	"coredns":                {"v1.12.1-eksbuild.2", true},
	"kube-proxy":             {"v1.33.0-eksbuild.2", true},
	"vpc-cni":                {"v1.19.5-eksbuild.1", true},
	"eks-pod-identity-agent": {"v1.3.7-eksbuild.2", true},
	"metrics-server":         {"v0.7.2-eksbuild.3", true},
}
