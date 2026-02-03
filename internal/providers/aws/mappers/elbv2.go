package mappers

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type ELBv2Mapper struct{}

func NewELBv2Mapper() *ELBv2Mapper {
	return &ELBv2Mapper{}
}

func (m *ELBv2Mapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	switch action {
	case "CreateLoadBalancer":
		return m.createLoadBalancer(params, store, identity)
	case "DescribeLoadBalancers":
		return m.describeLoadBalancers(params, store, identity)
	case "DeleteLoadBalancer":
		return m.deleteLoadBalancer(params, store, identity)
	case "DescribeLoadBalancerAttributes":
		return m.describeLBAttributes(params, store, identity)
	case "ModifyLoadBalancerAttributes":
		return m.modifyLBAttributes(params, store, identity)
	case "CreateTargetGroup":
		return m.createTargetGroup(params, store, identity)
	case "DescribeTargetGroups":
		return m.describeTargetGroups(params, store, identity)
	case "DeleteTargetGroup":
		return m.deleteTargetGroup(params, store, identity)
	case "ModifyTargetGroup":
		return m.modifyTargetGroup(params, store, identity)
	case "DescribeTargetGroupAttributes":
		return m.describeTGAttributes(params, store, identity)
	case "ModifyTargetGroupAttributes":
		return m.modifyTGAttributes(params, store, identity)
	case "CreateListener":
		return m.createListener(params, store, identity)
	case "DescribeListeners":
		return m.describeListeners(params, store, identity)
	case "DeleteListener":
		return m.deleteListener(params, store, identity)
	case "ModifyListener":
		return m.modifyListener(params, store, identity)
	case "AddTags":
		return m.addTags(params, store, identity)
	case "RemoveTags":
		return m.removeTags(params, store, identity)
	case "DescribeTags":
		return m.describeTags(params, store, identity)
	case "SetSecurityGroups":
		return nil, nil
	default:
		return nil, fmt.Errorf("ELBv2 action not implemented: %s", action)
	}
}

// --- Types ---

type LBItem struct {
	LoadBalancerArn       string        `xml:"LoadBalancerArn"`
	DNSName               string        `xml:"DNSName"`
	CanonicalHostedZoneId string        `xml:"CanonicalHostedZoneId"`
	LoadBalancerName      string        `xml:"LoadBalancerName"`
	Scheme                string        `xml:"Scheme"`
	VpcId                 string        `xml:"VpcId"`
	State                 LBState       `xml:"State"`
	Type                  string        `xml:"Type"`
	AvailabilityZones     ELBv2AZList   `xml:"AvailabilityZones"`
	SecurityGroups        ELBv2SGList   `xml:"SecurityGroups"`
}

type LBState struct {
	Code string `xml:"Code"`
}

type ELBv2AZList struct {
	Members []ELBv2AZ `xml:"member"`
}

type ELBv2AZ struct {
	ZoneName string `xml:"ZoneName"`
	SubnetId string `xml:"SubnetId"`
}

type ELBv2SGList struct {
	Members []string `xml:"member"`
}

type CreateLBResult struct {
	XMLName       xml.Name `xml:"CreateLoadBalancerResult"`
	LoadBalancers LBList   `xml:"LoadBalancers"`
}

type LBList struct {
	Members []LBItem `xml:"member"`
}

func (m *ELBv2Mapper) createLoadBalancer(params map[string]any, store *core.Store, identity *Identity) (*CreateLBResult, error) {
	name, _ := params["Name"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "Name", Message: "Name is required"}
	}
	scheme, _ := params["Scheme"].(string)
	if scheme == "" {
		scheme = "internet-facing"
	}
	lbType, _ := params["Type"].(string)
	if lbType == "" {
		lbType = "application"
	}

	// Resolve subnets - can come as []any, {"member": []any}, or {"member": {"1": ..., "2": ...}}
	var subnetURNs []string
	subnetList := memberSlice(params["Subnets"])
	for _, s := range subnetList {
		if sid, ok := s.(string); ok {
			sub, err := store.GetByProviderID("aws", sid)
			if err != nil {
				return nil, &core.InvalidParameterError{Field: "Subnets", Message: "Subnet not found: " + sid}
			}
			subnetURNs = append(subnetURNs, sub.URN)
		}
	}

	// Resolve security groups - same formats as subnets
	var sgURNs []string
	sgList := memberSlice(params["SecurityGroups"])
	for _, s := range sgList {
		if sgid, ok := s.(string); ok {
			sg, err := store.GetByProviderID("aws", sgid)
			if err != nil {
				return nil, &core.InvalidParameterError{Field: "SecurityGroups", Message: "SG not found: " + sgid}
			}
			sgURNs = append(sgURNs, sg.URN)
		}
	}

	r, err := store.Create("load-balancer", name, map[string]any{
		"Name":              name,
		"Scheme":            scheme,
		"Type":              lbType,
		"SubnetRefs":        subnetURNs,
		"SecurityGroupRefs": sgURNs,
	})
	if err != nil {
		return nil, err
	}

	// Generate ARN
	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	lbSuffix := core.GenerateID("")[1:9]
	var arnType string
	if lbType == "network" {
		arnType = "net"
	} else {
		arnType = "app"
	}
	lbARN := awsID.ELBv2ARN(fmt.Sprintf("loadbalancer/%s/%s/%s", arnType, name, lbSuffix))
	store.SetProviderID(r.URN, "aws", lbARN)
	store.SetProviderARN(r.URN, "aws", lbARN)

	// Compute AWS-style DNS name, store in ProviderMeta for API responses
	awsDNS := fmt.Sprintf("%s-%s.%s.elb.amazonaws.com", name, lbSuffix, identity.Region)
	r.ProviderMeta["aws_dns_name"] = awsDNS
	// Only set Outputs["DNSName"] if runtime didn't already set it (runtime sets localhost:PORT)
	if r.Outputs["DNSName"] == nil || r.Outputs["DNSName"] == "" {
		r.Outputs["DNSName"] = awsDNS
	}

	// Store LB attributes in ProviderMeta
	r.ProviderMeta["attributes"] = map[string]string{
		"idle_timeout.timeout_seconds":    "60",
		"routing.http2.enabled":           "true",
		"access_logs.s3.enabled":          "false",
		"access_logs.s3.bucket":           "",
		"access_logs.s3.prefix":           "",
		"deletion_protection.enabled":     "false",
	}

	return &CreateLBResult{
		LoadBalancers: LBList{Members: []LBItem{buildLBItem(r, store)}},
	}, nil
}

func buildLBItem(r *core.Resource, store *core.Store) LBItem {
	name, _ := r.Spec["Name"].(string)
	scheme, _ := r.Spec["Scheme"].(string)
	lbType, _ := r.Spec["Type"].(string)
	state, _ := r.Status["State"].(string)
	hostedZone, _ := r.Outputs["CanonicalHostedZoneID"].(string)
	dnsName, _ := r.Outputs["DNSName"].(string)

	item := LBItem{
		LoadBalancerArn:       r.ProviderARN["aws"],
		DNSName:               dnsName,
		CanonicalHostedZoneId: hostedZone,
		LoadBalancerName:      name,
		Scheme:                scheme,
		Type:                  lbType,
		State:                 LBState{Code: state},
	}

	// VPC from first subnet
	if subnetRefs, ok := r.Spec["SubnetRefs"].([]string); ok {
		for _, ref := range subnetRefs {
			if sub, err := store.Get(ref); err == nil {
				az, _ := sub.Spec["AvailabilityZone"].(string)
				item.AvailabilityZones.Members = append(item.AvailabilityZones.Members, ELBv2AZ{
					ZoneName: az,
					SubnetId: sub.ProviderID["aws"],
				})
				if item.VpcId == "" {
					if netRef, ok := sub.Spec["NetworkRef"].(string); ok {
						if net, err := store.Get(netRef); err == nil {
							item.VpcId = net.ProviderID["aws"]
						}
					}
				}
			}
		}
	}

	if sgRefs, ok := r.Spec["SecurityGroupRefs"].([]string); ok {
		for _, ref := range sgRefs {
			if sg, err := store.Get(ref); err == nil {
				item.SecurityGroups.Members = append(item.SecurityGroups.Members, sg.ProviderID["aws"])
			}
		}
	}

	return item
}

type DescribeLBsResult struct {
	XMLName       xml.Name `xml:"DescribeLoadBalancersResult"`
	LoadBalancers LBList   `xml:"LoadBalancers"`
}

func (m *ELBv2Mapper) describeLoadBalancers(params map[string]any, store *core.Store, identity *Identity) (*DescribeLBsResult, error) {
	result := &DescribeLBsResult{}
	lbs := store.List("load-balancer")

	// Parse LoadBalancerArns - can come as []any, {"member": []any}, or {"member": {"1": "...", "2": "..."}}
	arnFilter := memberSlice(params["LoadBalancerArns"])

	// Parse Names - same formats
	nameFilter := memberSlice(params["Names"])

	for _, r := range lbs {
		if arnFilter != nil {
			found := false
			for _, a := range arnFilter {
				if s, ok := a.(string); ok && s == r.ProviderARN["aws"] {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if nameFilter != nil {
			found := false
			name, _ := r.Spec["Name"].(string)
			for _, n := range nameFilter {
				if s, ok := n.(string); ok && s == name {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		result.LoadBalancers.Members = append(result.LoadBalancers.Members, buildLBItem(r, store))
	}
	return result, nil
}

func (m *ELBv2Mapper) deleteLoadBalancer(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	arn, _ := params["LoadBalancerArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}
	return nil, store.Delete(r.URN)
}

// --- LB Attributes ---

type LBAttributesResult struct {
	XMLName    xml.Name    `xml:"DescribeLoadBalancerAttributesResult"`
	Attributes ELBv2Attrs  `xml:"Attributes"`
}

type ELBv2Attrs struct {
	Members []ELBv2Attr `xml:"member"`
}

type ELBv2Attr struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (m *ELBv2Mapper) describeLBAttributes(params map[string]any, store *core.Store, identity *Identity) (*LBAttributesResult, error) {
	arn, _ := params["LoadBalancerArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}

	attrs, _ := r.ProviderMeta["attributes"].(map[string]string)
	result := &LBAttributesResult{}
	for k, v := range attrs {
		result.Attributes.Members = append(result.Attributes.Members, ELBv2Attr{Key: k, Value: v})
	}
	return result, nil
}

func (m *ELBv2Mapper) modifyLBAttributes(params map[string]any, store *core.Store, identity *Identity) (*LBAttributesResult, error) {
	arn, _ := params["LoadBalancerArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}

	attrs, _ := r.ProviderMeta["attributes"].(map[string]string)
	if attrs == nil {
		attrs = make(map[string]string)
	}

	var attrList []any
	if al, ok := params["Attributes"].([]any); ok {
		attrList = al
	} else if am, ok := params["Attributes"].(map[string]any); ok {
		if members, ok := am["member"].([]any); ok {
			attrList = members
		}
	}
	for _, a := range attrList {
		if am, ok := a.(map[string]any); ok {
			key, _ := am["Key"].(string)
			val, _ := am["Value"].(string)
			if key != "" {
				attrs[key] = val
			}
		}
	}
	r.ProviderMeta["attributes"] = attrs

	result := &LBAttributesResult{}
	for k, v := range attrs {
		result.Attributes.Members = append(result.Attributes.Members, ELBv2Attr{Key: k, Value: v})
	}
	return result, nil
}

// --- Target Group ---

type TGItem struct {
	TargetGroupArn                string `xml:"TargetGroupArn"`
	TargetGroupName               string `xml:"TargetGroupName"`
	Protocol                      string `xml:"Protocol"`
	Port                          int    `xml:"Port"`
	VpcId                         string `xml:"VpcId"`
	TargetType                    string `xml:"TargetType"`
	HealthCheckEnabled            bool   `xml:"HealthCheckEnabled"`
	HealthCheckProtocol           string `xml:"HealthCheckProtocol"`
	HealthCheckPort               string `xml:"HealthCheckPort"`
	HealthCheckPath               string `xml:"HealthCheckPath"`
	HealthCheckIntervalSeconds    int    `xml:"HealthCheckIntervalSeconds"`
	HealthCheckTimeoutSeconds     int    `xml:"HealthCheckTimeoutSeconds"`
	HealthyThresholdCount         int    `xml:"HealthyThresholdCount"`
	UnhealthyThresholdCount       int    `xml:"UnhealthyThresholdCount"`
	Matcher                       TGMatcher `xml:"Matcher"`
	LoadBalancerArns              TGLBArns  `xml:"LoadBalancerArns"`
}

type TGMatcher struct {
	HttpCode string `xml:"HttpCode"`
}

type TGLBArns struct {
	Members []string `xml:"member"`
}

type CreateTGResult struct {
	XMLName      xml.Name `xml:"CreateTargetGroupResult"`
	TargetGroups TGList   `xml:"TargetGroups"`
}

type TGList struct {
	Members []TGItem `xml:"member"`
}

func (m *ELBv2Mapper) createTargetGroup(params map[string]any, store *core.Store, identity *Identity) (*CreateTGResult, error) {
	name, _ := params["Name"].(string)
	port := toInt(params["Port"])
	protocol, _ := params["Protocol"].(string)
	vpcID, _ := params["VpcId"].(string)
	targetType, _ := params["TargetType"].(string)
	if targetType == "" {
		targetType = "ip"
	}

	network, err := store.GetByProviderID("aws", vpcID)
	if err != nil {
		return nil, &core.InvalidParameterError{Field: "VpcId", Message: "VPC not found: " + vpcID}
	}

	spec := map[string]any{
		"Name":       name,
		"Port":       port,
		"Protocol":   protocol,
		"NetworkRef": network.URN,
		"TargetType": targetType,
	}

	// Store health check params
	if v, _ := params["HealthCheckEnabled"].(string); v == "true" {
		spec["HealthCheckEnabled"] = true
	}
	if v, ok := params["HealthCheckProtocol"].(string); ok && v != "" {
		spec["HealthCheckProtocol"] = v
	}
	if v, ok := params["HealthCheckPort"].(string); ok && v != "" {
		spec["HealthCheckPort"] = v
	}
	if v, ok := params["HealthCheckPath"].(string); ok && v != "" {
		spec["HealthCheckPath"] = v
	}
	if v := toInt(params["HealthCheckIntervalSeconds"]); v > 0 {
		spec["HealthCheckIntervalSeconds"] = v
	}
	if v := toInt(params["HealthCheckTimeoutSeconds"]); v > 0 {
		spec["HealthCheckTimeoutSeconds"] = v
	}
	if v := toInt(params["HealthyThresholdCount"]); v > 0 {
		spec["HealthyThresholdCount"] = v
	}
	if v := toInt(params["UnhealthyThresholdCount"]); v > 0 {
		spec["UnhealthyThresholdCount"] = v
	}
	if v, ok := params["Matcher"].(map[string]any); ok {
		if httpCode, ok := v["HttpCode"].(string); ok {
			spec["MatcherHttpCode"] = httpCode
		}
	}

	r, err := store.Create("target-group", name, spec)
	if err != nil {
		return nil, err
	}

	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	tgSuffix := core.GenerateID("")[1:9]
	tgARN := awsID.ELBv2ARN(fmt.Sprintf("targetgroup/%s/%s", name, tgSuffix))
	store.SetProviderID(r.URN, "aws", tgARN)
	store.SetProviderARN(r.URN, "aws", tgARN)

	// Store TG attributes
	r.ProviderMeta["attributes"] = map[string]string{
		"deregistration_delay.timeout_seconds":              "300",
		"stickiness.enabled":                                 "false",
		"stickiness.type":                                    "lb_cookie",
		"stickiness.lb_cookie.duration_seconds":              "86400",
		"load_balancing.algorithm.type":                      "round_robin",
	}

	return &CreateTGResult{
		TargetGroups: TGList{Members: []TGItem{buildTGItem(r, store)}},
	}, nil
}

func buildTGItem(r *core.Resource, store *core.Store) TGItem {
	name, _ := r.Spec["Name"].(string)
	port := toInt(r.Spec["Port"])
	protocol, _ := r.Spec["Protocol"].(string)
	targetType, _ := r.Spec["TargetType"].(string)

	item := TGItem{
		TargetGroupArn:             r.ProviderARN["aws"],
		TargetGroupName:            name,
		Protocol:                   protocol,
		Port:                       port,
		TargetType:                 targetType,
		HealthCheckEnabled:         true,
		HealthCheckProtocol:        protocol,
		HealthCheckPort:            "traffic-port",
		HealthCheckPath:            "/",
		HealthCheckIntervalSeconds: 30,
		HealthCheckTimeoutSeconds:  5,
		HealthyThresholdCount:      5,
		UnhealthyThresholdCount:    2,
		Matcher:                    TGMatcher{HttpCode: "200"},
	}

	// Override with stored health check params
	if v, ok := r.Spec["HealthCheckEnabled"].(bool); ok {
		item.HealthCheckEnabled = v
	}
	if v, ok := r.Spec["HealthCheckProtocol"].(string); ok && v != "" {
		item.HealthCheckProtocol = v
	}
	if v, ok := r.Spec["HealthCheckPort"].(string); ok && v != "" {
		item.HealthCheckPort = v
	}
	if v, ok := r.Spec["HealthCheckPath"].(string); ok && v != "" {
		item.HealthCheckPath = v
	}
	if v := toInt(r.Spec["HealthCheckIntervalSeconds"]); v > 0 {
		item.HealthCheckIntervalSeconds = v
	}
	if v := toInt(r.Spec["HealthCheckTimeoutSeconds"]); v > 0 {
		item.HealthCheckTimeoutSeconds = v
	}
	if v := toInt(r.Spec["HealthyThresholdCount"]); v > 0 {
		item.HealthyThresholdCount = v
	}
	if v := toInt(r.Spec["UnhealthyThresholdCount"]); v > 0 {
		item.UnhealthyThresholdCount = v
	}
	if v, ok := r.Spec["MatcherHttpCode"].(string); ok {
		item.Matcher = TGMatcher{HttpCode: v}
	}

	if netRef, ok := r.Spec["NetworkRef"].(string); ok {
		if net, err := store.Get(netRef); err == nil {
			item.VpcId = net.ProviderID["aws"]
		}
	}

	return item
}

type DescribeTGsResult struct {
	XMLName      xml.Name `xml:"DescribeTargetGroupsResult"`
	TargetGroups TGList   `xml:"TargetGroups"`
}

func (m *ELBv2Mapper) describeTargetGroups(params map[string]any, store *core.Store, identity *Identity) (*DescribeTGsResult, error) {
	result := &DescribeTGsResult{}
	tgs := store.List("target-group")

	for _, r := range tgs {
		if arns, ok := params["TargetGroupArns"].([]any); ok {
			found := false
			for _, a := range arns {
				if s, ok := a.(string); ok && s == r.ProviderARN["aws"] {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if names, ok := params["Names"].([]any); ok {
			found := false
			name, _ := r.Spec["Name"].(string)
			for _, n := range names {
				if s, ok := n.(string); ok && s == name {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		result.TargetGroups.Members = append(result.TargetGroups.Members, buildTGItem(r, store))
	}
	return result, nil
}

func (m *ELBv2Mapper) deleteTargetGroup(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	arn, _ := params["TargetGroupArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}
	return nil, store.Delete(r.URN)
}

func (m *ELBv2Mapper) modifyTargetGroup(params map[string]any, store *core.Store, identity *Identity) (*DescribeTGsResult, error) {
	arn, _ := params["TargetGroupArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}
	// For now, just return the TG unchanged
	return &DescribeTGsResult{
		TargetGroups: TGList{Members: []TGItem{buildTGItem(r, store)}},
	}, nil
}

// --- TG Attributes ---

type TGAttributesResult struct {
	XMLName    xml.Name   `xml:"DescribeTargetGroupAttributesResult"`
	Attributes ELBv2Attrs `xml:"Attributes"`
}

func (m *ELBv2Mapper) describeTGAttributes(params map[string]any, store *core.Store, identity *Identity) (*TGAttributesResult, error) {
	arn, _ := params["TargetGroupArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}

	attrs, _ := r.ProviderMeta["attributes"].(map[string]string)
	result := &TGAttributesResult{}
	for k, v := range attrs {
		result.Attributes.Members = append(result.Attributes.Members, ELBv2Attr{Key: k, Value: v})
	}
	return result, nil
}

func (m *ELBv2Mapper) modifyTGAttributes(params map[string]any, store *core.Store, identity *Identity) (*TGAttributesResult, error) {
	arn, _ := params["TargetGroupArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}

	attrs, _ := r.ProviderMeta["attributes"].(map[string]string)
	if attrs == nil {
		attrs = make(map[string]string)
	}

	var attrList []any
	if al, ok := params["Attributes"].([]any); ok {
		attrList = al
	} else if am, ok := params["Attributes"].(map[string]any); ok {
		if members, ok := am["member"].([]any); ok {
			attrList = members
		}
	}
	for _, a := range attrList {
		if am, ok := a.(map[string]any); ok {
			key, _ := am["Key"].(string)
			val, _ := am["Value"].(string)
			if key != "" {
				attrs[key] = val
			}
		}
	}
	r.ProviderMeta["attributes"] = attrs

	result := &TGAttributesResult{}
	for k, v := range attrs {
		result.Attributes.Members = append(result.Attributes.Members, ELBv2Attr{Key: k, Value: v})
	}
	return result, nil
}

// --- Listener ---

type ListenerItem struct {
	ListenerArn     string           `xml:"ListenerArn"`
	LoadBalancerArn string           `xml:"LoadBalancerArn"`
	Port            int              `xml:"Port"`
	Protocol        string           `xml:"Protocol"`
	DefaultActions  ListenerActions  `xml:"DefaultActions"`
}

type ListenerActions struct {
	Members []ListenerAction `xml:"member"`
}

type ListenerAction struct {
	Type           string `xml:"Type"`
	TargetGroupArn string `xml:"TargetGroupArn"`
	Order          int    `xml:"Order"`
}

type CreateListenerResult struct {
	XMLName   xml.Name     `xml:"CreateListenerResult"`
	Listeners ListenerList `xml:"Listeners"`
}

type ListenerList struct {
	Members []ListenerItem `xml:"member"`
}

func (m *ELBv2Mapper) createListener(params map[string]any, store *core.Store, identity *Identity) (*CreateListenerResult, error) {
	lbARN, _ := params["LoadBalancerArn"].(string)
	port := toInt(params["Port"])
	protocol, _ := params["Protocol"].(string)

	lb, err := store.GetByProviderARN("aws", lbARN)
	if err != nil {
		return nil, err
	}

	// Parse actions — handle both direct []any and query-protocol {"member": []any}
	var actions []map[string]any
	var actionList []any
	if al, ok := params["DefaultActions"].([]any); ok {
		actionList = al
	} else if m, ok := params["DefaultActions"].(map[string]any); ok {
		if members, ok := m["member"].([]any); ok {
			actionList = members
		}
	}
	if actionList != nil {
		for _, a := range actionList {
			if am, ok := a.(map[string]any); ok {
				action := map[string]any{}
				if t, ok := am["Type"].(string); ok {
					action["Type"] = t
				}
				if tgARN, ok := am["TargetGroupArn"].(string); ok {
					// Resolve TG ARN to ref
					if tg, err := store.GetByProviderARN("aws", tgARN); err == nil {
						action["TargetGroupRef"] = tg.URN
						action["TargetGroupArn"] = tgARN
					}
				}
				actions = append(actions, action)
			}
		}
	}

	r, err := store.Create("listener", "", map[string]any{
		"LoadBalancerRef": lb.URN,
		"Port":            port,
		"Protocol":        protocol,
		"DefaultActions":  actions,
	})
	if err != nil {
		return nil, err
	}

	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	listenerSuffix := core.GenerateID("")[1:9]
	listenerARN := awsID.ELBv2ARN(fmt.Sprintf("listener/%s/%s", strings.TrimPrefix(lbARN, awsID.ELBv2ARN("")), listenerSuffix))
	store.SetProviderID(r.URN, "aws", listenerARN)
	store.SetProviderARN(r.URN, "aws", listenerARN)

	return &CreateListenerResult{
		Listeners: ListenerList{Members: []ListenerItem{buildListenerItem(r, store)}},
	}, nil
}

func buildListenerItem(r *core.Resource, store *core.Store) ListenerItem {
	port := toInt(r.Spec["Port"])
	protocol, _ := r.Spec["Protocol"].(string)

	item := ListenerItem{
		ListenerArn: r.ProviderARN["aws"],
		Port:        port,
		Protocol:    protocol,
	}

	if lbRef, ok := r.Spec["LoadBalancerRef"].(string); ok {
		if lb, err := store.Get(lbRef); err == nil {
			item.LoadBalancerArn = lb.ProviderARN["aws"]
		}
	}

	if actions, ok := r.Spec["DefaultActions"].([]map[string]any); ok {
		for i, a := range actions {
			la := ListenerAction{Order: i + 1}
			if t, ok := a["Type"].(string); ok {
				la.Type = t
			}
			if arn, ok := a["TargetGroupArn"].(string); ok {
				la.TargetGroupArn = arn
			}
			item.DefaultActions.Members = append(item.DefaultActions.Members, la)
		}
	}

	return item
}

type DescribeListenersResult struct {
	XMLName   xml.Name     `xml:"DescribeListenersResult"`
	Listeners ListenerList `xml:"Listeners"`
}

func (m *ELBv2Mapper) describeListeners(params map[string]any, store *core.Store, identity *Identity) (*DescribeListenersResult, error) {
	result := &DescribeListenersResult{}
	listeners := store.List("listener")

	for _, r := range listeners {
		if arns, ok := params["ListenerArns"].([]any); ok {
			found := false
			for _, a := range arns {
				if s, ok := a.(string); ok && s == r.ProviderARN["aws"] {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if lbARN, ok := params["LoadBalancerArn"].(string); ok && lbARN != "" {
			lbRef, _ := r.Spec["LoadBalancerRef"].(string)
			if lbRef != "" {
				if lb, err := store.Get(lbRef); err == nil {
					if lb.ProviderARN["aws"] != lbARN {
						continue
					}
				}
			}
		}
		result.Listeners.Members = append(result.Listeners.Members, buildListenerItem(r, store))
	}
	return result, nil
}

func (m *ELBv2Mapper) deleteListener(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	arn, _ := params["ListenerArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}
	return nil, store.Delete(r.URN)
}

func (m *ELBv2Mapper) modifyListener(params map[string]any, store *core.Store, identity *Identity) (*DescribeListenersResult, error) {
	arn, _ := params["ListenerArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, err
	}
	return &DescribeListenersResult{
		Listeners: ListenerList{Members: []ListenerItem{buildListenerItem(r, store)}},
	}, nil
}

// --- Tags ---

func (m *ELBv2Mapper) addTags(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	if arns, ok := params["ResourceArns"].([]any); ok {
		tags := make(map[string]string)
		if tagList, ok := params["Tags"].([]any); ok {
			for _, t := range tagList {
				if tm, ok := t.(map[string]any); ok {
					key, _ := tm["Key"].(string)
					val, _ := tm["Value"].(string)
					if key != "" {
						tags[key] = val
					}
				}
			}
		}
		for _, a := range arns {
			if arn, ok := a.(string); ok {
				if r, err := store.GetByProviderARN("aws", arn); err == nil {
					store.SetTags(r.URN, tags)
				}
			}
		}
	}
	return nil, nil
}

func (m *ELBv2Mapper) removeTags(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	if arns, ok := params["ResourceArns"].([]any); ok {
		var keys []string
		if tagKeys, ok := params["TagKeys"].([]any); ok {
			for _, k := range tagKeys {
				if s, ok := k.(string); ok {
					keys = append(keys, s)
				}
			}
		}
		for _, a := range arns {
			if arn, ok := a.(string); ok {
				if r, err := store.GetByProviderARN("aws", arn); err == nil {
					store.DeleteTags(r.URN, keys)
				}
			}
		}
	}
	return nil, nil
}

type DescribeTagsResult struct {
	XMLName         xml.Name       `xml:"DescribeTagsResult"`
	TagDescriptions TagDescList    `xml:"TagDescriptions"`
}

type TagDescList struct {
	Members []TagDescription `xml:"member"`
}

type TagDescription struct {
	ResourceArn string       `xml:"ResourceArn"`
	Tags        ELBv2TagList `xml:"Tags"`
}

type ELBv2TagList struct {
	Members []ELBv2Tag `xml:"member"`
}

type ELBv2Tag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (m *ELBv2Mapper) describeTags(params map[string]any, store *core.Store, identity *Identity) (*DescribeTagsResult, error) {
	result := &DescribeTagsResult{}

	// ResourceArns can come as []any, {"member": []any}, or {"member": {"1": ..., "2": ...}}
	arnList := memberSlice(params["ResourceArns"])

	for _, a := range arnList {
		if arn, ok := a.(string); ok {
			desc := TagDescription{ResourceArn: arn}
			if r, err := store.GetByProviderARN("aws", arn); err == nil {
				for k, v := range r.Tags {
					desc.Tags.Members = append(desc.Tags.Members, ELBv2Tag{Key: k, Value: v})
				}
			}
			result.TagDescriptions.Members = append(result.TagDescriptions.Members, desc)
		}
	}
	return result, nil
}

// memberSlice extracts values from query params that can be either:
// - []any (direct slice)
// - map[string]any with numeric keys like {"1": "val1", "2": "val2"}
func memberSlice(v any) []any {
	if slice, ok := v.([]any); ok {
		return slice
	}
	if m, ok := v.(map[string]any); ok {
		// Could be indexed map like {"1": "val", "2": "val"} or contain "member" key
		if members, ok := m["member"]; ok {
			return memberSlice(members)
		}
		// Indexed map - extract values in order
		var result []any
		for i := 1; ; i++ {
			key := fmt.Sprintf("%d", i)
			if val, ok := m[key]; ok {
				result = append(result, val)
			} else {
				break
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return nil
}
