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
	case "CreateRouteTable":
		return m.createRouteTable(params, store, identity)
	case "DescribeRouteTables":
		return m.describeRouteTables(params, store, identity)
	case "DeleteRouteTable":
		return m.deleteRouteTable(params, store, identity)
	case "CreateRoute":
		return m.createRoute(params, store, identity)
	case "ReplaceRoute":
		return m.replaceRoute(params, store, identity)
	case "AssociateRouteTable":
		return m.associateRouteTable(params, store, identity)
	case "DisassociateRouteTable":
		return m.disassociateRouteTable(params, store, identity)
	case "ReplaceRouteTableAssociation":
		return m.replaceRouteTableAssociation(params, store, identity)
	case "CreateSecurityGroup":
		return m.createSecurityGroup(params, store, identity)
	case "DescribeSecurityGroups":
		return m.describeSecurityGroups(params, store, identity)
	case "DeleteSecurityGroup":
		return m.deleteSecurityGroup(params, store, identity)
	case "AuthorizeSecurityGroupIngress":
		return m.authorizeSecurityGroupIngress(params, store, identity)
	case "AuthorizeSecurityGroupEgress":
		return m.authorizeSecurityGroupEgress(params, store, identity)
	case "RevokeSecurityGroupIngress":
		return m.revokeSecurityGroupIngress(params, store, identity)
	case "RevokeSecurityGroupEgress":
		return m.revokeSecurityGroupEgress(params, store, identity)
	case "DescribeSecurityGroupRules":
		return m.describeSecurityGroupRules(params, store, identity)
	case "CreateTags":
		return m.createTags(params, store, identity)
	case "DescribeVpcClassicLink":
		return m.describeVpcClassicLink()
	case "DescribeVpcClassicLinkDnsSupport":
		return m.describeVpcClassicLinkDnsSupport()
	case "DescribeNetworkAcls":
		return m.describeNetworkAcls()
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
	ConnectivityType     string          `xml:"connectivityType"`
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
		NatGatewayId:     natID,
		ConnectivityType: "public",
		State:            "available",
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
			NatGatewayId:     r.ProviderID["aws"],
			ConnectivityType: "public",
			State:            state,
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

// --- CreateRouteTable ---

type CreateRouteTableResult struct {
	XMLName xml.Name `xml:"routeTable"`
	RouteTableItem
}

type RouteTableItem struct {
	RouteTableId   string              `xml:"routeTableId"`
	VpcId          string              `xml:"vpcId"`
	RouteSet       RouteSet            `xml:"routeSet"`
	AssociationSet RTAssociationSet    `xml:"associationSet"`
	TagSet         EC2TagSet           `xml:"tagSet"`
}

type RouteSet struct {
	Items []RouteItem `xml:"item"`
}

type RouteItem struct {
	DestinationCidrBlock string `xml:"destinationCidrBlock"`
	GatewayId            string `xml:"gatewayId,omitempty"`
	NatGatewayId         string `xml:"natGatewayId,omitempty"`
	State                string `xml:"state"`
	Origin               string `xml:"origin"`
}

type RTAssociationSet struct {
	Items []RTAssociationItem `xml:"item"`
}

type RTAssociationItem struct {
	RouteTableAssociationId string           `xml:"routeTableAssociationId"`
	RouteTableId            string           `xml:"routeTableId"`
	SubnetId                string           `xml:"subnetId,omitempty"`
	Main                    bool             `xml:"main"`
	AssociationState        RTAssocState     `xml:"associationState"`
}

type RTAssocState struct {
	State string `xml:"state"`
}

func (m *EC2Mapper) createRouteTable(params map[string]any, store *core.Store, identity *Identity) (*CreateRouteTableResult, error) {
	vpcID, _ := params["VpcId"].(string)
	if vpcID == "" {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VpcId is required"}
	}

	network, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VPC not found: " + vpcID}
	}

	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("route-table", "", map[string]any{
		"NetworkRef": network.URN,
	})
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	rtbID := awsutil.GenerateRTBID()
	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	store.SetProviderID(r.URN, "aws", rtbID)
	store.SetProviderARN(r.URN, "aws", awsID.EC2ARN("route-table", rtbID))

	return &CreateRouteTableResult{RouteTableItem: buildRouteTableItem(r, vpcID, store, identity)}, nil
}

func buildRouteTableItem(r *core.Resource, vpcID string, store *core.Store, identity *Identity) RouteTableItem {
	item := RouteTableItem{
		RouteTableId: r.ProviderID["aws"],
		VpcId:        vpcID,
	}

	// Build routes
	if routes, ok := r.Spec["Routes"].([]map[string]any); ok {
		for _, route := range routes {
			ri := RouteItem{
				State:  "active",
				Origin: "CreateRoute",
			}
			if dest, ok := route["DestinationCidrBlock"].(string); ok {
				ri.DestinationCidrBlock = dest
			}
			if gwURN, ok := route["GatewayRef"].(string); ok {
				if gw, err := store.Get(gwURN); err == nil {
					ri.GatewayId = gw.ProviderID["aws"]
				}
			}
			if natURN, ok := route["NatGatewayRef"].(string); ok {
				if nat, err := store.Get(natURN); err == nil {
					ri.NatGatewayId = nat.ProviderID["aws"]
				}
			}
			item.RouteSet.Items = append(item.RouteSet.Items, ri)
		}
	}

	// Add local route
	if networkRef, ok := r.Spec["NetworkRef"].(string); ok {
		if network, err := store.Get(networkRef); err == nil {
			if cidr, ok := network.Spec["CIDRBlock"].(string); ok {
				item.RouteSet.Items = append([]RouteItem{{
					DestinationCidrBlock: cidr,
					GatewayId:            "local",
					State:                "active",
					Origin:               "CreateRouteTable",
				}}, item.RouteSet.Items...)
			}
		}
	}

	// Build associations
	isDefault, _ := r.Spec["IsDefault"].(bool)
	if isDefault {
		// Default RT has a main association
		assocID := awsutil.GenerateRTBAssocID()
		item.AssociationSet.Items = append(item.AssociationSet.Items, RTAssociationItem{
			RouteTableAssociationId: assocID,
			RouteTableId:            r.ProviderID["aws"],
			Main:                    true,
			AssociationState:        RTAssocState{State: "associated"},
		})
	}

	// Find explicit associations
	rtas := store.List("route-table-association")
	for _, rta := range rtas {
		if rtRef, ok := rta.Spec["RouteTableRef"].(string); ok && rtRef == r.URN {
			assocItem := RTAssociationItem{
				RouteTableAssociationId: rta.ProviderID["aws"],
				RouteTableId:            r.ProviderID["aws"],
				Main:                    false,
				AssociationState:        RTAssocState{State: "associated"},
			}
			if subRef, ok := rta.Spec["SubnetRef"].(string); ok {
				if sub, err := store.Get(subRef); err == nil {
					assocItem.SubnetId = sub.ProviderID["aws"]
				}
			}
			item.AssociationSet.Items = append(item.AssociationSet.Items, assocItem)
		}
	}

	if len(r.Tags) > 0 {
		for k, v := range r.Tags {
			item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
		}
	}

	return item
}

// --- DescribeRouteTables ---

type DescribeRouteTablesResult struct {
	XMLName xml.Name         `xml:"routeTableSet"`
	Items   []RouteTableItem `xml:"item"`
}

func (m *EC2Mapper) describeRouteTables(params map[string]any, store *core.Store, identity *Identity) (*DescribeRouteTablesResult, error) {
	var filters []core.Filter
	var mainFilter bool
	var vpcFilter string

	if rtIDs, ok := params["RouteTableId"].([]any); ok {
		var values []string
		for _, v := range rtIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if rtID, ok := params["RouteTableId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{rtID}})
	}

	// Check for association.main, vpc-id, and route-table-association-id filters
	var assocIDFilter string
	if filterList, ok := params["Filter"].([]any); ok {
		for _, item := range filterList {
			fm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := fm["Name"].(string)
			if name == "association.main" {
				if valList, ok := fm["Value"].([]any); ok && len(valList) > 0 {
					if v, ok := valList[0].(string); ok && v == "true" {
						mainFilter = true
					}
				}
			}
			if name == "vpc-id" {
				if valList, ok := fm["Value"].([]any); ok && len(valList) > 0 {
					if v, ok := valList[0].(string); ok {
						vpcFilter = v
					}
				}
			}
			if name == "association.route-table-association-id" {
				if valList, ok := fm["Value"].([]any); ok && len(valList) > 0 {
					if v, ok := valList[0].(string); ok {
						assocIDFilter = v
					}
				}
			}
		}
	}

	resources := store.FilterResources("route-table", filters)

	// Apply main, vpc, and association-id filters manually
	result := &DescribeRouteTablesResult{}
	for _, r := range resources {
		if mainFilter {
			isDefault, _ := r.Spec["IsDefault"].(bool)
			if !isDefault {
				continue
			}
		}
		if vpcFilter != "" {
			networkRef, _ := r.Spec["NetworkRef"].(string)
			if networkRef != "" {
				if network, err := store.Get(networkRef); err == nil {
					if network.ProviderID["aws"] != vpcFilter {
						continue
					}
				}
			}
		}
		if assocIDFilter != "" {
			hasAssoc := false
			rtas := store.List("route-table-association")
			for _, rta := range rtas {
				if rtRef, ok := rta.Spec["RouteTableRef"].(string); ok && rtRef == r.URN {
					if rta.ProviderID["aws"] == assocIDFilter {
						hasAssoc = true
						break
					}
				}
			}
			if !hasAssoc {
				continue
			}
		}

		vpcID := ""
		if networkRef, _ := r.Spec["NetworkRef"].(string); networkRef != "" {
			if network, err := store.Get(networkRef); err == nil {
				vpcID = network.ProviderID["aws"]
			}
		}

		result.Items = append(result.Items, buildRouteTableItem(r, vpcID, store, identity))
	}
	return result, nil
}

// --- DeleteRouteTable ---

func (m *EC2Mapper) deleteRouteTable(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	rtbID, _ := params["RouteTableId"].(string)
	if rtbID == "" {
		return nil, &core.InvalidParameterError{Field: "RouteTableId", Message: "RouteTableId is required"}
	}

	r, err := store.GetByProviderID("aws", rtbID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- CreateRoute ---

func (m *EC2Mapper) createRoute(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	rtbID, _ := params["RouteTableId"].(string)
	dest, _ := params["DestinationCidrBlock"].(string)

	rt, err := store.GetByProviderID("aws", rtbID)
	if err != nil {
		return nil, err
	}

	route := map[string]any{
		"DestinationCidrBlock": dest,
	}

	// Resolve gateway
	if gwID, ok := params["GatewayId"].(string); ok && gwID != "" {
		gw, err := store.GetByProviderID("aws", gwID)
		if err != nil {
			return nil, err
		}
		route["GatewayRef"] = gw.URN
	}
	if natID, ok := params["NatGatewayId"].(string); ok && natID != "" {
		nat, err := store.GetByProviderID("aws", natID)
		if err != nil {
			return nil, err
		}
		route["NatGatewayRef"] = nat.URN
	}

	routes, _ := rt.Spec["Routes"].([]map[string]any)
	routes = append(routes, route)
	store.Update(rt.URN, map[string]any{"Routes": routes})

	return nil, nil
}

// --- ReplaceRoute ---

func (m *EC2Mapper) replaceRoute(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	rtbID, _ := params["RouteTableId"].(string)
	dest, _ := params["DestinationCidrBlock"].(string)

	rt, err := store.GetByProviderID("aws", rtbID)
	if err != nil {
		return nil, err
	}

	routes, _ := rt.Spec["Routes"].([]map[string]any)
	for i, r := range routes {
		if d, ok := r["DestinationCidrBlock"].(string); ok && d == dest {
			routes = append(routes[:i], routes[i+1:]...)
			break
		}
	}

	route := map[string]any{"DestinationCidrBlock": dest}
	if gwID, ok := params["GatewayId"].(string); ok && gwID != "" {
		gw, err := store.GetByProviderID("aws", gwID)
		if err != nil {
			return nil, err
		}
		route["GatewayRef"] = gw.URN
	}
	if natID, ok := params["NatGatewayId"].(string); ok && natID != "" {
		nat, err := store.GetByProviderID("aws", natID)
		if err != nil {
			return nil, err
		}
		route["NatGatewayRef"] = nat.URN
	}

	routes = append(routes, route)
	store.Update(rt.URN, map[string]any{"Routes": routes})

	return nil, nil
}

// --- AssociateRouteTable ---

type AssociateRouteTableResult struct {
	XMLName       xml.Name `xml:"AssociateRouteTableResponse"`
	AssociationId string   `xml:"associationId"`
}

func (m *EC2Mapper) associateRouteTable(params map[string]any, store *core.Store, identity *Identity) (*AssociateRouteTableResult, error) {
	rtbID, _ := params["RouteTableId"].(string)
	subnetID, _ := params["SubnetId"].(string)

	rt, err := store.GetByProviderID("aws", rtbID)
	if err != nil {
		return nil, err
	}

	subnet, err := store.GetByProviderID("aws", subnetID)
	if err != nil {
		return nil, err
	}

	rta, err := store.Create("route-table-association", "", map[string]any{
		"SubnetRef":     subnet.URN,
		"RouteTableRef": rt.URN,
	})
	if err != nil {
		return nil, err
	}

	assocID := awsutil.GenerateRTBAssocID()
	store.SetProviderID(rta.URN, "aws", assocID)

	return &AssociateRouteTableResult{AssociationId: assocID}, nil
}

// --- DisassociateRouteTable ---

func (m *EC2Mapper) disassociateRouteTable(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	assocID, _ := params["AssociationId"].(string)
	if assocID == "" {
		return nil, &core.InvalidParameterError{Field: "AssociationId", Message: "AssociationId is required"}
	}

	rta, err := store.GetByProviderID("aws", assocID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(rta.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- ReplaceRouteTableAssociation ---

type ReplaceRTAssocResult struct {
	XMLName          xml.Name `xml:"ReplaceRouteTableAssociationResponse"`
	NewAssociationId string   `xml:"newAssociationId"`
}

func (m *EC2Mapper) replaceRouteTableAssociation(params map[string]any, store *core.Store, identity *Identity) (*ReplaceRTAssocResult, error) {
	assocID, _ := params["AssociationId"].(string)
	rtbID, _ := params["RouteTableId"].(string)

	// Delete old association
	oldRTA, err := store.GetByProviderID("aws", assocID)
	if err != nil {
		return nil, err
	}

	subnetRef, _ := oldRTA.Spec["SubnetRef"].(string)
	if err := store.Delete(oldRTA.URN); err != nil {
		return nil, err
	}

	// Create new association
	rt, err := store.GetByProviderID("aws", rtbID)
	if err != nil {
		return nil, err
	}

	newRTA, err := store.Create("route-table-association", "", map[string]any{
		"SubnetRef":     subnetRef,
		"RouteTableRef": rt.URN,
	})
	if err != nil {
		return nil, err
	}

	newAssocID := awsutil.GenerateRTBAssocID()
	store.SetProviderID(newRTA.URN, "aws", newAssocID)

	return &ReplaceRTAssocResult{NewAssociationId: newAssocID}, nil
}

// --- CreateSecurityGroup ---

type CreateSecurityGroupResult struct {
	XMLName xml.Name `xml:"CreateSecurityGroupResponse"`
	GroupId string   `xml:"groupId"`
}

func (m *EC2Mapper) createSecurityGroup(params map[string]any, store *core.Store, identity *Identity) (*CreateSecurityGroupResult, error) {
	vpcID, _ := params["VpcId"].(string)
	groupName, _ := params["GroupName"].(string)
	description, _ := params["GroupDescription"].(string)

	if vpcID == "" {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VpcId is required"}
	}

	network, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VPC not found: " + vpcID}
	}

	var tags map[string]string
	if tagSpecs, ok := params["TagSpecification"].([]any); ok {
		tags = awsutil.ParseTagSpecifications(tagSpecs)
	}

	r, err := store.Create("security-group", groupName, map[string]any{
		"NetworkRef":  network.URN,
		"Description": description,
	})
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	sgID := awsutil.GenerateSGID()
	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	store.SetProviderID(r.URN, "aws", sgID)
	store.SetProviderARN(r.URN, "aws", awsID.EC2ARN("security-group", sgID))

	return &CreateSecurityGroupResult{GroupId: sgID}, nil
}

// --- DescribeSecurityGroups ---

type DescribeSecurityGroupsResult struct {
	XMLName xml.Name    `xml:"securityGroupInfo"`
	Items   []SGItem    `xml:"item"`
}

type SGItem struct {
	OwnerId              string         `xml:"ownerId"`
	GroupId              string         `xml:"groupId"`
	GroupName            string         `xml:"groupName"`
	GroupDescription     string         `xml:"groupDescription"`
	VpcId                string         `xml:"vpcId"`
	IpPermissions        IPPermSet      `xml:"ipPermissions"`
	IpPermissionsEgress  IPPermSet      `xml:"ipPermissionsEgress"`
	TagSet               EC2TagSet      `xml:"tagSet"`
}

type IPPermSet struct {
	Items []IPPermItem `xml:"item"`
}

type IPPermItem struct {
	IpProtocol       string           `xml:"ipProtocol"`
	FromPort         int              `xml:"fromPort"`
	ToPort           int              `xml:"toPort"`
	IpRanges         IPRangeSet       `xml:"ipRanges"`
	UserIdGroupPairs UserIdGroupSet   `xml:"groups"`
}

type IPRangeSet struct {
	Items []IPRangeItem `xml:"item"`
}

type IPRangeItem struct {
	CidrIp string `xml:"cidrIp"`
}

type UserIdGroupSet struct {
	Items []UserIdGroupPair `xml:"item"`
}

type UserIdGroupPair struct {
	GroupId string `xml:"groupId"`
}

func buildIPPermissions(rules []map[string]any) []IPPermItem {
	var perms []IPPermItem
	for _, rule := range rules {
		perm := IPPermItem{}
		if p, ok := rule["Protocol"].(string); ok {
			perm.IpProtocol = p
		}
		perm.FromPort = toInt(rule["FromPort"])
		perm.ToPort = toInt(rule["ToPort"])
		if cidrs, ok := rule["CIDRBlocks"].([]string); ok {
			for _, cidr := range cidrs {
				perm.IpRanges.Items = append(perm.IpRanges.Items, IPRangeItem{CidrIp: cidr})
			}
		}
		if cidrs, ok := rule["CIDRBlocks"].([]any); ok {
			for _, cidr := range cidrs {
				if s, ok := cidr.(string); ok {
					perm.IpRanges.Items = append(perm.IpRanges.Items, IPRangeItem{CidrIp: s})
				}
			}
		}
		if groups, ok := rule["SecurityGroups"].([]string); ok {
			for _, gid := range groups {
				perm.UserIdGroupPairs.Items = append(perm.UserIdGroupPairs.Items, UserIdGroupPair{GroupId: gid})
			}
		}
		if groups, ok := rule["SecurityGroups"].([]any); ok {
			for _, g := range groups {
				if s, ok := g.(string); ok {
					perm.UserIdGroupPairs.Items = append(perm.UserIdGroupPairs.Items, UserIdGroupPair{GroupId: s})
				}
			}
		}
		perms = append(perms, perm)
	}
	return perms
}

func buildSGItem(r *core.Resource, store *core.Store, identity *Identity) SGItem {
	item := SGItem{
		OwnerId:          identity.AccountID,
		GroupId:          r.ProviderID["aws"],
		GroupName:        r.Name,
		GroupDescription: "",
		VpcId:           "",
	}

	if desc, ok := r.Spec["Description"].(string); ok {
		item.GroupDescription = desc
	}

	if networkRef, ok := r.Spec["NetworkRef"].(string); ok {
		if network, err := store.Get(networkRef); err == nil {
			item.VpcId = network.ProviderID["aws"]
		}
	}

	if ingress, ok := r.Spec["IngressRules"].([]map[string]any); ok {
		item.IpPermissions.Items = buildIPPermissions(ingress)
	}
	if egress, ok := r.Spec["EgressRules"].([]map[string]any); ok {
		item.IpPermissionsEgress.Items = buildIPPermissions(egress)
	}

	if len(r.Tags) > 0 {
		for k, v := range r.Tags {
			item.TagSet.Items = append(item.TagSet.Items, EC2TagItem{Key: k, Value: v})
		}
	}

	return item
}

func (m *EC2Mapper) describeSecurityGroups(params map[string]any, store *core.Store, identity *Identity) (*DescribeSecurityGroupsResult, error) {
	var filters []core.Filter

	if sgIDs, ok := params["GroupId"].([]any); ok {
		var values []string
		for _, v := range sgIDs {
			if s, ok := v.(string); ok {
				values = append(values, s)
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: values})
		}
	} else if sgID, ok := params["GroupId"].(string); ok {
		filters = append(filters, core.Filter{Field: "ProviderID.aws", Values: []string{sgID}})
	}

	resources := store.FilterResources("security-group", filters)

	result := &DescribeSecurityGroupsResult{}
	for _, r := range resources {
		result.Items = append(result.Items, buildSGItem(r, store, identity))
	}
	return result, nil
}

// --- DeleteSecurityGroup ---

func (m *EC2Mapper) deleteSecurityGroup(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	sgID, _ := params["GroupId"].(string)
	if sgID == "" {
		return nil, &core.InvalidParameterError{Field: "GroupId", Message: "GroupId is required"}
	}

	r, err := store.GetByProviderID("aws", sgID)
	if err != nil {
		return nil, err
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return nil, nil
}

// --- AuthorizeSecurityGroupIngress ---

func (m *EC2Mapper) authorizeSecurityGroupIngress(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	sgID, _ := params["GroupId"].(string)
	r, err := store.GetByProviderID("aws", sgID)
	if err != nil {
		return nil, err
	}

	newRules := parseIPPermissions(params)
	ingress, _ := r.Spec["IngressRules"].([]map[string]any)
	ingress = append(ingress, newRules...)
	store.Update(r.URN, map[string]any{"IngressRules": ingress})

	return nil, nil
}

// --- AuthorizeSecurityGroupEgress ---

func (m *EC2Mapper) authorizeSecurityGroupEgress(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	sgID, _ := params["GroupId"].(string)
	r, err := store.GetByProviderID("aws", sgID)
	if err != nil {
		return nil, err
	}

	newRules := parseIPPermissions(params)
	egress, _ := r.Spec["EgressRules"].([]map[string]any)
	egress = append(egress, newRules...)
	store.Update(r.URN, map[string]any{"EgressRules": egress})

	return nil, nil
}

// --- RevokeSecurityGroupIngress ---

func (m *EC2Mapper) revokeSecurityGroupIngress(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	sgID, _ := params["GroupId"].(string)
	r, err := store.GetByProviderID("aws", sgID)
	if err != nil {
		return nil, err
	}

	toRemove := parseIPPermissions(params)
	ingress, _ := r.Spec["IngressRules"].([]map[string]any)
	ingress = removeMatchingRules(ingress, toRemove)
	store.Update(r.URN, map[string]any{"IngressRules": ingress})

	return nil, nil
}

// --- RevokeSecurityGroupEgress ---

func (m *EC2Mapper) revokeSecurityGroupEgress(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	sgID, _ := params["GroupId"].(string)
	r, err := store.GetByProviderID("aws", sgID)
	if err != nil {
		return nil, err
	}

	toRemove := parseIPPermissions(params)
	egress, _ := r.Spec["EgressRules"].([]map[string]any)
	egress = removeMatchingRules(egress, toRemove)
	store.Update(r.URN, map[string]any{"EgressRules": egress})

	return nil, nil
}

// extractEC2MemberList handles both []any and {"member": []any} formats from query protocol
func extractEC2MemberList(params map[string]any, key string) []any {
	if arr, ok := params[key].([]any); ok {
		return arr
	}
	if m, ok := params[key].(map[string]any); ok {
		if members, ok := m["member"].([]any); ok {
			return members
		}
	}
	return nil
}

func parseIPPermissions(params map[string]any) []map[string]any {
	var rules []map[string]any
	perms := extractEC2MemberList(params, "IpPermissions")
	if len(perms) == 0 {
		return rules
	}
	for _, p := range perms {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		rule := map[string]any{}
		if proto, ok := pm["IpProtocol"].(string); ok {
			rule["Protocol"] = proto
		}
		if fp, ok := pm["FromPort"].(string); ok {
			rule["FromPort"] = parseInt(fp)
		}
		if tp, ok := pm["ToPort"].(string); ok {
			rule["ToPort"] = parseInt(tp)
		}
		var cidrs []string
		ipRanges := extractEC2MemberList(pm, "IpRanges")
		for _, r := range ipRanges {
			if rm, ok := r.(map[string]any); ok {
				if cidr, ok := rm["CidrIp"].(string); ok {
					cidrs = append(cidrs, cidr)
				}
			}
		}
		if len(cidrs) > 0 {
			rule["CIDRBlocks"] = cidrs
		}
		var sgIDs []string
		groups := extractEC2MemberList(pm, "Groups")
		if len(groups) == 0 {
			groups = extractEC2MemberList(pm, "UserIdGroupPairs")
		}
		for _, g := range groups {
			if gm, ok := g.(map[string]any); ok {
				if gid, ok := gm["GroupId"].(string); ok {
					sgIDs = append(sgIDs, gid)
				}
			}
		}
		if len(sgIDs) > 0 {
			rule["SecurityGroups"] = sgIDs
		}
		rules = append(rules, rule)
	}
	return rules
}

func parseInt(s string) int {
	n := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			n = n*10 + int(c-'0')
		}
	}
	return n
}

func removeMatchingRules(existing, toRemove []map[string]any) []map[string]any {
	var result []map[string]any
	for _, rule := range existing {
		if !matchesAnyRule(rule, toRemove) {
			result = append(result, rule)
		}
	}
	return result
}

func matchesAnyRule(rule map[string]any, candidates []map[string]any) bool {
	for _, c := range candidates {
		if ruleMatches(rule, c) {
			return true
		}
	}
	return false
}

func ruleMatches(a, b map[string]any) bool {
	aProto, _ := a["Protocol"].(string)
	bProto, _ := b["Protocol"].(string)
	if aProto != bProto {
		return false
	}
	aFrom := toInt(a["FromPort"])
	bFrom := toInt(b["FromPort"])
	if aFrom != bFrom {
		return false
	}
	aTo := toInt(a["ToPort"])
	bTo := toInt(b["ToPort"])
	return aTo == bTo
}

func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case string:
		return parseInt(x)
	default:
		return 0
	}
}

// --- DescribeSecurityGroupRules ---

type DescribeSecurityGroupRulesResult struct {
	XMLName xml.Name   `xml:"securityGroupRuleSet"`
	Items   []SGRuleItem `xml:"item"`
}

type SGRuleItem struct {
	SecurityGroupRuleId string `xml:"securityGroupRuleId"`
	GroupId             string `xml:"groupId"`
	IsEgress            bool   `xml:"isEgress"`
	IpProtocol          string `xml:"ipProtocol"`
	FromPort            int    `xml:"fromPort"`
	ToPort              int    `xml:"toPort"`
	CidrIpv4            string `xml:"cidrIpv4,omitempty"`
}

func (m *EC2Mapper) describeSecurityGroupRules(params map[string]any, store *core.Store, identity *Identity) (*DescribeSecurityGroupRulesResult, error) {
	result := &DescribeSecurityGroupRulesResult{}

	// Filter by security-group-rule-id or group-id from filters
	var targetGroupIDs []string

	if filterList, ok := params["Filter"].([]any); ok {
		for _, item := range filterList {
			fm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := fm["Name"].(string)
			if name == "group-id" {
				if valList, ok := fm["Value"].([]any); ok {
					for _, v := range valList {
						if s, ok := v.(string); ok {
							targetGroupIDs = append(targetGroupIDs, s)
						}
					}
				}
			}
		}
	}

	sgs := store.List("security-group")
	for _, sg := range sgs {
		sgID := sg.ProviderID["aws"]
		if len(targetGroupIDs) > 0 && !containsString(targetGroupIDs, sgID) {
			continue
		}

		ruleIDs, _ := sg.Outputs["RuleIDs"].([]string)
		ruleIdx := 0

		if ingress, ok := sg.Spec["IngressRules"].([]map[string]any); ok {
			for _, rule := range ingress {
				ruleID := ""
				if ruleIdx < len(ruleIDs) {
					ruleID = ruleIDs[ruleIdx]
					ruleIdx++
				}
				proto, _ := rule["Protocol"].(string)
				cidrs, _ := rule["CIDRBlocks"].([]string)
				cidr := ""
				if len(cidrs) > 0 {
					cidr = cidrs[0]
				}
				result.Items = append(result.Items, SGRuleItem{
					SecurityGroupRuleId: ruleID,
					GroupId:             sgID,
					IsEgress:            false,
					IpProtocol:          proto,
					FromPort:            toInt(rule["FromPort"]),
					ToPort:              toInt(rule["ToPort"]),
					CidrIpv4:            cidr,
				})
			}
		}

		if egress, ok := sg.Spec["EgressRules"].([]map[string]any); ok {
			for _, rule := range egress {
				ruleID := ""
				if ruleIdx < len(ruleIDs) {
					ruleID = ruleIDs[ruleIdx]
					ruleIdx++
				}
				proto, _ := rule["Protocol"].(string)
				cidrs, _ := rule["CIDRBlocks"].([]string)
				cidr := ""
				if len(cidrs) > 0 {
					cidr = cidrs[0]
				}
				result.Items = append(result.Items, SGRuleItem{
					SecurityGroupRuleId: ruleID,
					GroupId:             sgID,
					IsEgress:            true,
					IpProtocol:          proto,
					FromPort:            toInt(rule["FromPort"]),
					ToPort:              toInt(rule["ToPort"]),
					CidrIpv4:            cidr,
				})
			}
		}
	}
	return result, nil
}

func containsString(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}

// --- CreateTags ---

func (m *EC2Mapper) createTags(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	// Parse ResourceId list
	var resourceIDs []string
	if ids, ok := params["ResourceId"].([]any); ok {
		for _, id := range ids {
			if s, ok := id.(string); ok {
				resourceIDs = append(resourceIDs, s)
			}
		}
	} else if id, ok := params["ResourceId"].(string); ok {
		resourceIDs = []string{id}
	}

	// Parse Tag list
	tags := make(map[string]string)
	if tagList, ok := params["Tag"].([]any); ok {
		tags = awsutil.ParseEC2Tags(tagList)
	}

	for _, resID := range resourceIDs {
		r, err := store.GetByProviderID("aws", resID)
		if err != nil {
			continue
		}
		store.SetTags(r.URN, tags)
	}

	return nil, nil
}

// --- DescribeVpcClassicLink ---

type DescribeVpcClassicLinkResult struct {
	XMLName xml.Name `xml:"DescribeVpcClassicLinkResult"`
}

func (m *EC2Mapper) describeVpcClassicLink() (*DescribeVpcClassicLinkResult, error) {
	return &DescribeVpcClassicLinkResult{}, nil
}

// --- DescribeVpcClassicLinkDnsSupport ---

type DescribeVpcClassicLinkDnsSupportResult struct {
	XMLName xml.Name `xml:"DescribeVpcClassicLinkDnsSupportResult"`
}

func (m *EC2Mapper) describeVpcClassicLinkDnsSupport() (*DescribeVpcClassicLinkDnsSupportResult, error) {
	return &DescribeVpcClassicLinkDnsSupportResult{}, nil
}

// --- DescribeNetworkAcls ---

type DescribeNetworkAclsResult struct {
	XMLName xml.Name `xml:"DescribeNetworkAclsResult"`
}

func (m *EC2Mapper) describeNetworkAcls() (*DescribeNetworkAclsResult, error) {
	return &DescribeNetworkAclsResult{}, nil
}
