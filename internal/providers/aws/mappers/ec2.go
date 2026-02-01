package mappers

import (
	"encoding/xml"
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type EC2Mapper struct{}

func NewEC2Mapper() *EC2Mapper {
	return &EC2Mapper{}
}

func (m *EC2Mapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	switch action {
	case "CreateVpc":
		return m.createVpc(params, store, identity)
	case "DescribeVpcs":
		return m.describeVpcs(params, store, identity)
	case "DeleteVpc":
		return m.deleteVpc(params, store, identity)
	case "ModifyVpcAttribute":
		return m.modifyVpcAttribute(params, store, identity)
	case "DescribeVpcAttribute":
		return m.describeVpcAttribute(params, store, identity)
	case "DescribeAvailabilityZones":
		return m.describeAvailabilityZones(identity)
	case "DescribeAccountAttributes":
		return m.describeAccountAttributes(identity)
	case "DescribeNetworkInterfaces":
		return m.describeNetworkInterfaces()
	case "CreateSubnet":
		return m.createSubnet(params, store, identity)
	case "DescribeSubnets":
		return m.describeSubnets(params, store, identity)
	case "DeleteSubnet":
		return m.deleteSubnet(params, store, identity)
	case "ModifySubnetAttribute":
		return m.modifySubnetAttribute(params, store, identity)
	case "CreateInternetGateway":
		return m.createInternetGateway(params, store, identity)
	case "DescribeInternetGateways":
		return m.describeInternetGateways(params, store, identity)
	case "DeleteInternetGateway":
		return m.deleteInternetGateway(params, store, identity)
	case "AttachInternetGateway":
		return m.attachInternetGateway(params, store, identity)
	case "DetachInternetGateway":
		return m.detachInternetGateway(params, store, identity)
	case "AllocateAddress":
		return m.allocateAddress(params, store, identity)
	case "DescribeAddresses":
		return m.describeAddresses(params, store, identity)
	case "ReleaseAddress":
		return m.releaseAddress(params, store, identity)
	case "CreateNatGateway":
		return m.createNatGateway(params, store, identity)
	case "DescribeNatGateways":
		return m.describeNatGateways(params, store, identity)
	case "DeleteNatGateway":
		return m.deleteNatGateway(params, store, identity)
	default:
		return nil, fmt.Errorf("EC2 action not implemented: %s", action)
	}
}

// --- CreateVpc ---

type CreateVpcResult struct {
	XMLName xml.Name `xml:"vpc"`
	VpcItem
}

type VpcItem struct {
	VpcId                   string            `xml:"vpcId"`
	State                   string            `xml:"state"`
	CidrBlock               string            `xml:"cidrBlock"`
	CidrBlockAssociationSet CidrBlockAssocSet `xml:"cidrBlockAssociationSet"`
	DhcpOptionsId           string            `xml:"dhcpOptionsId"`
	InstanceTenancy         string            `xml:"instanceTenancy"`
	IsDefault               bool              `xml:"isDefault"`
	OwnerId                 string            `xml:"ownerId"`
	TagSet                  EC2TagSet         `xml:"tagSet"`
}

type CidrBlockAssocSet struct {
	Items []CidrBlockAssocItem `xml:"item"`
}

type CidrBlockAssocItem struct {
	CidrBlock      string         `xml:"cidrBlock"`
	AssociationId  string         `xml:"associationId"`
	CidrBlockState CidrBlockState `xml:"cidrBlockState"`
}

type CidrBlockState struct {
	State string `xml:"state"`
}

type EC2TagSet struct {
	Items []EC2TagItem `xml:"item"`
}

type EC2TagItem struct {
	Key   string `xml:"key"`
	Value string `xml:"value"`
}

func (m *EC2Mapper) createVpc(params map[string]any, store *core.Store, identity *Identity) (*CreateVpcResult, error) {
	cidrBlock, _ := params["CidrBlock"].(string)
	if cidrBlock == "" {
		return nil, &core.InvalidParameterError{Field: "CidrBlock", Message: "CidrBlock is required"}
	}

	spec := map[string]any{
		"CIDRBlock": cidrBlock,
	}

	// Parse tags from TagSpecification
	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("network", "", spec)
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	// Generate and store AWS IDs
	vpcID := awsutil.GenerateVpcID()
	awsIdentity := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	vpcARN := awsIdentity.EC2ARN("vpc", vpcID)
	store.SetProviderID(r.URN, "aws", vpcID)
	store.SetProviderARN(r.URN, "aws", vpcARN)

	// Also assign AWS IDs to the default RT and SG
	if rtID, ok := r.Outputs["DefaultRouteTableID"].(string); ok {
		rtURN := core.FormatURN("route-table", rtID)
		awsRtbID := awsutil.GenerateRTBID()
		store.SetProviderID(rtURN, "aws", awsRtbID)
		store.SetProviderARN(rtURN, "aws", awsIdentity.EC2ARN("route-table", awsRtbID))
	}
	if sgID, ok := r.Outputs["DefaultSecurityGroupID"].(string); ok {
		sgURN := core.FormatURN("security-group", sgID)
		awsSgID := awsutil.GenerateSGID()
		store.SetProviderID(sgURN, "aws", awsSgID)
		store.SetProviderARN(sgURN, "aws", awsIdentity.EC2ARN("security-group", awsSgID))
	}

	return &CreateVpcResult{VpcItem: buildVpcItem(r, identity)}, nil
}

func buildVpcItem(r *core.Resource, identity *Identity) VpcItem {
	cidr, _ := r.Spec["CIDRBlock"].(string)
	tenancy, _ := r.Spec["Tenancy"].(string)
	if tenancy == "" {
		tenancy = "default"
	}
	state, _ := r.Status["State"].(string)
	dhcpOptionsID, _ := r.Outputs["DHCPOptionsID"].(string)
	cidrAssocID, _ := r.Outputs["CIDRAssociationID"].(string)

	item := VpcItem{
		VpcId:           r.ProviderID["aws"],
		State:           state,
		CidrBlock:       cidr,
		DhcpOptionsId:   dhcpOptionsID,
		InstanceTenancy: tenancy,
		IsDefault:       false,
		OwnerId:         identity.AccountID,
		CidrBlockAssociationSet: CidrBlockAssocSet{
			Items: []CidrBlockAssocItem{
				{
					CidrBlock:     cidr,
					AssociationId: cidrAssocID,
					CidrBlockState: CidrBlockState{
						State: "associated",
					},
				},
			},
		},
	}

	if len(r.Tags) > 0 {
		for k, v := range r.Tags {
			item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
		}
	}

	return item
}

// --- DescribeVpcs ---

type DescribeVpcsResult struct {
	XMLName xml.Name  `xml:"vpcSet"`
	Items   []VpcItem `xml:"item"`
}

func (m *EC2Mapper) describeVpcs(params map[string]any, store *core.Store, identity *Identity) (*DescribeVpcsResult, error) {
	var filters []core.Filter

	if vpcIDs, ok := params["VpcId"].([]any); ok {
		var values []string
		for _, v := range vpcIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if vpcID, ok := params["VpcId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{vpcID}})
	}

	ec2Filters := mapEC2Filters("network", params)
	filters = append(filters, ec2Filters...)

	resources := store.FilterResources("network", filters)

	result := &DescribeVpcsResult{}
	for _, r := range resources {
		result.Items = append(result.Items, buildVpcItem(r, identity))
	}
	return result, nil
}

// --- DeleteVpc ---

func (m *EC2Mapper) deleteVpc(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	vpcID, _ := params["VpcId"].(string)
	if vpcID == "" {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VpcId is required"}
	}

	r, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- ModifyVpcAttribute ---

func (m *EC2Mapper) modifyVpcAttribute(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	vpcID, _ := params["VpcId"].(string)
	if vpcID == "" {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VpcId is required"}
	}

	r, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{}

	if val, ok := params["EnableDnsHostnames"].(map[string]any); ok {
		if v, ok := val["Value"].(string); ok {
			updates["EnableDNSHostnames"] = v == "true"
		}
	}
	if val, ok := params["EnableDnsSupport"].(map[string]any); ok {
		if v, ok := val["Value"].(string); ok {
			updates["EnableDNSSupport"] = v == "true"
		}
	}

	if len(updates) > 0 {
		if _, err := store.Update(r.URN, updates); err != nil {
			return nil, err
		}
	}

	return nil, nil
}

// --- DescribeVpcAttribute ---

type DescribeVpcAttributeResult struct {
	XMLName            xml.Name          `xml:"DescribeVpcAttributeResponse"`
	VpcId              string            `xml:"vpcId"`
	EnableDnsHostnames *AttributeBoolVal `xml:"enableDnsHostnames,omitempty"`
	EnableDnsSupport   *AttributeBoolVal `xml:"enableDnsSupport,omitempty"`
}

type AttributeBoolVal struct {
	Value bool `xml:"value"`
}

func (m *EC2Mapper) describeVpcAttribute(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	vpcID, _ := params["VpcId"].(string)
	if vpcID == "" {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VpcId is required"}
	}
	attribute, _ := params["Attribute"].(string)

	r, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, err
	}

	result := &DescribeVpcAttributeResult{
		VpcId: vpcID,
	}

	switch attribute {
	case "enableDnsHostnames":
		val, _ := r.Spec["EnableDNSHostnames"].(bool)
		result.EnableDnsHostnames = &AttributeBoolVal{Value: val}
	case "enableDnsSupport":
		val, _ := r.Spec["EnableDNSSupport"].(bool)
		result.EnableDnsSupport = &AttributeBoolVal{Value: val}
	}

	return result, nil
}

// --- DescribeAvailabilityZones ---

type DescribeAZsResult struct {
	XMLName xml.Name `xml:"availabilityZoneInfo"`
	Items   []AZItem `xml:"item"`
}

type AZItem struct {
	ZoneName   string `xml:"zoneName"`
	ZoneState  string `xml:"zoneState"`
	RegionName string `xml:"regionName"`
	ZoneId     string `xml:"zoneId"`
	ZoneType   string `xml:"zoneType"`
}

func (m *EC2Mapper) describeAvailabilityZones(identity *Identity) (*DescribeAZsResult, error) {
	region := identity.Region
	azs := []struct {
		suffix string
		zoneID string
	}{
		{"a", "use1-az1"},
		{"b", "use1-az2"},
		{"c", "use1-az3"},
	}

	result := &DescribeAZsResult{}
	for _, az := range azs {
		result.Items = append(result.Items, AZItem{
			ZoneName:   region + az.suffix,
			ZoneState:  "available",
			RegionName: region,
			ZoneId:     az.zoneID,
			ZoneType:   "availability-zone",
		})
	}
	return result, nil
}

// --- DescribeAccountAttributes ---

type DescribeAccountAttributesResult struct {
	XMLName xml.Name               `xml:"accountAttributeSet"`
	Items   []AccountAttributeItem `xml:"item"`
}

type AccountAttributeItem struct {
	AttributeName     string                   `xml:"attributeName"`
	AttributeValueSet AccountAttributeValueSet `xml:"attributeValueSet"`
}

type AccountAttributeValueSet struct {
	Items []AccountAttributeValue `xml:"item"`
}

type AccountAttributeValue struct {
	AttributeValue string `xml:"attributeValue"`
}

func (m *EC2Mapper) describeAccountAttributes(identity *Identity) (*DescribeAccountAttributesResult, error) {
	return &DescribeAccountAttributesResult{
		Items: []AccountAttributeItem{
			{AttributeName: "supported-platforms", AttributeValueSet: AccountAttributeValueSet{Items: []AccountAttributeValue{{AttributeValue: "VPC"}}}},
			{AttributeName: "default-vpc", AttributeValueSet: AccountAttributeValueSet{Items: []AccountAttributeValue{{AttributeValue: "none"}}}},
			{AttributeName: "max-instances", AttributeValueSet: AccountAttributeValueSet{Items: []AccountAttributeValue{{AttributeValue: "20"}}}},
			{AttributeName: "vpc-max-security-groups-per-interface", AttributeValueSet: AccountAttributeValueSet{Items: []AccountAttributeValue{{AttributeValue: "5"}}}},
			{AttributeName: "max-elastic-ips", AttributeValueSet: AccountAttributeValueSet{Items: []AccountAttributeValue{{AttributeValue: "5"}}}},
			{AttributeName: "vpc-max-elastic-ips", AttributeValueSet: AccountAttributeValueSet{Items: []AccountAttributeValue{{AttributeValue: "5"}}}},
		},
	}, nil
}

// --- DescribeNetworkInterfaces ---

type DescribeNetworkInterfacesResult struct {
	XMLName xml.Name `xml:"networkInterfaceSet"`
}

func (m *EC2Mapper) describeNetworkInterfaces() (*DescribeNetworkInterfacesResult, error) {
	return &DescribeNetworkInterfacesResult{}, nil
}

// --- CreateSubnet ---

type CreateSubnetResult struct {
	XMLName xml.Name `xml:"subnet"`
	SubnetItem
}

type SubnetItem struct {
	SubnetId                string    `xml:"subnetId"`
	SubnetArn               string    `xml:"subnetArn"`
	State                   string    `xml:"state"`
	VpcId                   string    `xml:"vpcId"`
	CidrBlock               string    `xml:"cidrBlock"`
	AvailabilityZone        string    `xml:"availabilityZone"`
	AvailabilityZoneId      string    `xml:"availabilityZoneId"`
	AvailableIpAddressCount int       `xml:"availableIpAddressCount"`
	MapPublicIpOnLaunch     bool      `xml:"mapPublicIpOnLaunch"`
	DefaultForAz            bool      `xml:"defaultForAz"`
	OwnerId                 string    `xml:"ownerId"`
	TagSet                  EC2TagSet `xml:"tagSet"`
}

func (m *EC2Mapper) createSubnet(params map[string]any, store *core.Store, identity *Identity) (*CreateSubnetResult, error) {
	vpcID, _ := params["VpcId"].(string)
	if vpcID == "" {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VpcId is required"}
	}
	cidrBlock, _ := params["CidrBlock"].(string)
	if cidrBlock == "" {
		return nil, &core.InvalidParameterError{Field: "CidrBlock", Message: "CidrBlock is required"}
	}
	az, _ := params["AvailabilityZone"].(string)
	if az == "" {
		az = identity.Region + "a"
	}

	// Resolve VPC ID to network URN
	network, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VPC not found: " + vpcID}
	}

	spec := map[string]any{
		"NetworkRef":       network.URN,
		"CIDRBlock":        cidrBlock,
		"AvailabilityZone": az,
	}

	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("subnet", "", spec)
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	subnetID := awsutil.GenerateSubnetID()
	awsIdentity := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	subnetARN := awsIdentity.EC2ARN("subnet", subnetID)
	store.SetProviderID(r.URN, "aws", subnetID)
	store.SetProviderARN(r.URN, "aws", subnetARN)

	return &CreateSubnetResult{SubnetItem: buildSubnetItem(r, vpcID, identity)}, nil
}

func buildSubnetItem(r *core.Resource, vpcID string, identity *Identity) SubnetItem {
	cidr, _ := r.Spec["CIDRBlock"].(string)
	az, _ := r.Spec["AvailabilityZone"].(string)
	mapPublic, _ := r.Spec["MapPublicIPOnLaunch"].(bool)
	state, _ := r.Status["State"].(string)
	azID, _ := r.Outputs["AvailabilityZoneID"].(string)
	availableIPs, _ := r.Status["AvailableIPCount"].(int)

	item := SubnetItem{
		SubnetId:                r.ProviderID["aws"],
		SubnetArn:               r.ProviderARN["aws"],
		State:                   state,
		VpcId:                   vpcID,
		CidrBlock:               cidr,
		AvailabilityZone:        az,
		AvailabilityZoneId:      azID,
		AvailableIpAddressCount: availableIPs,
		MapPublicIpOnLaunch:     mapPublic,
		DefaultForAz:            false,
		OwnerId:                 identity.AccountID,
	}

	if len(r.Tags) > 0 {
		for k, v := range r.Tags {
			item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
		}
	}

	return item
}

// resolveVpcID finds the AWS VPC ID for a subnet's network ref
func resolveVpcID(r *core.Resource, store *core.Store) string {
	networkRef, _ := r.Spec["NetworkRef"].(string)
	if networkRef == "" {
		return ""
	}
	network, err := store.Get(networkRef)
	if err != nil {
		return ""
	}
	return network.ProviderID["aws"]
}

// --- DescribeSubnets ---

type DescribeSubnetsResult struct {
	XMLName xml.Name     `xml:"subnetSet"`
	Items   []SubnetItem `xml:"item"`
}

func (m *EC2Mapper) describeSubnets(params map[string]any, store *core.Store, identity *Identity) (*DescribeSubnetsResult, error) {
	var filters []core.Filter

	if subnetIDs, ok := params["SubnetId"].([]any); ok {
		var values []string
		for _, v := range subnetIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if subnetID, ok := params["SubnetId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{subnetID}})
	}

	ec2Filters := mapEC2Filters("subnet", params)
	filters = append(filters, ec2Filters...)

	resources := store.FilterResources("subnet", filters)

	result := &DescribeSubnetsResult{}
	for _, r := range resources {
		vpcID := resolveVpcID(r, store)
		result.Items = append(result.Items, buildSubnetItem(r, vpcID, identity))
	}
	return result, nil
}

// --- DeleteSubnet ---

func (m *EC2Mapper) deleteSubnet(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	subnetID, _ := params["SubnetId"].(string)
	if subnetID == "" {
		return nil, &core.InvalidParameterError{Field: "SubnetId", Message: "SubnetId is required"}
	}

	r, err := store.GetByProviderID("aws", subnetID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- ModifySubnetAttribute ---

func (m *EC2Mapper) modifySubnetAttribute(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	subnetID, _ := params["SubnetId"].(string)
	if subnetID == "" {
		return nil, &core.InvalidParameterError{Field: "SubnetId", Message: "SubnetId is required"}
	}

	r, err := store.GetByProviderID("aws", subnetID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{}

	if val, ok := params["MapPublicIpOnLaunch"].(map[string]any); ok {
		if v, ok := val["Value"].(string); ok {
			updates["MapPublicIPOnLaunch"] = v == "true"
		}
	}

	if len(updates) > 0 {
		if _, err := store.Update(r.URN, updates); err != nil {
			return nil, err
		}
	}

	return nil, nil
}

// --- CreateInternetGateway ---

type CreateIGWResult struct {
	XMLName xml.Name `xml:"internetGateway"`
	IGWItem
}

type IGWItem struct {
	InternetGatewayId string       `xml:"internetGatewayId"`
	AttachmentSet     IGWAttachSet `xml:"attachmentSet"`
	TagSet            EC2TagSet    `xml:"tagSet"`
}

type IGWAttachSet struct {
	Items []IGWAttachment `xml:"item"`
}

type IGWAttachment struct {
	VpcId string `xml:"vpcId"`
	State string `xml:"state"`
}

func (m *EC2Mapper) createInternetGateway(params map[string]any, store *core.Store, identity *Identity) (*CreateIGWResult, error) {
	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("internet-gateway", "", map[string]any{})
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	igwID := awsutil.GenerateIGWID()
	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	store.SetProviderID(r.URN, "aws", igwID)
	store.SetProviderARN(r.URN, "aws", awsID.EC2ARN("internet-gateway", igwID))

	return &CreateIGWResult{IGWItem: buildIGWItem(r, store)}, nil
}

func buildIGWItem(r *core.Resource, store *core.Store) IGWItem {
	item := IGWItem{
		InternetGatewayId: r.ProviderID["aws"],
	}

	if networkRef, ok := r.Spec["NetworkRef"].(string); ok && networkRef != "" {
		network, err := store.Get(networkRef)
		if err == nil {
			item.AttachmentSet.Items = append(item.AttachmentSet.Items, IGWAttachment{
				VpcId: network.ProviderID["aws"],
				State: "available",
			})
		}
	}

	if len(r.Tags) > 0 {
		for k, v := range r.Tags {
			item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
		}
	}

	return item
}

// --- DescribeInternetGateways ---

type DescribeIGWsResult struct {
	XMLName xml.Name  `xml:"internetGatewaySet"`
	Items   []IGWItem `xml:"item"`
}

func (m *EC2Mapper) describeInternetGateways(params map[string]any, store *core.Store, identity *Identity) (*DescribeIGWsResult, error) {
	var filters []core.Filter

	if igwIDs, ok := params["InternetGatewayId"].([]any); ok {
		var values []string
		for _, v := range igwIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if igwID, ok := params["InternetGatewayId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{igwID}})
	}

	resources := store.FilterResources("internet-gateway", filters)

	result := &DescribeIGWsResult{}
	for _, r := range resources {
		result.Items = append(result.Items, buildIGWItem(r, store))
	}
	return result, nil
}

// --- DeleteInternetGateway ---

func (m *EC2Mapper) deleteInternetGateway(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	igwID, _ := params["InternetGatewayId"].(string)
	if igwID == "" {
		return nil, &core.InvalidParameterError{Field: "InternetGatewayId", Message: "InternetGatewayId is required"}
	}

	r, err := store.GetByProviderID("aws", igwID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- AttachInternetGateway ---

func (m *EC2Mapper) attachInternetGateway(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	igwID, _ := params["InternetGatewayId"].(string)
	vpcID, _ := params["VpcId"].(string)

	igw, err := store.GetByProviderID("aws", igwID)
	if err != nil {
		return nil, err
	}

	network, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, err
	}

	store.Update(igw.URN, map[string]any{"NetworkRef": network.URN})
	return nil, nil
}

// --- DetachInternetGateway ---

func (m *EC2Mapper) detachInternetGateway(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	igwID, _ := params["InternetGatewayId"].(string)

	igw, err := store.GetByProviderID("aws", igwID)
	if err != nil {
		return nil, err
	}

	igw.Spec["NetworkRef"] = ""
	igw.Status["State"] = "detached"
	return nil, nil
}

// --- AllocateAddress ---

type AllocateAddressResult struct {
	XMLName      xml.Name `xml:"AllocateAddressResponse"`
	PublicIp     string   `xml:"publicIp"`
	AllocationId string   `xml:"allocationId"`
	Domain       string   `xml:"domain"`
}

func (m *EC2Mapper) allocateAddress(params map[string]any, store *core.Store, identity *Identity) (*AllocateAddressResult, error) {
	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("elastic-address", "", map[string]any{"Domain": "vpc"})
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	eipAllocID := awsutil.GenerateEIPAllocID()
	store.SetProviderID(r.URN, "aws", eipAllocID)

	publicIP, _ := r.Outputs["PublicIP"].(string)
	return &AllocateAddressResult{
		PublicIp:     publicIP,
		AllocationId: eipAllocID,
		Domain:       "vpc",
	}, nil
}

// --- DescribeAddresses ---

type DescribeAddressesResult struct {
	XMLName xml.Name      `xml:"addressesSet"`
	Items   []AddressItem `xml:"item"`
}

type AddressItem struct {
	PublicIp     string    `xml:"publicIp"`
	AllocationId string    `xml:"allocationId"`
	Domain       string    `xml:"domain"`
	TagSet       EC2TagSet `xml:"tagSet"`
}

func (m *EC2Mapper) describeAddresses(params map[string]any, store *core.Store, identity *Identity) (*DescribeAddressesResult, error) {
	var filters []core.Filter

	if allocIDs, ok := params["AllocationId"].([]any); ok {
		var values []string
		for _, v := range allocIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if allocID, ok := params["AllocationId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{allocID}})
	}

	resources := store.FilterResources("elastic-address", filters)

	result := &DescribeAddressesResult{}
	for _, r := range resources {
		publicIP, _ := r.Outputs["PublicIP"].(string)
		item := AddressItem{
			PublicIp:     publicIP,
			AllocationId: r.ProviderID["aws"],
			Domain:       "vpc",
		}
		if len(r.Tags) > 0 {
			for k, v := range r.Tags {
				item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
			}
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}

// --- ReleaseAddress ---

func (m *EC2Mapper) releaseAddress(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	allocID, _ := params["AllocationId"].(string)
	if allocID == "" {
		return nil, &core.InvalidParameterError{Field: "AllocationId", Message: "AllocationId is required"}
	}

	r, err := store.GetByProviderID("aws", allocID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- CreateNatGateway ---

type CreateNatGatewayResult struct {
	XMLName xml.Name `xml:"natGateway"`
	NatGWItem
}

type NatGWItem struct {
	NatGatewayId         string          `xml:"natGatewayId"`
	State                string          `xml:"state"`
	SubnetId             string          `xml:"subnetId"`
	VpcId                string          `xml:"vpcId"`
	NatGatewayAddressSet NatGWAddressSet `xml:"natGatewayAddressSet"`
	TagSet               EC2TagSet       `xml:"tagSet"`
}

type NatGWAddressSet struct {
	Items []NatGWAddress `xml:"item"`
}

type NatGWAddress struct {
	AllocationId       string `xml:"allocationId"`
	PublicIp           string `xml:"publicIp"`
	NetworkInterfaceId string `xml:"networkInterfaceId"`
}

func (m *EC2Mapper) createNatGateway(params map[string]any, store *core.Store, identity *Identity) (*CreateNatGatewayResult, error) {
	subnetID, _ := params["SubnetId"].(string)
	allocID, _ := params["AllocationId"].(string)

	if subnetID == "" {
		return nil, &core.InvalidParameterError{Field: "SubnetId", Message: "SubnetId is required"}
	}
	if allocID == "" {
		return nil, &core.InvalidParameterError{Field: "AllocationId", Message: "AllocationId is required"}
	}

	subnet, err := store.GetByProviderID("aws", subnetID)
	if err != nil {
		return nil, &core.InvalidParameterError{Field: "SubnetId", Message: "Subnet not found: " + subnetID}
	}

	eip, err := store.GetByProviderID("aws", allocID)
	if err != nil {
		return nil, &core.InvalidParameterError{Field: "AllocationId", Message: "EIP not found: " + allocID}
	}

	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("nat-gateway", "", map[string]any{
		"SubnetRef":         subnet.URN,
		"ElasticAddressRef": eip.URN,
	})
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	natID := awsutil.GenerateNATID()
	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	store.SetProviderID(r.URN, "aws", natID)
	store.SetProviderARN(r.URN, "aws", awsID.EC2ARN("natgateway", natID))

	vpcID := resolveVpcID(subnet, store)
	publicIP, _ := r.Outputs["PublicIP"].(string)
	eniID, _ := r.Outputs["NetworkInterfaceID"].(string)

	item := NatGWItem{
		NatGatewayId: natID,
		State:        "available",
		SubnetId:     subnetID,
		VpcId:        vpcID,
		NatGatewayAddressSet: NatGWAddressSet{
			Items: []NatGWAddress{{
				AllocationId:       allocID,
				PublicIp:           publicIP,
				NetworkInterfaceId: eniID,
			}},
		},
	}

	if len(r.Tags) > 0 {
		for k, v := range r.Tags {
			item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
		}
	}

	return &CreateNatGatewayResult{NatGWItem: item}, nil
}

// --- DescribeNatGateways ---

type DescribeNatGatewaysResult struct {
	XMLName xml.Name    `xml:"natGatewaySet"`
	Items   []NatGWItem `xml:"item"`
}

func (m *EC2Mapper) describeNatGateways(params map[string]any, store *core.Store, identity *Identity) (*DescribeNatGatewaysResult, error) {
	var filters []core.Filter

	if natIDs, ok := params["NatGatewayId"].([]any); ok {
		var values []string
		for _, v := range natIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if natID, ok := params["NatGatewayId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{natID}})
	}

	resources := store.FilterResources("nat-gateway", filters)

	result := &DescribeNatGatewaysResult{}
	for _, r := range resources {
		subnetRef, _ := r.Spec["SubnetRef"].(string)
		eipRef, _ := r.Spec["ElasticAddressRef"].(string)

		var subnetID, vpcID, allocID, publicIP string
		if sub, err := store.Get(subnetRef); err == nil {
			subnetID = sub.ProviderID["aws"]
			vpcID = resolveVpcID(sub, store)
		}
		if eipRes, err := store.Get(eipRef); err == nil {
			allocID = eipRes.ProviderID["aws"]
			if ip, ok := eipRes.Outputs["PublicIP"].(string); ok {
				publicIP = ip
			}
		}

		eniID, _ := r.Outputs["NetworkInterfaceID"].(string)
		state, _ := r.Status["State"].(string)

		item := NatGWItem{
			NatGatewayId: r.ProviderID["aws"],
			State:        state,
			SubnetId:     subnetID,
			VpcId:        vpcID,
			NatGatewayAddressSet: NatGWAddressSet{
				Items: []NatGWAddress{{
					AllocationId:       allocID,
					PublicIp:           publicIP,
					NetworkInterfaceId: eniID,
				}},
			},
		}

		if len(r.Tags) > 0 {
			for k, v := range r.Tags {
				item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
			}
		}

		result.Items = append(result.Items, item)
	}
	return result, nil
}

// --- DeleteNatGateway ---

type DeleteNatGatewayResult struct {
	XMLName      xml.Name `xml:"DeleteNatGatewayResponse"`
	NatGatewayId string   `xml:"natGatewayId"`
}

func (m *EC2Mapper) deleteNatGateway(params map[string]any, store *core.Store, identity *Identity) (*DeleteNatGatewayResult, error) {
	natID, _ := params["NatGatewayId"].(string)
	if natID == "" {
		return nil, &core.InvalidParameterError{Field: "NatGatewayId", Message: "NatGatewayId is required"}
	}

	r, err := store.GetByProviderID("aws", natID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return &DeleteNatGatewayResult{NatGatewayId: natID}, nil
}
