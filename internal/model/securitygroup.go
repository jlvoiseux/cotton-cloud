package model

import "strings"

const KindSecurityGroup = "ec2-security-group"

// SecurityGroupSpec is a security group, a record: it filters nothing. It
// keeps its rules one source each, as DescribeSecurityGroupRules lists
// them; DescribeSecurityGroups folds them back into IP permissions.
type SecurityGroupSpec struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	VPCID       string              `json:"vpcId"`
	Rules       []SecurityGroupRule `json:"rules"`
}

type SecurityGroupRule struct {
	ID       string `json:"id"`
	Egress   bool   `json:"egress"`
	Protocol string `json:"protocol"`
	FromPort int    `json:"fromPort"`
	ToPort   int    `json:"toPort"`
	// One source (or destination).
	CidrIPv4     string            `json:"cidrIpv4,omitempty"`
	CidrIPv6     string            `json:"cidrIpv6,omitempty"`
	PrefixListID string            `json:"prefixListId,omitempty"`
	GroupID      string            `json:"groupId,omitempty"`
	Description  string            `json:"description,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
}

// Same reports whether two rules allow the same traffic (descriptions and
// ids aside), which AWS refuses to hold twice.
func (r SecurityGroupRule) Same(o SecurityGroupRule) bool {
	return r.Egress == o.Egress && r.Protocol == o.Protocol && r.FromPort == o.FromPort && r.ToPort == o.ToPort &&
		r.CidrIPv4 == o.CidrIPv4 && r.CidrIPv6 == o.CidrIPv6 && r.PrefixListID == o.PrefixListID && r.GroupID == o.GroupID
}

// SetPorts sets the protocol, spelled as AWS reports it, and its ports.
func (r *SecurityGroupRule) SetPorts(protocol string, from, to int) {
	r.Protocol = normalizeProtocol(protocol)
	r.FromPort, r.ToPort = from, to
	if r.Protocol == "-1" {
		r.FromPort, r.ToPort = -1, -1
	}
}

func normalizeProtocol(p string) string {
	switch strings.ToLower(p) {
	case "-1", "all":
		return "-1"
	case "6", "tcp":
		return "tcp"
	case "17", "udp":
		return "udp"
	case "1", "icmp":
		return "icmp"
	case "58", "icmpv6":
		return "icmpv6"
	}
	return strings.ToLower(p)
}

// DefaultSecurityGroupID is a VPC's default group, which has no record
// until it is changed or tagged.
func DefaultSecurityGroupID(vpcID string) string {
	return "sg-" + vpcID[strings.Index(vpcID, "-")+1:]
}
