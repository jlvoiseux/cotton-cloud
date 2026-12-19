package ec2

import (
	"context"
	"encoding/xml"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
)

// A security group record keeps its rules one source each, as
// DescribeSecurityGroupRules lists them; DescribeSecurityGroups folds them
// back into IP permissions.
type sgSpec struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	VPCID       string   `json:"vpcId"`
	Rules       []sgRule `json:"rules"`
}

type sgRule struct {
	ID       string `json:"id"`
	Egress   bool   `json:"egress"`
	Protocol string `json:"protocol"`
	FromPort int    `json:"fromPort"`
	ToPort   int    `json:"toPort"`
	// One source (or destination).
	CidrIPv4     string            `json:"cidrIpv4,omitempty"`
	CidrIPv6     string            `json:"cidrIpv6,omitempty"`
	PrefixListID string            `json:"prefixListId,omitempty"`
	GroupID      string            `json:"groupId,omitempty"`
	UserID       string            `json:"userId,omitempty"`
	Description  string            `json:"description,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
}

// same reports whether two rules allow the same traffic (descriptions and
// ids aside), which AWS refuses to hold twice.
func (r sgRule) same(o sgRule) bool {
	return r.Egress == o.Egress && r.Protocol == o.Protocol && r.FromPort == o.FromPort && r.ToPort == o.ToPort &&
		r.CidrIPv4 == o.CidrIPv4 && r.CidrIPv6 == o.CidrIPv6 && r.PrefixListID == o.PrefixListID && r.GroupID == o.GroupID
}

// normalizeProtocol spells a protocol as AWS reports it.
func normalizeProtocol(p string) string {
	switch strings.ToLower(p) {
	case "-1", "all":
		return "-1"
	case "6", "tcp":
		return "tcp"
	case "17", "udp":
		return "udp"
	case "1", "icmp":
		return "icmp"
	case "58", "icmpv6":
		return "icmpv6"
	}
	return strings.ToLower(p)
}

func (r *sgRule) setPorts(protocol string, from, to int) {
	r.Protocol = normalizeProtocol(protocol)
	r.FromPort, r.ToPort = from, to
	if r.Protocol == "-1" {
		r.FromPort, r.ToPort = -1, -1
	}
}

// --- wire shapes ---

type securityGroupItem struct {
	OwnerID             string    `xml:"ownerId"`
	GroupID             string    `xml:"groupId"`
	GroupName           string    `xml:"groupName"`
	GroupDescription    string    `xml:"groupDescription"`
	VpcID               string    `xml:"vpcId"`
	SecurityGroupArn    string    `xml:"securityGroupArn"`
	IPPermissions       ipPermSet `xml:"ipPermissions"`
	IPPermissionsEgress ipPermSet `xml:"ipPermissionsEgress"`
	TagSet              tagSet    `xml:"tagSet"`
}

type ipPermSet struct {
	Items []ipPerm `xml:"item"`
}

type ipPerm struct {
	IPProtocol string `xml:"ipProtocol"`
	FromPort   *int   `xml:"fromPort,omitempty"`
	ToPort     *int   `xml:"toPort,omitempty"`
	Groups     struct {
		Items []groupPair `xml:"item"`
	} `xml:"groups"`
	IPRanges struct {
		Items []ipRange `xml:"item"`
	} `xml:"ipRanges"`
	IPv6Ranges struct {
		Items []ipv6Range `xml:"item"`
	} `xml:"ipv6Ranges"`
	PrefixListIDs struct {
		Items []prefixListID `xml:"item"`
	} `xml:"prefixListIds"`
}

type groupPair struct {
	UserID      string `xml:"userId"`
	GroupID     string `xml:"groupId"`
	Description string `xml:"description,omitempty"`
}

type ipRange struct {
	CidrIP      string `xml:"cidrIp"`
	Description string `xml:"description,omitempty"`
}

type ipv6Range struct {
	CidrIPv6    string `xml:"cidrIpv6"`
	Description string `xml:"description,omitempty"`
}

type prefixListID struct {
	PrefixListID string `xml:"prefixListId"`
	Description  string `xml:"description,omitempty"`
}

type sgRuleItem struct {
	SecurityGroupRuleID  string `xml:"securityGroupRuleId"`
	SecurityGroupRuleArn string `xml:"securityGroupRuleArn"`
	GroupID              string `xml:"groupId"`
	GroupOwnerID         string `xml:"groupOwnerId"`
	IsEgress             bool   `xml:"isEgress"`
	IPProtocol           string `xml:"ipProtocol"`
	FromPort             int    `xml:"fromPort"`
	ToPort               int    `xml:"toPort"`
	CidrIPv4             string `xml:"cidrIpv4,omitempty"`
	CidrIPv6             string `xml:"cidrIpv6,omitempty"`
	PrefixListID         string `xml:"prefixListId,omitempty"`
	ReferencedGroupInfo  *struct {
		GroupID string `xml:"groupId"`
		UserID  string `xml:"userId"`
	} `xml:"referencedGroupInfo,omitempty"`
	Description string `xml:"description,omitempty"`
	TagSet      tagSet `xml:"tagSet"`
}

type sgRuleSet struct {
	Items []sgRuleItem `xml:"item"`
}

// --- the groups: records and the synthesized defaults ---

type group struct {
	id     string
	spec   sgSpec
	tags   map[string]string
	record bool // false for a VPC's synthesized default group
}

// defaultGroup allows all traffic from itself and all egress, as AWS
// creates it.
func (s *service) defaultGroup(vpcID string) group {
	id := "sg-" + suffix(vpcID)
	return group{id: id, tags: map[string]string{}, spec: sgSpec{
		Name: "default", Description: "default VPC security group", VPCID: vpcID,
		Rules: []sgRule{
			{ID: "sgr-" + suffix(vpcID) + "1", Protocol: "-1", FromPort: -1, ToPort: -1, GroupID: id, UserID: s.id.AccountID},
			{ID: "sgr-" + suffix(vpcID) + "2", Egress: true, Protocol: "-1", FromPort: -1, ToPort: -1, CidrIPv4: "0.0.0.0/0"},
		},
	}}
}

func (s *service) groups() ([]group, error) {
	vpcs, err := s.liveVPCs()
	if err != nil {
		return nil, err
	}
	var out []group
	for _, vpc := range vpcs {
		out = append(out, s.defaultGroup(vpc.ID))
	}
	objs, err := s.store.List(KindSecurityGroup)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		var spec sgSpec
		o.DecodeSpec(&spec)
		out = append(out, group{id: o.ID, spec: spec, tags: o.Tags, record: true})
	}
	return out, nil
}

func (s *service) group(id string) (group, error) {
	all, err := s.groups()
	if err != nil {
		return group{}, err
	}
	for _, g := range all {
		if g.id == id {
			return g, nil
		}
	}
	return group{}, notFound("InvalidGroup.NotFound", id)
}

// recordGroup returns a group that can change: a record. The synthesized
// defaults cannot.
func (s *service) recordGroup(p aws.Params) (group, error) {
	id := p.String("GroupId")
	if id == "" {
		name := p.String("GroupName")
		if name == "" {
			return group{}, clientError("MissingParameter", "The request must contain the parameter groupId")
		}
		all, err := s.groups()
		if err != nil {
			return group{}, err
		}
		for _, g := range all {
			if g.spec.Name == name {
				id = g.id
				break
			}
		}
		if id == "" {
			return group{}, notFound("InvalidGroup.NotFound", name)
		}
	}
	g, err := s.group(id)
	if err != nil {
		return g, err
	}
	if !g.record {
		return g, clientError("InvalidParameterValue", "cotton cloud does not change the default security group "+id)
	}
	return g, nil
}

func (s *service) saveGroup(g group) error { return s.updateRecord(KindSecurityGroup, g.id, g.spec) }

func (s *service) groupItem(g group) securityGroupItem {
	item := securityGroupItem{
		OwnerID:          s.id.AccountID,
		GroupID:          g.id,
		GroupName:        g.spec.Name,
		GroupDescription: g.spec.Description,
		VpcID:            g.spec.VPCID,
		SecurityGroupArn: s.id.ARN("ec2", "security-group/"+g.id),
		TagSet:           toTagSet(g.tags),
	}
	item.IPPermissions.Items = s.permissions(g.spec.Rules, false)
	item.IPPermissionsEgress.Items = s.permissions(g.spec.Rules, true)
	return item
}

// permissions folds rules into IP permissions, one per protocol and port
// range, in rule order.
func (s *service) permissions(rules []sgRule, egress bool) []ipPerm {
	var out []ipPerm
	index := map[string]int{}
	for _, r := range rules {
		if r.Egress != egress {
			continue
		}
		key := fmt.Sprintf("%s/%d/%d", r.Protocol, r.FromPort, r.ToPort)
		i, ok := index[key]
		if !ok {
			perm := ipPerm{IPProtocol: r.Protocol}
			if r.Protocol != "-1" {
				from, to := r.FromPort, r.ToPort
				perm.FromPort, perm.ToPort = &from, &to
			}
			out = append(out, perm)
			i = len(out) - 1
			index[key] = i
		}
		perm := &out[i]
		switch {
		case r.CidrIPv4 != "":
			perm.IPRanges.Items = append(perm.IPRanges.Items, ipRange{r.CidrIPv4, r.Description})
		case r.CidrIPv6 != "":
			perm.IPv6Ranges.Items = append(perm.IPv6Ranges.Items, ipv6Range{r.CidrIPv6, r.Description})
		case r.PrefixListID != "":
			perm.PrefixListIDs.Items = append(perm.PrefixListIDs.Items, prefixListID{r.PrefixListID, r.Description})
		case r.GroupID != "":
			user := r.UserID
			if user == "" {
				user = s.id.AccountID
			}
			perm.Groups.Items = append(perm.Groups.Items, groupPair{user, r.GroupID, r.Description})
		}
	}
	return out
}

func (s *service) ruleItem(g group, r sgRule) sgRuleItem {
	item := sgRuleItem{
		SecurityGroupRuleID:  r.ID,
		SecurityGroupRuleArn: s.id.ARN("ec2", "security-group-rule/"+r.ID),
		GroupID:              g.id,
		GroupOwnerID:         s.id.AccountID,
		IsEgress:             r.Egress,
		IPProtocol:           r.Protocol,
		FromPort:             r.FromPort,
		ToPort:               r.ToPort,
		CidrIPv4:             r.CidrIPv4,
		CidrIPv6:             r.CidrIPv6,
		PrefixListID:         r.PrefixListID,
		Description:          r.Description,
		TagSet:               toTagSet(r.Tags),
	}
	if r.GroupID != "" {
		user := r.UserID
		if user == "" {
			user = s.id.AccountID
		}
		item.ReferencedGroupInfo = &struct {
			GroupID string `xml:"groupId"`
			UserID  string `xml:"userId"`
		}{r.GroupID, user}
	}
	return item
}

// parsePermissions reads IpPermissions.N into rules, one per source.
func (s *service) parsePermissions(p aws.Params, egress bool) ([]sgRule, error) {
	var out []sgRule
	for _, perm := range p.List("IpPermissions") {
		protocol := perm.String("IpProtocol")
		if protocol == "" {
			return nil, clientError("MissingParameter", "IpProtocol is required")
		}
		base := sgRule{Egress: egress}
		base.setPorts(protocol, perm.Int("FromPort", -1), perm.Int("ToPort", -1))
		if (base.Protocol == "tcp" || base.Protocol == "udp") && (base.FromPort < 0 || base.ToPort < base.FromPort || base.ToPort > 65535) {
			return nil, clientError("InvalidParameterValue", "Invalid port range for protocol "+base.Protocol)
		}
		n := len(out)
		for _, r := range perm.List("IpRanges") {
			rule := base
			rule.CidrIPv4, rule.Description = r.String("CidrIp"), r.String("Description")
			out = append(out, rule)
		}
		for _, r := range perm.List("Ipv6Ranges") {
			rule := base
			rule.CidrIPv6, rule.Description = r.String("CidrIpv6"), r.String("Description")
			out = append(out, rule)
		}
		for _, r := range perm.List("PrefixListIds") {
			rule := base
			rule.PrefixListID, rule.Description = r.String("PrefixListId"), r.String("Description")
			out = append(out, rule)
		}
		for _, r := range perm.List("Groups") {
			rule := base
			rule.GroupID, rule.UserID, rule.Description = r.String("GroupId"), r.String("UserId"), r.String("Description")
			if rule.GroupID == "" {
				return nil, clientError("InvalidParameterValue", "a referenced group needs its GroupId in a VPC")
			}
			if _, err := s.group(rule.GroupID); err != nil {
				return nil, err
			}
			out = append(out, rule)
		}
		if len(out) == n {
			return nil, clientError("InvalidParameterValue", "an IP permission needs a source or destination")
		}
	}
	// The flat form: CidrIp, IpProtocol, FromPort, ToPort.
	if len(out) == 0 && p.Has("IpProtocol") {
		rule := sgRule{Egress: egress, CidrIPv4: p.String("CidrIp")}
		rule.setPorts(p.String("IpProtocol"), p.Int("FromPort", -1), p.Int("ToPort", -1))
		if src := p.String("SourceSecurityGroupId"); src != "" {
			rule.GroupID = src
		}
		out = append(out, rule)
	}
	if len(out) == 0 {
		return nil, clientError("MissingParameter", "The request must contain the parameter ipPermissions")
	}
	return out, nil
}

// --- operations ---

type createSecurityGroupResult struct {
	XMLName          xml.Name `xml:"CreateSecurityGroupResponse"`
	Return           bool     `xml:"return"`
	GroupID          string   `xml:"groupId"`
	SecurityGroupArn string   `xml:"securityGroupArn"`
	TagSet           tagSet   `xml:"tagSet"`
}

func (s *service) createSecurityGroup(ctx context.Context, p aws.Params) (any, error) {
	name, err := p.Required("GroupName")
	if err != nil {
		return nil, err
	}
	desc, err := p.Required("GroupDescription")
	if err != nil {
		return nil, err
	}
	vpcID, err := p.Required("VpcId")
	if err != nil {
		return nil, clientError("VPCIdNotSpecified", "No default VPC for this user")
	}
	if _, err := s.liveVPC(vpcID); err != nil {
		return nil, err
	}
	if strings.EqualFold(name, "default") {
		return nil, clientError("InvalidGroup.Reserved", "The security group 'default' is reserved")
	}
	if strings.HasPrefix(name, "sg-") {
		return nil, clientError("InvalidParameterValue", "Group names may not be in the format sg-*")
	}
	siblings, err := s.store.ListChildren(KindSecurityGroup, vpcID)
	if err != nil {
		return nil, err
	}
	for _, o := range siblings {
		var other sgSpec
		o.DecodeSpec(&other)
		if other.Name == name {
			return nil, clientError("InvalidGroup.Duplicate", "The security group '"+name+"' already exists for VPC '"+vpcID+"'")
		}
	}
	id := aws.NewID("sg")
	// A new group allows all egress, as on AWS.
	spec := sgSpec{Name: name, Description: desc, VPCID: vpcID,
		Rules: []sgRule{{ID: aws.NewID("sgr"), Egress: true, Protocol: "-1", FromPort: -1, ToPort: -1, CidrIPv4: "0.0.0.0/0"}}}
	tags := p.EC2TagSpecifications("security-group")
	if _, err := s.createRecord(KindSecurityGroup, id, vpcID, spec, tags); err != nil {
		return nil, err
	}
	return &createSecurityGroupResult{Return: true, GroupID: id, SecurityGroupArn: s.id.ARN("ec2", "security-group/"+id), TagSet: toTagSet(tags)}, nil
}

type describeSecurityGroupsResult struct {
	XMLName xml.Name            `xml:"securityGroupInfo"`
	Items   []securityGroupItem `xml:"item"`
}

func (s *service) describeSecurityGroups(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("GroupId")
	names := p.Strings("GroupName")
	all, err := s.groups()
	if err != nil {
		return nil, err
	}
	res := &describeSecurityGroupsResult{}
	found := map[string]bool{}
	for _, g := range all {
		if (len(ids) > 0 && !slices.Contains(ids, g.id)) || (len(names) > 0 && !slices.Contains(names, g.spec.Name)) {
			continue
		}
		match, err := aws.Match(p.Filters(), map[string][]string{
			"group-id":    {g.id},
			"group-name":  {g.spec.Name},
			"description": {g.spec.Description},
			"vpc-id":      {g.spec.VPCID},
			"owner-id":    {s.id.AccountID},
		}, g.tags)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, s.groupItem(g))
			found[g.id] = true
		}
	}
	for _, id := range ids {
		if !found[id] {
			return nil, notFound("InvalidGroup.NotFound", id)
		}
	}
	return res, nil
}

func (s *service) deleteSecurityGroup(ctx context.Context, p aws.Params) (any, error) {
	id := p.String("GroupId")
	if id == "" {
		g, err := s.recordGroup(p)
		if err != nil {
			return nil, err
		}
		id = g.id
	}
	g, err := s.group(id)
	if err != nil {
		return nil, err
	}
	if !g.record {
		return nil, clientError("CannotDelete", "the specified group: \""+id+"\" name: \"default\" cannot be deleted by a user")
	}
	all, err := s.groups()
	if err != nil {
		return nil, err
	}
	for _, other := range all {
		if other.id == id {
			continue
		}
		for _, r := range other.spec.Rules {
			if r.GroupID == id {
				return nil, dependency("resource " + id + " has a dependent object")
			}
		}
	}
	return ok(), s.store.Remove(KindSecurityGroup, id)
}

type authorizeResult struct {
	XMLName xml.Name
	Return  bool      `xml:"return"`
	Rules   sgRuleSet `xml:"securityGroupRuleSet"`
}

func (s *service) authorizeIngress(ctx context.Context, p aws.Params) (any, error) {
	return s.authorize(p, false, "AuthorizeSecurityGroupIngress")
}

func (s *service) authorizeEgress(ctx context.Context, p aws.Params) (any, error) {
	return s.authorize(p, true, "AuthorizeSecurityGroupEgress")
}

func (s *service) authorize(p aws.Params, egress bool, action string) (any, error) {
	g, err := s.recordGroup(p)
	if err != nil {
		return nil, err
	}
	rules, err := s.parsePermissions(p, egress)
	if err != nil {
		return nil, err
	}
	tags := p.EC2TagSpecifications("security-group-rule")
	res := &authorizeResult{XMLName: xml.Name{Local: action + "Response"}, Return: true}
	for _, r := range rules {
		for _, have := range g.spec.Rules {
			if have.same(r) {
				return nil, clientError("InvalidPermission.Duplicate", "the specified rule already exists ("+have.ID+")")
			}
		}
		r.ID = aws.NewID("sgr")
		if len(tags) > 0 {
			r.Tags = tags
		}
		g.spec.Rules = append(g.spec.Rules, r)
		res.Rules.Items = append(res.Rules.Items, s.ruleItem(g, r))
	}
	return res, s.saveGroup(g)
}

func (s *service) revokeIngress(ctx context.Context, p aws.Params) (any, error) {
	return s.revoke(p, false)
}

func (s *service) revokeEgress(ctx context.Context, p aws.Params) (any, error) {
	return s.revoke(p, true)
}

func (s *service) revoke(p aws.Params, egress bool) (any, error) {
	g, err := s.recordGroup(p)
	if err != nil {
		return nil, err
	}
	if ids := p.Strings("SecurityGroupRuleId"); len(ids) > 0 {
		for _, id := range ids {
			i := slices.IndexFunc(g.spec.Rules, func(r sgRule) bool { return r.ID == id && r.Egress == egress })
			if i < 0 {
				return nil, notFound("InvalidSecurityGroupRuleId.NotFound", id)
			}
			g.spec.Rules = slices.Delete(g.spec.Rules, i, i+1)
		}
		return ok(), s.saveGroup(g)
	}
	rules, err := s.parsePermissions(p, egress)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		i := slices.IndexFunc(g.spec.Rules, r.same)
		if i < 0 {
			return nil, clientError("InvalidPermission.NotFound", "The specified rule does not exist in this security group.")
		}
		g.spec.Rules = slices.Delete(g.spec.Rules, i, i+1)
	}
	return ok(), s.saveGroup(g)
}

func (s *service) updateDescriptionsIngress(ctx context.Context, p aws.Params) (any, error) {
	return s.updateDescriptions(p, false)
}

func (s *service) updateDescriptionsEgress(ctx context.Context, p aws.Params) (any, error) {
	return s.updateDescriptions(p, true)
}

func (s *service) updateDescriptions(p aws.Params, egress bool) (any, error) {
	g, err := s.recordGroup(p)
	if err != nil {
		return nil, err
	}
	rules, err := s.parsePermissions(p, egress)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		i := slices.IndexFunc(g.spec.Rules, r.same)
		if i < 0 {
			return nil, clientError("InvalidPermission.NotFound", "The specified rule does not exist in this security group.")
		}
		g.spec.Rules[i].Description = r.Description
	}
	return ok(), s.saveGroup(g)
}

func (s *service) modifySecurityGroupRules(ctx context.Context, p aws.Params) (any, error) {
	g, err := s.recordGroup(p)
	if err != nil {
		return nil, err
	}
	for _, m := range p.List("SecurityGroupRule") {
		id := m.String("SecurityGroupRuleId")
		i := slices.IndexFunc(g.spec.Rules, func(r sgRule) bool { return r.ID == id })
		if i < 0 {
			return nil, notFound("InvalidSecurityGroupRuleId.NotFound", id)
		}
		req := m.Map("SecurityGroupRule")
		old := g.spec.Rules[i]
		r := sgRule{ID: old.ID, Egress: old.Egress, Tags: old.Tags, Description: req.String("Description"),
			CidrIPv4: req.String("CidrIpv4"), CidrIPv6: req.String("CidrIpv6"), PrefixListID: req.String("PrefixListId"),
			GroupID: req.String("ReferencedGroupId")}
		r.setPorts(req.String("IpProtocol"), req.Int("FromPort", -1), req.Int("ToPort", -1))
		g.spec.Rules[i] = r
	}
	return ok(), s.saveGroup(g)
}

type describeSecurityGroupRulesResult struct {
	XMLName xml.Name  `xml:"DescribeSecurityGroupRulesResponse"`
	Rules   sgRuleSet `xml:"securityGroupRuleSet"`
}

func (s *service) describeSecurityGroupRules(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("SecurityGroupRuleId")
	all, err := s.groups()
	if err != nil {
		return nil, err
	}
	res := &describeSecurityGroupRulesResult{}
	found := map[string]bool{}
	for _, g := range all {
		for _, r := range g.spec.Rules {
			if len(ids) > 0 && !slices.Contains(ids, r.ID) {
				continue
			}
			match, err := aws.Match(p.Filters(), map[string][]string{
				"group-id":               {g.id},
				"security-group-rule-id": {r.ID},
				"is-egress":              {strconv.FormatBool(r.Egress)},
			}, r.Tags)
			if err != nil {
				return nil, err
			}
			if match {
				res.Rules.Items = append(res.Rules.Items, s.ruleItem(g, r))
				found[r.ID] = true
			}
		}
	}
	for _, id := range ids {
		if !found[id] {
			return nil, notFound("InvalidSecurityGroupRuleId.NotFound", id)
		}
	}
	return res, nil
}

// setRuleTags finds the group holding a rule, for CreateTags and DeleteTags.
func (s *service) setRuleTags(id string, change func(map[string]string)) error {
	objs, err := s.store.List(KindSecurityGroup)
	if err != nil {
		return err
	}
	for _, o := range objs {
		var spec sgSpec
		o.DecodeSpec(&spec)
		for i, r := range spec.Rules {
			if r.ID != id {
				continue
			}
			if spec.Rules[i].Tags == nil {
				spec.Rules[i].Tags = map[string]string{}
			}
			change(spec.Rules[i].Tags)
			return s.updateRecord(KindSecurityGroup, o.ID, spec)
		}
	}
	return notFound("InvalidSecurityGroupRuleId.NotFound", id)
}
