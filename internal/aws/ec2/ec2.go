// Package ec2 serves the EC2 operations behind VPCs and subnets.
//
// A VPC is realized as a Docker network (by the VPC reconciler); subnets
// are records. The main route table, default security group and default
// network ACL that every VPC has are synthesized from the VPC. Security
// groups, internet and NAT gateways, Elastic IPs and route tables are
// records too (records.go): kept and read back, not enforced.
package ec2

import (
	"context"
	"encoding/xml"
	"slices"
	"sort"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.QueryService {
	s := &service{id: id, store: st}
	q := &aws.QueryService{
		Name:     "ec2",
		EC2Style: true,
		Codes:    aws.ErrorCodes{NotFound: "InvalidParameterValue", AlreadyExists: "InvalidParameterValue", InvalidParameter: "InvalidParameterValue"},
		Actions: map[string]aws.Action{
			"CreateVpc":                 s.createVpc,
			"DescribeVpcs":              s.describeVpcs,
			"DeleteVpc":                 s.deleteVpc,
			"ModifyVpcAttribute":        s.modifyVpcAttribute,
			"DescribeVpcAttribute":      s.describeVpcAttribute,
			"CreateSubnet":              s.createSubnet,
			"DescribeSubnets":           s.describeSubnets,
			"DeleteSubnet":              s.deleteSubnet,
			"ModifySubnetAttribute":     s.modifySubnetAttribute,
			"CreateTags":                s.createTags,
			"DeleteTags":                s.deleteTags,
			"DescribeAvailabilityZones": s.describeAvailabilityZones,
			"DescribeRouteTables":       s.describeRouteTables,
			"DescribeSecurityGroups":    s.describeSecurityGroups,
			"DescribeNetworkAcls":       s.describeNetworkAcls,
			"DescribeNetworkInterfaces": s.describeNetworkInterfaces,

			"CreateSecurityGroup":                        s.createSecurityGroup,
			"DeleteSecurityGroup":                        s.deleteSecurityGroup,
			"AuthorizeSecurityGroupIngress":              s.authorizeIngress,
			"AuthorizeSecurityGroupEgress":               s.authorizeEgress,
			"RevokeSecurityGroupIngress":                 s.revokeIngress,
			"RevokeSecurityGroupEgress":                  s.revokeEgress,
			"UpdateSecurityGroupRuleDescriptionsIngress": s.updateDescriptionsIngress,
			"UpdateSecurityGroupRuleDescriptionsEgress":  s.updateDescriptionsEgress,
			"ModifySecurityGroupRules":                   s.modifySecurityGroupRules,
			"DescribeSecurityGroupRules":                 s.describeSecurityGroupRules,

			"CreateInternetGateway":    s.createInternetGateway,
			"DescribeInternetGateways": s.describeInternetGateways,
			"AttachInternetGateway":    s.attachInternetGateway,
			"DetachInternetGateway":    s.detachInternetGateway,
			"DeleteInternetGateway":    s.deleteInternetGateway,

			"AllocateAddress":            s.allocateAddress,
			"DescribeAddresses":          s.describeAddresses,
			"DescribeAddressesAttribute": s.describeAddressesAttribute,
			"ReleaseAddress":             s.releaseAddress,
			"DisassociateAddress":        s.disassociateAddress,

			"CreateNatGateway":    s.createNatGateway,
			"DescribeNatGateways": s.describeNatGateways,
			"DeleteNatGateway":    s.deleteNatGateway,

			"CreateRouteTable":             s.createRouteTable,
			"DeleteRouteTable":             s.deleteRouteTable,
			"CreateRoute":                  s.createRoute,
			"ReplaceRoute":                 s.replaceRoute,
			"DeleteRoute":                  s.deleteRoute,
			"AssociateRouteTable":          s.associateRouteTable,
			"DisassociateRouteTable":       s.disassociateRouteTable,
			"ReplaceRouteTableAssociation": s.replaceRouteTableAssociation,
		},
	}
	for name, action := range s.peeringActions() {
		q.Actions[name] = action
	}
	return q
}

// --- shared shapes ---

type tagSet struct {
	Items []tagItem `xml:"item"`
}

type tagItem struct {
	Key   string `xml:"key"`
	Value string `xml:"value"`
}

func toTagSet(tags map[string]string) tagSet {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ts tagSet
	for _, k := range keys {
		ts.Items = append(ts.Items, tagItem{Key: k, Value: tags[k]})
	}
	return ts
}

type boolValue struct {
	Value bool `xml:"value"`
}

// ok is the response of operations that only return <return>true</return>.
func ok() any { return nil }

func notFound(code, id string) error {
	return &aws.Error{Code: code, Message: "The " + strings.Split(code, ".")[0] + " '" + id + "' does not exist", Status: 400}
}

// --- tags ---

// kindOfID maps an EC2 id to the kind holding it, from its prefix.
func kindOfID(id string) string {
	switch {
	case strings.HasPrefix(id, "vpc-"):
		return model.KindVPC
	case strings.HasPrefix(id, "subnet-"):
		return model.KindSubnet
	case strings.HasPrefix(id, "sg-"):
		return KindSecurityGroup
	case strings.HasPrefix(id, "igw-"):
		return KindInternetGateway
	case strings.HasPrefix(id, "nat-"):
		return KindNATGateway
	case strings.HasPrefix(id, "eipalloc-"):
		return KindAddress
	case strings.HasPrefix(id, "rtb-"):
		return KindRouteTable
	case strings.HasPrefix(id, "sgr-"):
		return kindRule
	case strings.HasPrefix(id, "pcx-"):
		return model.KindVPCPeering
	}
	return ""
}

// kindRule marks security group rule ids: their tags live in their group.
const kindRule = "sgr"

func (s *service) createTags(ctx context.Context, p aws.Params) (any, error) {
	add := p.Tags("Tag")
	for _, id := range p.Strings("ResourceId") {
		kind := kindOfID(id)
		if kind == "" {
			return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "CreateTags on " + id}
		}
		if kind == kindRule {
			if err := s.setRuleTags(id, func(tags map[string]string) {
				for k, v := range add {
					tags[k] = v
				}
			}); err != nil {
				return nil, err
			}
			continue
		}
		o, err := s.store.Get(kind, id)
		if err != nil {
			return nil, notFound("InvalidID", id)
		}
		tags := o.Tags
		for k, v := range add {
			tags[k] = v
		}
		if err := s.store.SetTags(kind, id, tags); err != nil {
			return nil, err
		}
	}
	return ok(), nil
}

func (s *service) deleteTags(ctx context.Context, p aws.Params) (any, error) {
	var remove []tagItem
	for _, t := range p.List("Tag") {
		remove = append(remove, tagItem{Key: t.String("Key"), Value: t.String("Value")})
	}
	for _, id := range p.Strings("ResourceId") {
		kind := kindOfID(id)
		if kind == "" {
			return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "DeleteTags on " + id}
		}
		drop := func(tags map[string]string) {
			for _, t := range remove {
				// A value, when given, must match for the tag to go.
				if v, ok := tags[t.Key]; ok && (t.Value == "" || t.Value == v) {
					delete(tags, t.Key)
				}
			}
		}
		if kind == kindRule {
			if err := s.setRuleTags(id, drop); err != nil {
				return nil, err
			}
			continue
		}
		o, err := s.store.Get(kind, id)
		if err != nil {
			return nil, notFound("InvalidID", id)
		}
		tags := o.Tags
		drop(tags)
		if err := s.store.SetTags(kind, id, tags); err != nil {
			return nil, err
		}
	}
	return ok(), nil
}

// --- availability zones ---

type azSet struct {
	XMLName xml.Name `xml:"availabilityZoneInfo"`
	Items   []azItem `xml:"item"`
}

type azItem struct {
	ZoneName           string `xml:"zoneName"`
	ZoneState          string `xml:"zoneState"`
	RegionName         string `xml:"regionName"`
	ZoneID             string `xml:"zoneId"`
	ZoneType           string `xml:"zoneType"`
	OptInStatus        string `xml:"optInStatus"`
	GroupName          string `xml:"groupName"`
	NetworkBorderGroup string `xml:"networkBorderGroup"`
}

// Three zones, like most regions. They are labels: every "zone" is this Mac.
func (s *service) zones() []azItem {
	var out []azItem
	for i, suffix := range []string{"a", "b", "c"} {
		out = append(out, azItem{
			ZoneName:           s.id.Region + suffix,
			ZoneState:          "available",
			RegionName:         s.id.Region,
			ZoneID:             zoneIDPrefix(s.id.Region) + "-az" + string(rune('1'+i)),
			ZoneType:           "availability-zone",
			OptInStatus:        "opt-in-not-required",
			GroupName:          s.id.Region,
			NetworkBorderGroup: s.id.Region,
		})
	}
	return out
}

// zoneIDPrefix abbreviates a region as zone ids do: us-east-1 -> use1.
func zoneIDPrefix(region string) string {
	parts := strings.Split(region, "-")
	if len(parts) != 3 {
		return region
	}
	return parts[0] + parts[1][:1] + parts[2]
}

func (s *service) zoneID(name string) string {
	for _, z := range s.zones() {
		if z.ZoneName == name {
			return z.ZoneID
		}
	}
	return ""
}

func (s *service) describeAvailabilityZones(ctx context.Context, p aws.Params) (any, error) {
	names := p.Strings("ZoneName")
	ids := p.Strings("ZoneId")
	res := &azSet{}
	for _, z := range s.zones() {
		if len(names) > 0 && !slices.Contains(names, z.ZoneName) {
			continue
		}
		if len(ids) > 0 && !slices.Contains(ids, z.ZoneID) {
			continue
		}
		match, err := aws.Match(p.Filters(), map[string][]string{
			"zone-name":     {z.ZoneName},
			"zone-id":       {z.ZoneID},
			"state":         {z.ZoneState},
			"region-name":   {z.RegionName},
			"zone-type":     {z.ZoneType},
			"opt-in-status": {z.OptInStatus},
			"group-name":    {z.GroupName},
		}, nil)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, z)
		}
	}
	return res, nil
}

// --- network interfaces ---

type describeNetworkInterfacesResult struct {
	XMLName xml.Name `xml:"networkInterfaceSet"`
}

// Network interfaces are not modelled: pods get their addresses from the
// cluster's own network. The provider lists them before deleting a subnet.
func (s *service) describeNetworkInterfaces(ctx context.Context, p aws.Params) (any, error) {
	if ids := p.Strings("NetworkInterfaceId"); len(ids) > 0 {
		return nil, notFound("InvalidNetworkInterfaceID.NotFound", ids[0])
	}
	return &describeNetworkInterfacesResult{}, nil
}
