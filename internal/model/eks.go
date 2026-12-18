package model

import "fmt"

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
