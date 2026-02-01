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
