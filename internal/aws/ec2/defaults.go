package ec2

import (
	"context"
	"encoding/xml"
	"slices"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Every VPC has a main route table, a default security group and a default
// network ACL. They are synthesized from the VPC, with ids derived from its
// own (the default security group is in sg.go). Changing them is not
// implemented, but another route table can be made the main one.

func (s *service) liveVPCs() ([]*store.Object, error) {
	objs, err := s.store.List(model.KindVPC)
	if err != nil {
		return nil, err
	}
	var live []*store.Object
	for _, o := range objs {
		if !o.Deleting {
			live = append(live, o)
		}
	}
	return live, nil
}

// --- default network ACL ---

type networkACLItem struct {
	NetworkACLID string `xml:"networkAclId"`
	VpcID        string `xml:"vpcId"`
	OwnerID      string `xml:"ownerId"`
	Default      bool   `xml:"default"`
	EntrySet     struct {
		Items []aclEntry `xml:"item"`
	} `xml:"entrySet"`
	AssociationSet struct{} `xml:"associationSet"`
	TagSet         tagSet   `xml:"tagSet"`
}

type aclEntry struct {
	RuleNumber int    `xml:"ruleNumber"`
	Protocol   string `xml:"protocol"`
	RuleAction string `xml:"ruleAction"`
	Egress     bool   `xml:"egress"`
	CidrBlock  string `xml:"cidrBlock"`
}

type describeNetworkAclsResult struct {
	XMLName xml.Name         `xml:"networkAclSet"`
	Items   []networkACLItem `xml:"item"`
}

func (s *service) describeNetworkAcls(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("NetworkAclId")
	vpcs, err := s.liveVPCs()
	if err != nil {
		return nil, err
	}
	res := &describeNetworkAclsResult{}
	for _, vpc := range vpcs {
		acl := networkACLItem{NetworkACLID: "acl-" + suffix(vpc.ID), VpcID: vpc.ID, OwnerID: s.id.AccountID, Default: true}
		for _, egress := range []bool{false, true} {
			acl.EntrySet.Items = append(acl.EntrySet.Items,
				aclEntry{RuleNumber: 100, Protocol: "-1", RuleAction: "allow", Egress: egress, CidrBlock: "0.0.0.0/0"},
				aclEntry{RuleNumber: 32767, Protocol: "-1", RuleAction: "deny", Egress: egress, CidrBlock: "0.0.0.0/0"})
		}
		if len(ids) > 0 && !slices.Contains(ids, acl.NetworkACLID) {
			continue
		}
		match, err := aws.Match(p.Filters(), map[string][]string{
			"network-acl-id": {acl.NetworkACLID},
			"vpc-id":         {vpc.ID},
			"default":        {"true"},
		}, nil)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, acl)
		}
	}
	return res, nil
}
