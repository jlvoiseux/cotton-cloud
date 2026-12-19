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
// own, and only exist for the reads the AWS provider makes after CreateVpc.
// Creating or changing them is not implemented.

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

// --- main route table ---

type routeTableItem struct {
	RouteTableID string `xml:"routeTableId"`
	VpcID        string `xml:"vpcId"`
	OwnerID      string `xml:"ownerId"`
	RouteSet     struct {
		Items []routeItem `xml:"item"`
	} `xml:"routeSet"`
	AssociationSet struct {
		Items []routeTableAssociation `xml:"item"`
	} `xml:"associationSet"`
	PropagatingVgwSet struct{} `xml:"propagatingVgwSet"`
	TagSet            tagSet   `xml:"tagSet"`
}

type routeItem struct {
	DestinationCidrBlock string `xml:"destinationCidrBlock"`
	GatewayID            string `xml:"gatewayId"`
	State                string `xml:"state"`
	Origin               string `xml:"origin"`
}

type routeTableAssociation struct {
	RouteTableAssociationID string `xml:"routeTableAssociationId"`
	RouteTableID            string `xml:"routeTableId"`
	Main                    bool   `xml:"main"`
	AssociationState        struct {
		State string `xml:"state"`
	} `xml:"associationState"`
}

type describeRouteTablesResult struct {
	XMLName xml.Name         `xml:"routeTableSet"`
	Items   []routeTableItem `xml:"item"`
}

func (s *service) describeRouteTables(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("RouteTableId")
	vpcs, err := s.liveVPCs()
	if err != nil {
		return nil, err
	}
	res := &describeRouteTablesResult{}
	for _, vpc := range vpcs {
		item := s.vpcItem(vpc)
		rt := routeTableItem{RouteTableID: "rtb-" + suffix(vpc.ID), VpcID: vpc.ID, OwnerID: s.id.AccountID}
		rt.RouteSet.Items = []routeItem{{DestinationCidrBlock: item.CidrBlock, GatewayID: "local", State: "active", Origin: "CreateRouteTable"}}
		assoc := routeTableAssociation{RouteTableAssociationID: "rtbassoc-" + suffix(vpc.ID), RouteTableID: rt.RouteTableID, Main: true}
		assoc.AssociationState.State = "associated"
		rt.AssociationSet.Items = []routeTableAssociation{assoc}
		if len(ids) > 0 && !slices.Contains(ids, rt.RouteTableID) {
			continue
		}
		match, err := aws.Match(p.Filters(), map[string][]string{
			"route-table-id":   {rt.RouteTableID},
			"vpc-id":           {vpc.ID},
			"association.main": {"true"},
		}, nil)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, rt)
		}
	}
	return res, nil
}

// --- default security group ---

type securityGroupItem struct {
	OwnerID             string    `xml:"ownerId"`
	GroupID             string    `xml:"groupId"`
	GroupName           string    `xml:"groupName"`
	GroupDescription    string    `xml:"groupDescription"`
	VpcID               string    `xml:"vpcId"`
	IPPermissions       ipPermSet `xml:"ipPermissions"`
	IPPermissionsEgress ipPermSet `xml:"ipPermissionsEgress"`
	TagSet              tagSet    `xml:"tagSet"`
}

type ipPermSet struct {
	Items []ipPerm `xml:"item"`
}

type ipPerm struct {
	IPProtocol string `xml:"ipProtocol"`
	Groups     struct {
		Items []struct {
			UserID  string `xml:"userId"`
			GroupID string `xml:"groupId"`
		} `xml:"item"`
	} `xml:"groups"`
	IPRanges struct {
		Items []struct {
			CidrIP string `xml:"cidrIp"`
		} `xml:"item"`
	} `xml:"ipRanges"`
}

type describeSecurityGroupsResult struct {
	XMLName xml.Name            `xml:"securityGroupInfo"`
	Items   []securityGroupItem `xml:"item"`
}

// defaultSecurityGroup allows all traffic from itself and all egress, as
// AWS creates it.
func (s *service) defaultSecurityGroup(vpcID string) securityGroupItem {
	sg := securityGroupItem{
		OwnerID:          s.id.AccountID,
		GroupID:          "sg-" + suffix(vpcID),
		GroupName:        "default",
		GroupDescription: "default VPC security group",
		VpcID:            vpcID,
	}
	self := ipPerm{IPProtocol: "-1"}
	self.Groups.Items = append(self.Groups.Items, struct {
		UserID  string `xml:"userId"`
		GroupID string `xml:"groupId"`
	}{s.id.AccountID, sg.GroupID})
	sg.IPPermissions.Items = []ipPerm{self}
	egress := ipPerm{IPProtocol: "-1"}
	egress.IPRanges.Items = append(egress.IPRanges.Items, struct {
		CidrIP string `xml:"cidrIp"`
	}{"0.0.0.0/0"})
	sg.IPPermissionsEgress.Items = []ipPerm{egress}
	return sg
}

func (s *service) describeSecurityGroups(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("GroupId")
	names := p.Strings("GroupName")
	vpcs, err := s.liveVPCs()
	if err != nil {
		return nil, err
	}
	res := &describeSecurityGroupsResult{}
	found := map[string]bool{}
	for _, vpc := range vpcs {
		sg := s.defaultSecurityGroup(vpc.ID)
		if (len(ids) > 0 && !slices.Contains(ids, sg.GroupID)) || (len(names) > 0 && !slices.Contains(names, sg.GroupName)) {
			continue
		}
		match, err := aws.Match(p.Filters(), map[string][]string{
			"group-id":   {sg.GroupID},
			"group-name": {sg.GroupName},
			"vpc-id":     {vpc.ID},
			"owner-id":   {s.id.AccountID},
		}, nil)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, sg)
			found[sg.GroupID] = true
		}
	}
	for _, id := range ids {
		if !found[id] {
			return nil, notFound("InvalidGroup.NotFound", id)
		}
	}
	return res, nil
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
