package ec2

import (
	"context"
	"encoding/xml"
	"net/netip"
	"slices"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type subnetItem struct {
	SubnetID                      string `xml:"subnetId"`
	SubnetArn                     string `xml:"subnetArn"`
	State                         string `xml:"state"`
	VpcID                         string `xml:"vpcId"`
	OwnerID                       string `xml:"ownerId"`
	CidrBlock                     string `xml:"cidrBlock"`
	AvailabilityZone              string `xml:"availabilityZone"`
	AvailabilityZoneID            string `xml:"availabilityZoneId"`
	AvailableIPAddressCount       int    `xml:"availableIpAddressCount"`
	MapPublicIPOnLaunch           bool   `xml:"mapPublicIpOnLaunch"`
	DefaultForAz                  bool   `xml:"defaultForAz"`
	AssignIpv6AddressOnCreation   bool   `xml:"assignIpv6AddressOnCreation"`
	MapCustomerOwnedIPOnLaunch    bool   `xml:"mapCustomerOwnedIpOnLaunch"`
	EnableDns64                   bool   `xml:"enableDns64"`
	Ipv6Native                    bool   `xml:"ipv6Native"`
	PrivateDNSNameOptionsOnLaunch struct {
		HostnameType                    string `xml:"hostnameType"`
		EnableResourceNameDNSARecord    bool   `xml:"enableResourceNameDnsARecord"`
		EnableResourceNameDNSAAAARecord bool   `xml:"enableResourceNameDnsAAAARecord"`
	} `xml:"privateDnsNameOptionsOnLaunch"`
	TagSet tagSet `xml:"tagSet"`
}

type createSubnetResult struct {
	XMLName xml.Name `xml:"subnet"`
	subnetItem
}

type describeSubnetsResult struct {
	XMLName xml.Name     `xml:"subnetSet"`
	Items   []subnetItem `xml:"item"`
}

func (s *service) subnetItem(o *store.Object) subnetItem {
	var spec model.SubnetSpec
	o.DecodeSpec(&spec)
	item := subnetItem{
		SubnetID:                o.ID,
		SubnetArn:               s.id.ARN("ec2", "subnet/"+o.ID),
		State:                   "available",
		VpcID:                   spec.VPCID,
		OwnerID:                 s.id.AccountID,
		CidrBlock:               spec.CIDR,
		AvailabilityZone:        spec.AvailabilityZone,
		AvailabilityZoneID:      s.zoneID(spec.AvailabilityZone),
		AvailableIPAddressCount: availableIPs(spec.CIDR),
		MapPublicIPOnLaunch:     spec.MapPublicIPOnLaunch,
		TagSet:                  toTagSet(o.Tags),
	}
	item.PrivateDNSNameOptionsOnLaunch.HostnameType = "ip-name"
	return item
}

// availableIPs is the size of the block minus the five addresses AWS
// reserves in every subnet.
func availableIPs(cidr string) int {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || prefix.Bits() < 16 {
		return 0
	}
	return (1 << (32 - prefix.Bits())) - 5
}

func (s *service) createSubnet(ctx context.Context, p aws.Params) (any, error) {
	vpcID, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	cidr, err := p.Required("CidrBlock")
	if err != nil {
		return nil, err
	}
	vpc, err := s.liveVPC(vpcID)
	if err != nil {
		return nil, err
	}
	var vpcSpec model.VPCSpec
	vpc.DecodeSpec(&vpcSpec)
	if !within(cidr, vpcSpec.CIDR) {
		return nil, &aws.Error{Code: "InvalidSubnet.Range", Status: 400, Message: "The CIDR '" + cidr + "' is invalid."}
	}
	siblings, err := s.store.ListChildren(model.KindSubnet, vpcID)
	if err != nil {
		return nil, err
	}
	for _, sib := range siblings {
		var other model.SubnetSpec
		sib.DecodeSpec(&other)
		if overlaps(cidr, other.CIDR) {
			return nil, &aws.Error{Code: "InvalidSubnet.Conflict", Status: 400, Message: "The CIDR '" + cidr + "' conflicts with another subnet"}
		}
	}
	az := p.String("AvailabilityZone")
	if az == "" {
		az = s.id.Region + "a"
	}
	if s.zoneID(az) == "" {
		return nil, &aws.Error{Code: "InvalidParameterValue", Status: 400, Message: "Value (" + az + ") for parameter availabilityZone is invalid."}
	}
	spec := model.SubnetSpec{VPCID: vpcID, CIDR: cidr, AvailabilityZone: az}
	o, err := s.store.Create(model.KindSubnet, aws.NewID("subnet"), vpcID, spec, p.EC2TagSpecifications("subnet"))
	if err != nil {
		return nil, err
	}
	// Records have no reconciler: they are converged as soon as recorded.
	s.store.UpdateStatus(model.KindSubnet, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
	return &createSubnetResult{subnetItem: s.subnetItem(o)}, nil
}

func within(inner, outer string) bool {
	in, err1 := netip.ParsePrefix(inner)
	out, err2 := netip.ParsePrefix(outer)
	return err1 == nil && err2 == nil && out.Bits() <= in.Bits() && out.Contains(in.Addr())
}

func overlaps(a, b string) bool {
	pa, err1 := netip.ParsePrefix(a)
	pb, err2 := netip.ParsePrefix(b)
	return err1 == nil && err2 == nil && pa.Overlaps(pb)
}

func (s *service) describeSubnets(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("SubnetId")
	objs, err := s.store.List(model.KindSubnet)
	if err != nil {
		return nil, err
	}
	res := &describeSubnetsResult{}
	found := map[string]bool{}
	for _, o := range objs {
		if len(ids) > 0 && !slices.Contains(ids, o.ID) {
			continue
		}
		item := s.subnetItem(o)
		match, err := aws.Match(p.Filters(), map[string][]string{
			"subnet-id":            {o.ID},
			"vpc-id":               {item.VpcID},
			"cidr-block":           {item.CidrBlock},
			"cidr":                 {item.CidrBlock},
			"availability-zone":    {item.AvailabilityZone},
			"availability-zone-id": {item.AvailabilityZoneID},
			"state":                {item.State},
			"default-for-az":       {"false"},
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
			return nil, notFound("InvalidSubnetID.NotFound", id)
		}
	}
	return res, nil
}

func (s *service) deleteSubnet(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("SubnetId")
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Get(model.KindSubnet, id); err != nil {
		return nil, notFound("InvalidSubnetID.NotFound", id)
	}
	nats, err := s.store.ListChildren(KindNATGateway, id)
	if err != nil {
		return nil, err
	}
	if len(nats) > 0 {
		return nil, dependency("The subnet '" + id + "' has dependencies and cannot be deleted (" + nats[0].ID + ").")
	}
	if err := s.dropSubnetAssociations(id); err != nil {
		return nil, err
	}
	return ok(), s.store.Remove(model.KindSubnet, id)
}

func (s *service) modifySubnetAttribute(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("SubnetId")
	if err != nil {
		return nil, err
	}
	o, err := s.store.Get(model.KindSubnet, id)
	if err != nil {
		return nil, notFound("InvalidSubnetID.NotFound", id)
	}
	var spec model.SubnetSpec
	o.DecodeSpec(&spec)
	switch {
	case p.Has("MapPublicIpOnLaunch"):
		spec.MapPublicIPOnLaunch = p.Map("MapPublicIpOnLaunch").Bool("Value", false)
	case p.Has("AssignIpv6AddressOnCreation"), p.Has("EnableDns64"), p.Has("EnableResourceNameDnsAAAARecordOnLaunch"):
		// IPv6 is not modelled: accept only the default (off).
		for _, k := range []string{"AssignIpv6AddressOnCreation", "EnableDns64", "EnableResourceNameDnsAAAARecordOnLaunch"} {
			if p.Map(k).Bool("Value", false) {
				return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "ModifySubnetAttribute " + k}
			}
		}
		return ok(), nil
	case p.Has("PrivateDnsHostnameTypeOnLaunch"), p.Has("EnableResourceNameDnsARecordOnLaunch"):
		if p.String("PrivateDnsHostnameTypeOnLaunch") == "resource-name" || p.Map("EnableResourceNameDnsARecordOnLaunch").Bool("Value", false) {
			return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "ModifySubnetAttribute resource-name DNS"}
		}
		return ok(), nil
	default:
		return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "ModifySubnetAttribute"}
	}
	return ok(), s.store.UpdateSpec(model.KindSubnet, id, spec)
}
