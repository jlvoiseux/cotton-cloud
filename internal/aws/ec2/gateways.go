package ec2

import (
	"context"
	"encoding/xml"
	"net/netip"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// --- internet gateways ---

type igwSpec struct {
	VPCID string `json:"vpcId,omitempty"` // attached to, or ""
}

type igwItem struct {
	InternetGatewayID string `xml:"internetGatewayId"`
	OwnerID           string `xml:"ownerId"`
	AttachmentSet     struct {
		Items []igwAttachment `xml:"item"`
	} `xml:"attachmentSet"`
	TagSet tagSet `xml:"tagSet"`
}

type igwAttachment struct {
	VpcID string `xml:"vpcId"`
	State string `xml:"state"`
}

func (s *service) igwItem(o *store.Object) igwItem {
	var spec igwSpec
	o.DecodeSpec(&spec)
	item := igwItem{InternetGatewayID: o.ID, OwnerID: s.id.AccountID, TagSet: toTagSet(o.Tags)}
	if spec.VPCID != "" {
		item.AttachmentSet.Items = []igwAttachment{{VpcID: spec.VPCID, State: "available"}}
	}
	return item
}

type createInternetGatewayResult struct {
	XMLName xml.Name `xml:"internetGateway"`
	igwItem
}

func (s *service) createInternetGateway(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.createRecord(kindInternetGateway, aws.NewID("igw"), "", igwSpec{}, p.EC2TagSpecifications("internet-gateway"))
	if err != nil {
		return nil, err
	}
	return &createInternetGatewayResult{igwItem: s.igwItem(o)}, nil
}

func (s *service) internetGateway(id string) (*store.Object, igwSpec, error) {
	var spec igwSpec
	o, err := s.store.Get(kindInternetGateway, id)
	if err != nil {
		return nil, spec, notFound("InvalidInternetGatewayID.NotFound", id)
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

type describeInternetGatewaysResult struct {
	XMLName xml.Name  `xml:"internetGatewaySet"`
	Items   []igwItem `xml:"item"`
}

func (s *service) describeInternetGateways(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.store.List(kindInternetGateway)
	if err != nil {
		return nil, err
	}
	var all []described[igwItem]
	for _, o := range objs {
		item := s.igwItem(o)
		fields := map[string][]string{"internet-gateway-id": {o.ID}, "owner-id": {s.id.AccountID}}
		for _, a := range item.AttachmentSet.Items {
			fields["attachment.vpc-id"] = append(fields["attachment.vpc-id"], a.VpcID)
			fields["attachment.state"] = append(fields["attachment.state"], a.State)
		}
		all = append(all, described[igwItem]{item: item, fields: fields, tags: o.Tags})
	}
	items, err := describe(p, all, notFoundIDs(p.Strings("InternetGatewayId"), "internet-gateway-id", "InvalidInternetGatewayID.NotFound"))
	return &describeInternetGatewaysResult{Items: items}, err
}

func (s *service) attachInternetGateway(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("InternetGatewayId")
	if err != nil {
		return nil, err
	}
	vpcID, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	_, spec, err := s.internetGateway(id)
	if err != nil {
		return nil, err
	}
	if _, err := s.liveVPC(vpcID); err != nil {
		return nil, err
	}
	if spec.VPCID != "" {
		return nil, clientError("Resource.AlreadyAssociated", "resource "+id+" is already attached to network "+spec.VPCID)
	}
	if other, err := s.vpcInternetGateway(vpcID); err != nil {
		return nil, err
	} else if other != "" {
		return nil, clientError("InvalidParameterValue", "Network "+vpcID+" already has an internet gateway attached")
	}
	return ok(), s.updateRecord(kindInternetGateway, id, igwSpec{VPCID: vpcID})
}

// vpcInternetGateway returns the gateway attached to a VPC, or "".
func (s *service) vpcInternetGateway(vpcID string) (string, error) {
	objs, err := s.store.List(kindInternetGateway)
	if err != nil {
		return "", err
	}
	for _, o := range objs {
		var spec igwSpec
		o.DecodeSpec(&spec)
		if spec.VPCID == vpcID {
			return o.ID, nil
		}
	}
	return "", nil
}

func (s *service) detachInternetGateway(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("InternetGatewayId")
	if err != nil {
		return nil, err
	}
	vpcID := p.String("VpcId")
	_, spec, err := s.internetGateway(id)
	if err != nil {
		return nil, err
	}
	if spec.VPCID == "" || (vpcID != "" && spec.VPCID != vpcID) {
		return nil, clientError("Gateway.NotAttached", "resource "+id+" is not attached to network "+vpcID)
	}
	return ok(), s.updateRecord(kindInternetGateway, id, igwSpec{})
}

func (s *service) deleteInternetGateway(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("InternetGatewayId")
	if err != nil {
		return nil, err
	}
	_, spec, err := s.internetGateway(id)
	if err != nil {
		return nil, err
	}
	if spec.VPCID != "" {
		return nil, dependency("The internetGateway '" + id + "' has dependencies and cannot be deleted.")
	}
	return ok(), s.store.Remove(kindInternetGateway, id)
}

// --- Elastic IPs ---

type addressSpec struct {
	PublicIP string `json:"publicIp"`
	Domain   string `json:"domain"`
}

// publicPools are the documentation ranges (TEST-NET-3, then -2): Elastic
// IPs are labels, never routed.
var publicPools = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("198.51.100.0/24")}

func (s *service) newPublicIP() (string, error) {
	objs, err := s.store.List(kindAddress)
	if err != nil {
		return "", err
	}
	used := map[string]bool{}
	for _, o := range objs {
		var spec addressSpec
		o.DecodeSpec(&spec)
		used[spec.PublicIP] = true
	}
	for _, pool := range publicPools {
		for a := pool.Addr().Next(); pool.Contains(a); a = a.Next() {
			if !pool.Contains(a.Next()) {
				break // the broadcast address
			}
			if !used[a.String()] {
				return a.String(), nil
			}
		}
	}
	return "", clientError("AddressLimitExceeded", "The maximum number of addresses has been reached.")
}

type addressItem struct {
	PublicIP           string `xml:"publicIp"`
	AllocationID       string `xml:"allocationId"`
	Domain             string `xml:"domain"`
	AssociationID      string `xml:"associationId,omitempty"`
	NetworkInterfaceID string `xml:"networkInterfaceId,omitempty"`
	PrivateIPAddress   string `xml:"privateIpAddress,omitempty"`
	PublicIPv4Pool     string `xml:"publicIpv4Pool"`
	NetworkBorderGroup string `xml:"networkBorderGroup"`
	TagSet             tagSet `xml:"tagSet"`
}

func (s *service) addressItem(o *store.Object) (addressItem, error) {
	var spec addressSpec
	o.DecodeSpec(&spec)
	item := addressItem{PublicIP: spec.PublicIP, AllocationID: o.ID, Domain: spec.Domain,
		PublicIPv4Pool: "amazon", NetworkBorderGroup: s.id.Region, TagSet: toTagSet(o.Tags)}
	// A NAT gateway using the address holds it through its interface.
	nat, natSpec, err := s.natUsing(o.ID)
	if nat != "" {
		item.AssociationID, item.NetworkInterfaceID = natAssocID(nat)
		item.PrivateIPAddress = natSpec.PrivateIP
	}
	return item, err
}

type allocateAddressResult struct {
	XMLName            xml.Name `xml:"AllocateAddressResponse"`
	PublicIP           string   `xml:"publicIp"`
	AllocationID       string   `xml:"allocationId"`
	Domain             string   `xml:"domain"`
	PublicIPv4Pool     string   `xml:"publicIpv4Pool"`
	NetworkBorderGroup string   `xml:"networkBorderGroup"`
}

func (s *service) allocateAddress(ctx context.Context, p aws.Params) (any, error) {
	if d := p.String("Domain"); d != "" && d != "vpc" {
		return nil, clientError("InvalidParameterValue", "only VPC addresses exist in Cotton Cloud")
	}
	ip, err := s.newPublicIP()
	if err != nil {
		return nil, err
	}
	o, err := s.createRecord(kindAddress, aws.NewID("eipalloc"), "", addressSpec{PublicIP: ip, Domain: "vpc"}, p.EC2TagSpecifications("elastic-ip"))
	if err != nil {
		return nil, err
	}
	return &allocateAddressResult{PublicIP: ip, AllocationID: o.ID, Domain: "vpc", PublicIPv4Pool: "amazon", NetworkBorderGroup: s.id.Region}, nil
}

type describeAddressesResult struct {
	XMLName xml.Name      `xml:"addressesSet"`
	Items   []addressItem `xml:"item"`
}

func (s *service) describeAddresses(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.store.List(kindAddress)
	if err != nil {
		return nil, err
	}
	var all []described[addressItem]
	for _, o := range objs {
		item, err := s.addressItem(o)
		if err != nil {
			return nil, err
		}
		all = append(all, described[addressItem]{item: item, tags: o.Tags, fields: map[string][]string{
			"allocation-id":        {o.ID},
			"public-ip":            {item.PublicIP},
			"domain":               {item.Domain},
			"association-id":       {item.AssociationID},
			"network-interface-id": {item.NetworkInterfaceID},
			"network-border-group": {item.NetworkBorderGroup},
		}})
	}
	items, err := describe(p, all, notFoundIDs(p.Strings("AllocationId"), "allocation-id", "InvalidAllocationID.NotFound"),
		byID{p.Strings("PublicIp"), "public-ip", func(ip string) error {
			return clientError("InvalidAddress.NotFound", "Address '"+ip+"' not found.")
		}})
	return &describeAddressesResult{Items: items}, err
}

type describeAddressesAttributeResult struct {
	XMLName xml.Name `xml:"addressSet"`
	Items   []struct {
		PublicIP     string `xml:"publicIp"`
		AllocationID string `xml:"allocationId"`
	} `xml:"item"`
}

// describeAddressesAttribute reports the addresses without reverse DNS
// records (the only attribute, domain-name, is never set).
func (s *service) describeAddressesAttribute(ctx context.Context, p aws.Params) (any, error) {
	res := &describeAddressesAttributeResult{}
	for _, id := range p.Strings("AllocationId") {
		o, err := s.store.Get(kindAddress, id)
		if err != nil {
			return nil, notFound("InvalidAllocationID.NotFound", id)
		}
		var spec addressSpec
		o.DecodeSpec(&spec)
		res.Items = append(res.Items, struct {
			PublicIP     string `xml:"publicIp"`
			AllocationID string `xml:"allocationId"`
		}{spec.PublicIP, id})
	}
	return res, nil
}

func (s *service) releaseAddress(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("AllocationId")
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Get(kindAddress, id); err != nil {
		return nil, notFound("InvalidAllocationID.NotFound", id)
	}
	if nat, _, err := s.natUsing(id); err != nil {
		return nil, err
	} else if nat != "" {
		return nil, clientError("InvalidIPAddress.InUse", "Address "+id+" is in use by "+nat)
	}
	return ok(), s.store.Remove(kindAddress, id)
}

// disassociateAddress: the only associations are NAT gateways' primary
// addresses, which AWS lets go only with the gateway. Once the gateway is
// gone the association is too, which the AWS provider expects to be told
// (it disassociates an address it last saw associated before releasing it).
func (s *service) disassociateAddress(ctx context.Context, p aws.Params) (any, error) {
	assoc, err := p.Required("AssociationId")
	if err != nil {
		return nil, err
	}
	objs, err := s.store.List(kindNATGateway)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		if id, _ := natAssocID(o.ID); id == assoc {
			return nil, clientError("OperationNotPermitted", "The address of NAT gateway "+o.ID+" is released with the gateway")
		}
	}
	return nil, notFound("InvalidAssociationID.NotFound", assoc)
}

// --- NAT gateways ---

// natSpec is a public NAT gateway; private ones are not modelled.
type natSpec struct {
	SubnetID     string    `json:"subnetId"`
	VPCID        string    `json:"vpcId"`
	AllocationID string    `json:"allocationId"`
	PrivateIP    string    `json:"privateIp"`
	CreateTime   time.Time `json:"createTime"`
}

// natAssocID derives the association and network interface ids through
// which a NAT gateway holds its Elastic IP.
func natAssocID(natID string) (assoc, eni string) {
	return "eipassoc-" + suffix(natID), "eni-" + suffix(natID)
}

type natItem struct {
	NatGatewayID         string `xml:"natGatewayId"`
	SubnetID             string `xml:"subnetId"`
	VpcID                string `xml:"vpcId"`
	State                string `xml:"state"`
	ConnectivityType     string `xml:"connectivityType"`
	CreateTime           string `xml:"createTime"`
	NatGatewayAddressSet struct {
		Items []natAddress `xml:"item"`
	} `xml:"natGatewayAddressSet"`
	TagSet tagSet `xml:"tagSet"`
}

type natAddress struct {
	AllocationID       string `xml:"allocationId,omitempty"`
	AssociationID      string `xml:"associationId,omitempty"`
	NetworkInterfaceID string `xml:"networkInterfaceId"`
	PrivateIP          string `xml:"privateIp"`
	PublicIP           string `xml:"publicIp,omitempty"`
	IsPrimary          bool   `xml:"isPrimary"`
	Status             string `xml:"status"`
}

func (s *service) natItem(o *store.Object) natItem {
	var spec natSpec
	o.DecodeSpec(&spec)
	item := natItem{NatGatewayID: o.ID, SubnetID: spec.SubnetID, VpcID: spec.VPCID, State: "available",
		ConnectivityType: "public", CreateTime: spec.CreateTime.UTC().Format(time.RFC3339), TagSet: toTagSet(o.Tags)}
	addr := natAddress{AllocationID: spec.AllocationID, PrivateIP: spec.PrivateIP, IsPrimary: true, Status: "succeeded"}
	addr.AssociationID, addr.NetworkInterfaceID = natAssocID(o.ID)
	if a, err := s.store.Get(kindAddress, spec.AllocationID); err == nil {
		var as addressSpec
		a.DecodeSpec(&as)
		addr.PublicIP = as.PublicIP
	}
	item.NatGatewayAddressSet.Items = []natAddress{addr}
	return item
}

// natUsing returns the NAT gateway holding an Elastic IP, or "".
func (s *service) natUsing(allocationID string) (string, natSpec, error) {
	objs, err := s.store.List(kindNATGateway)
	if err != nil {
		return "", natSpec{}, err
	}
	for _, o := range objs {
		var spec natSpec
		o.DecodeSpec(&spec)
		if spec.AllocationID == allocationID {
			return o.ID, spec, nil
		}
	}
	return "", natSpec{}, nil
}

// privateIP picks the subnet's lowest free address after the four AWS
// reserves at its start.
func (s *service) privateIP(subnetID, cidr string) (string, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return "", err
	}
	used := map[string]bool{}
	siblings, err := s.store.ListChildren(kindNATGateway, subnetID)
	if err != nil {
		return "", err
	}
	for _, o := range siblings {
		var spec natSpec
		o.DecodeSpec(&spec)
		used[spec.PrivateIP] = true
	}
	a := prefix.Masked().Addr()
	for range 4 {
		a = a.Next()
	}
	for ; prefix.Contains(a); a = a.Next() {
		if !used[a.String()] {
			return a.String(), nil
		}
	}
	return "", clientError("InsufficientFreeAddressesInSubnet", "subnet "+subnetID+" is full")
}

type createNatGatewayResult struct {
	XMLName     xml.Name `xml:"CreateNatGatewayResponse"`
	ClientToken string   `xml:"clientToken,omitempty"`
	NatGateway  natItem  `xml:"natGateway"`
}

func (s *service) createNatGateway(ctx context.Context, p aws.Params) (any, error) {
	subnetID, err := p.Required("SubnetId")
	if err != nil {
		return nil, err
	}
	sub, err := s.store.Get(model.KindSubnet, subnetID)
	if err != nil {
		return nil, notFound("InvalidSubnetID.NotFound", subnetID)
	}
	var subSpec model.SubnetSpec
	sub.DecodeSpec(&subSpec)
	if c := p.String("ConnectivityType"); c != "" && c != "public" {
		return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "CreateNatGateway with ConnectivityType " + c}
	}
	allocation, err := p.Required("AllocationId")
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Get(kindAddress, allocation); err != nil {
		return nil, notFound("InvalidAllocationID.NotFound", allocation)
	}
	if nat, _, err := s.natUsing(allocation); err != nil {
		return nil, err
	} else if nat != "" {
		return nil, clientError("Resource.AlreadyAssociated", "Elastic IP address ["+allocation+"] is already associated")
	}
	ip, err := s.privateIP(subnetID, subSpec.CIDR)
	if err != nil {
		return nil, err
	}
	spec := natSpec{SubnetID: subnetID, VPCID: subSpec.VPCID, AllocationID: allocation, PrivateIP: ip, CreateTime: time.Now()}
	o, err := s.createRecord(kindNATGateway, aws.NewID("nat"), subnetID, spec, p.EC2TagSpecifications("natgateway"))
	if err != nil {
		return nil, err
	}
	return &createNatGatewayResult{ClientToken: p.String("ClientToken"), NatGateway: s.natItem(o)}, nil
}

type describeNatGatewaysResult struct {
	XMLName xml.Name  `xml:"natGatewaySet"`
	Items   []natItem `xml:"item"`
}

func (s *service) describeNatGateways(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.store.List(kindNATGateway)
	if err != nil {
		return nil, err
	}
	var all []described[natItem]
	for _, o := range objs {
		item := s.natItem(o)
		all = append(all, described[natItem]{item: item, tags: o.Tags, fields: map[string][]string{
			"nat-gateway-id": {o.ID},
			"state":          {item.State},
			"subnet-id":      {item.SubnetID},
			"vpc-id":         {item.VpcID},
		}})
	}
	items, err := describe(p, all, byID{p.Strings("NatGatewayId"), "nat-gateway-id", natNotFound})
	return &describeNatGatewaysResult{Items: items}, err
}

func natNotFound(id string) error {
	return clientError("NatGatewayNotFound", "NAT gateway "+id+" was not found")
}

type deleteNatGatewayResult struct {
	XMLName      xml.Name `xml:"DeleteNatGatewayResponse"`
	NatGatewayID string   `xml:"natGatewayId"`
}

// deleteNatGateway removes the record at once: the gateway reads as gone
// rather than "deleted", which the provider's waiter accepts as well.
func (s *service) deleteNatGateway(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("NatGatewayId")
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Get(kindNATGateway, id); err != nil {
		return nil, natNotFound(id)
	}
	if err := s.store.Remove(kindNATGateway, id); err != nil {
		return nil, err
	}
	return &deleteNatGatewayResult{NatGatewayID: id}, nil
}
