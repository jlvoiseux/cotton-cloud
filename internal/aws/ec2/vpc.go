package ec2

import (
	"context"
	"encoding/xml"
	"slices"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type vpcItem struct {
	VpcID                   string       `xml:"vpcId"`
	OwnerID                 string       `xml:"ownerId"`
	State                   string       `xml:"state"`
	CidrBlock               string       `xml:"cidrBlock"`
	CidrBlockAssociationSet cidrAssocSet `xml:"cidrBlockAssociationSet"`
	DhcpOptionsID           string       `xml:"dhcpOptionsId"`
	InstanceTenancy         string       `xml:"instanceTenancy"`
	IsDefault               bool         `xml:"isDefault"`
	TagSet                  tagSet       `xml:"tagSet"`
}

type cidrAssocSet struct {
	Items []cidrAssocItem `xml:"item"`
}

type cidrAssocItem struct {
	CidrBlock      string `xml:"cidrBlock"`
	AssociationID  string `xml:"associationId"`
	CidrBlockState struct {
		State string `xml:"state"`
	} `xml:"cidrBlockState"`
}

type createVpcResult struct {
	XMLName xml.Name `xml:"vpc"`
	vpcItem
}

type describeVpcsResult struct {
	XMLName xml.Name  `xml:"vpcSet"`
	Items   []vpcItem `xml:"item"`
}

// suffix is the hex part of an id, used to derive the ids of a VPC's
// synthesized defaults.
func suffix(id string) string { return id[strings.Index(id, "-")+1:] }

func (s *service) vpcItem(o *store.Object) vpcItem {
	var spec model.VPCSpec
	o.DecodeSpec(&spec)
	state := "pending"
	if o.Phase == store.PhaseActive || o.ObservedGeneration > 0 {
		state = "available"
	}
	item := vpcItem{
		VpcID:           o.ID,
		OwnerID:         s.id.AccountID,
		State:           state,
		CidrBlock:       spec.CIDR,
		DhcpOptionsID:   "dopt-" + suffix(o.ID),
		InstanceTenancy: spec.InstanceTenancy,
		TagSet:          toTagSet(o.Tags),
	}
	assoc := cidrAssocItem{CidrBlock: spec.CIDR, AssociationID: "vpc-cidr-assoc-" + suffix(o.ID)}
	assoc.CidrBlockState.State = "associated"
	item.CidrBlockAssociationSet.Items = []cidrAssocItem{assoc}
	return item
}

func (s *service) createVpc(ctx context.Context, p aws.Params) (any, error) {
	cidr, err := p.Required("CidrBlock")
	if err != nil {
		return nil, err
	}
	if p.Has("Ipv4IpamPoolId") || p.Bool("AmazonProvidedIpv6CidrBlock", false) {
		return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "CreateVpc with IPAM or IPv6"}
	}
	tenancy := p.String("InstanceTenancy")
	if tenancy == "" {
		tenancy = "default"
	}
	spec := model.VPCSpec{CIDR: cidr, EnableDNSSupport: true, InstanceTenancy: tenancy}
	o, err := s.store.Create(model.KindVPC, aws.NewID("vpc"), "", spec, p.EC2TagSpecifications("vpc"))
	if err != nil {
		return nil, err
	}
	return &createVpcResult{vpcItem: s.vpcItem(o)}, nil
}

// liveVPC returns a VPC that is not being deleted.
func (s *service) liveVPC(id string) (*store.Object, error) {
	o, err := s.store.Get(model.KindVPC, id)
	if err != nil || o.Deleting {
		return nil, notFound("InvalidVpcID.NotFound", id)
	}
	return o, nil
}

func (s *service) describeVpcs(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("VpcId")
	objs, err := s.store.List(model.KindVPC)
	if err != nil {
		return nil, err
	}
	res := &describeVpcsResult{}
	found := map[string]bool{}
	for _, o := range objs {
		if o.Deleting || (len(ids) > 0 && !slices.Contains(ids, o.ID)) {
			continue
		}
		item := s.vpcItem(o)
		match, err := aws.Match(p.Filters(), map[string][]string{
			"vpc-id":     {o.ID},
			"cidr":       {item.CidrBlock},
			"cidr-block": {item.CidrBlock},
			"state":      {item.State},
			"is-default": {"false"},
			"owner-id":   {s.id.AccountID},
		}, o.Tags)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, item)
			found[o.ID] = true
		}
	}
	for _, id := range ids {
		if !found[id] && len(p.Filters()) == 0 {
			return nil, notFound("InvalidVpcID.NotFound", id)
		}
	}
	return res, nil
}

func (s *service) deleteVpc(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	if _, err := s.liveVPC(id); err != nil {
		return nil, err
	}
	subnets, err := s.store.ListChildren(model.KindSubnet, id)
	if err != nil {
		return nil, err
	}
	if len(subnets) > 0 {
		return nil, &aws.Error{Code: "DependencyViolation", Status: 400,
			Message: "The vpc '" + id + "' has dependencies and cannot be deleted (subnet " + subnets[0].ID + ")."}
	}
	for _, kind := range []string{KindSecurityGroup, KindRouteTable} {
		deps, err := s.store.ListChildren(kind, id)
		if err != nil {
			return nil, err
		}
		if len(deps) > 0 {
			return nil, &aws.Error{Code: "DependencyViolation", Status: 400,
				Message: "The vpc '" + id + "' has dependencies and cannot be deleted (" + deps[0].ID + ")."}
		}
	}
	if igw, err := s.vpcInternetGateway(id); err != nil {
		return nil, err
	} else if igw != "" {
		return nil, &aws.Error{Code: "DependencyViolation", Status: 400,
			Message: "The vpc '" + id + "' has dependencies and cannot be deleted (" + igw + ")."}
	}
	if _, err := s.store.Get(KindMainRouteTable, id); err == nil {
		if err := s.store.Remove(KindMainRouteTable, id); err != nil {
			return nil, err
		}
	}
	if err := s.store.MarkDeleting(model.KindVPC, id); err != nil {
		return nil, err
	}
	return ok(), nil
}

func (s *service) modifyVpcAttribute(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	o, err := s.liveVPC(id)
	if err != nil {
		return nil, err
	}
	var spec model.VPCSpec
	o.DecodeSpec(&spec)
	switch {
	case p.Has("EnableDnsSupport"):
		spec.EnableDNSSupport = p.Map("EnableDnsSupport").Bool("Value", spec.EnableDNSSupport)
	case p.Has("EnableDnsHostnames"):
		spec.EnableDNSHostnames = p.Map("EnableDnsHostnames").Bool("Value", spec.EnableDNSHostnames)
	case p.Has("EnableNetworkAddressUsageMetrics"):
		if p.Map("EnableNetworkAddressUsageMetrics").Bool("Value", false) {
			return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "ModifyVpcAttribute EnableNetworkAddressUsageMetrics"}
		}
	default:
		return nil, &apierr.InvalidParameterError{Field: "Attribute", Message: "no supported attribute given"}
	}
	if err := s.store.UpdateSpec(model.KindVPC, id, spec); err != nil {
		return nil, err
	}
	return ok(), nil
}

type describeVpcAttributeResult struct {
	XMLName                          xml.Name   `xml:"DescribeVpcAttributeResponse"`
	VpcID                            string     `xml:"vpcId"`
	EnableDNSSupport                 *boolValue `xml:"enableDnsSupport,omitempty"`
	EnableDNSHostnames               *boolValue `xml:"enableDnsHostnames,omitempty"`
	EnableNetworkAddressUsageMetrics *boolValue `xml:"enableNetworkAddressUsageMetrics,omitempty"`
}

func (s *service) describeVpcAttribute(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	o, err := s.liveVPC(id)
	if err != nil {
		return nil, err
	}
	var spec model.VPCSpec
	o.DecodeSpec(&spec)
	res := &describeVpcAttributeResult{VpcID: id}
	switch attr := p.String("Attribute"); attr {
	case "enableDnsSupport":
		res.EnableDNSSupport = &boolValue{spec.EnableDNSSupport}
	case "enableDnsHostnames":
		res.EnableDNSHostnames = &boolValue{spec.EnableDNSHostnames}
	case "enableNetworkAddressUsageMetrics":
		res.EnableNetworkAddressUsageMetrics = &boolValue{false}
	default:
		return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "DescribeVpcAttribute " + attr}
	}
	return res, nil
}
