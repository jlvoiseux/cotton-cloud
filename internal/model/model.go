// Package model holds the kinds of objects in the store and their spec and
// status types. The facade writes specs; reconcilers read them and write
// statuses. Both sides import this package and nothing of each other.
package model

const (
	KindVPC                 = "vpc"
	KindSubnet              = "subnet"
	KindIAMRole             = "iam-role"
	KindIAMPolicyAttachment = "iam-role-policy-attachment"
	KindIAMRolePolicy       = "iam-role-policy"
)

// VPCSpec is a VPC. It is realized as a Docker network: clusters and
// databases in the same VPC reach each other; other VPCs cannot.
type VPCSpec struct {
	CIDR               string `json:"cidr"`
	EnableDNSSupport   bool   `json:"enableDnsSupport"`
	EnableDNSHostnames bool   `json:"enableDnsHostnames"`
	InstanceTenancy    string `json:"instanceTenancy"`
}

type VPCStatus struct {
	Network string `json:"network"` // Docker network name
}

// VPCNetworkName is the Docker network of a VPC.
func VPCNetworkName(instance, vpcID string) string {
	return instance + "-" + vpcID
}

// SubnetSpec is a record: subnets have no behavior, but EKS and RDS take
// them as input, and through them Cotton Cloud finds the VPC.
type SubnetSpec struct {
	VPCID               string `json:"vpcId"`
	CIDR                string `json:"cidr"`
	AvailabilityZone    string `json:"availabilityZone"`
	MapPublicIPOnLaunch bool   `json:"mapPublicIpOnLaunch"`
}

// IAMRoleSpec is a record; IAM is not enforced.
type IAMRoleSpec struct {
	Path                     string `json:"path"`
	RoleID                   string `json:"roleId"`
	AssumeRolePolicyDocument string `json:"assumeRolePolicyDocument"`
	Description              string `json:"description"`
	MaxSessionDuration       int    `json:"maxSessionDuration"`
	CreateDate               string `json:"createDate"`
}

// IAMPolicyAttachmentSpec attaches a managed policy (an ARN, never resolved)
// to a role. Its id is "<role>|<policy ARN>", its parent the role.
// IAMRolePolicySpec is an inline policy of a role, a record. Its id is
// "<role>|<policy name>", its parent the role.
type IAMRolePolicySpec struct {
	Role     string `json:"role"`
	Name     string `json:"name"`
	Document string `json:"document"`
}

type IAMPolicyAttachmentSpec struct {
	Role      string `json:"role"`
	PolicyARN string `json:"policyArn"`
}
