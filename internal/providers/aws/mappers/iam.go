package mappers

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type IAMMapper struct{}

func NewIAMMapper() *IAMMapper {
	return &IAMMapper{}
}

func (m *IAMMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	switch action {
	case "GetUser":
		return m.getUser(params, identity)
	case "CreateRole":
		return m.createRole(params, store, identity)
	case "GetRole":
		return m.getRole(params, store, identity)
	case "DeleteRole":
		return m.deleteRole(params, store, identity)
	case "TagRole":
		return m.tagRole(params, store, identity)
	case "ListRoleTags":
		return m.listRoleTags(params, store, identity)
	case "ListRolePolicies":
		return m.listRolePolicies(params, store, identity)
	case "ListAttachedRolePolicies":
		return m.listAttachedRolePolicies(params, store, identity)
	case "ListInstanceProfilesForRole":
		return m.listInstanceProfilesForRole(params, store, identity)
	case "CreatePolicy":
		return m.createPolicy(params, store, identity)
	case "GetPolicy":
		return m.getPolicy(params, store, identity)
	case "DeletePolicy":
		return m.deletePolicy(params, store, identity)
	case "GetPolicyVersion":
		return m.getPolicyVersion(params, store, identity)
	case "ListPolicyVersions":
		return m.listPolicyVersions(params, store, identity)
	case "AttachRolePolicy":
		return m.attachRolePolicy(params, store, identity)
	case "DetachRolePolicy":
		return m.detachRolePolicy(params, store, identity)
	case "ListRoles":
		return m.listRoles(store, identity)
	default:
		return nil, fmt.Errorf("IAM action not implemented: %s", action)
	}
}

// --- User types ---

type GetUserResult struct {
	XMLName xml.Name `xml:"GetUserResult"`
	User    IAMUser  `xml:"User"`
}

type IAMUser struct {
	Path       string `xml:"Path"`
	UserName   string `xml:"UserName"`
	UserId     string `xml:"UserId"`
	Arn        string `xml:"Arn"`
	CreateDate string `xml:"CreateDate"`
}

func (m *IAMMapper) getUser(params map[string]any, identity *Identity) (*GetUserResult, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}
	return &GetUserResult{
		User: IAMUser{
			Path:       "/",
			UserName:   "default",
			UserId:     identity.AccountID,
			Arn:        id.IAMARN("user/default"),
			CreateDate: "2023-01-01T00:00:00Z",
		},
	}, nil
}

// --- Role types ---

type GetRoleResult struct {
	XMLName xml.Name `xml:"GetRoleResult"`
	Role    IAMRole  `xml:"Role"`
}

type IAMRole struct {
	Path                     string      `xml:"Path"`
	RoleName                 string      `xml:"RoleName"`
	RoleId                   string      `xml:"RoleId"`
	Arn                      string      `xml:"Arn"`
	CreateDate               string      `xml:"CreateDate"`
	AssumeRolePolicyDocument string      `xml:"AssumeRolePolicyDocument"`
	MaxSessionDuration       int         `xml:"MaxSessionDuration"`
	Tags                     IAMTagList  `xml:"Tags"`
}

type IAMTagList struct {
	Members []IAMTag `xml:"member"`
}

type IAMTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (m *IAMMapper) createRole(params map[string]any, store *core.Store, identity *Identity) (*GetRoleResult, error) {
	roleName, _ := params["RoleName"].(string)
	if roleName == "" {
		return nil, &core.InvalidParameterError{Field: "RoleName", Message: "RoleName is required"}
	}
	assumeDoc, _ := params["AssumeRolePolicyDocument"].(string)
	path, _ := params["Path"].(string)
	if path == "" {
		path = "/"
	}

	var tags map[string]string
	tagList := extractIAMMemberList(params, "Tags")
	if len(tagList) > 0 {
		tags = awsutil.ParseEC2Tags(tagList)
	}

	r, err := store.Create("role", roleName, map[string]any{
		"Name":                     roleName,
		"AssumeRolePolicyDocument": assumeDoc,
		"Path":                     path,
	})
	if err != nil {
		return nil, err
	}

	if len(tags) > 0 {
		store.SetTags(r.URN, tags)
	}

	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	roleARN := awsID.IAMARN("role" + path + roleName)
	store.SetProviderID(r.URN, "aws", roleName)
	store.SetProviderARN(r.URN, "aws", roleARN)

	return &GetRoleResult{Role: buildIAMRole(r, roleARN)}, nil
}

func buildIAMRole(r *core.Resource, arn string) IAMRole {
	roleName, _ := r.Spec["Name"].(string)
	path, _ := r.Spec["Path"].(string)
	assumeDoc, _ := r.Spec["AssumeRolePolicyDocument"].(string)
	maxSession, _ := r.Spec["MaxSessionDuration"].(int)
	if maxSession == 0 {
		maxSession = 3600
	}
	uniqueID, _ := r.Outputs["UniqueID"].(string)
	createDate, _ := r.Outputs["CreateDate"].(string)

	role := IAMRole{
		Path:                     path,
		RoleName:                 roleName,
		RoleId:                   uniqueID,
		Arn:                      arn,
		CreateDate:               createDate,
		AssumeRolePolicyDocument: assumeDoc,
		MaxSessionDuration:       maxSession,
	}

	for k, v := range r.Tags {
		role.Tags.Members = append(role.Tags.Members, IAMTag{Key: k, Value: v})
	}

	return role
}

func (m *IAMMapper) getRole(params map[string]any, store *core.Store, identity *Identity) (*GetRoleResult, error) {
	roleName, _ := params["RoleName"].(string)
	r, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}
	return &GetRoleResult{Role: buildIAMRole(r, r.ProviderARN["aws"])}, nil
}

func (m *IAMMapper) deleteRole(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	roleName, _ := params["RoleName"].(string)
	r, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}
	return nil, store.Delete(r.URN)
}

func (m *IAMMapper) tagRole(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	roleName, _ := params["RoleName"].(string)
	r, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}
	tagList := extractIAMMemberList(params, "Tags")
	if len(tagList) > 0 {
		tags := awsutil.ParseEC2Tags(tagList)
		store.SetTags(r.URN, tags)
	}
	return nil, nil
}

// extractIAMMemberList handles both []any and {"member": []any} formats from query protocol
func extractIAMMemberList(params map[string]any, key string) []any {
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

type ListRoleTagsResult struct {
	XMLName   xml.Name `xml:"ListRoleTagsResult"`
	Tags      IAMTagList `xml:"Tags"`
	IsTruncated bool   `xml:"IsTruncated"`
}

func (m *IAMMapper) listRoleTags(params map[string]any, store *core.Store, identity *Identity) (*ListRoleTagsResult, error) {
	roleName, _ := params["RoleName"].(string)
	r, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}
	result := &ListRoleTagsResult{}
	for k, v := range r.Tags {
		result.Tags.Members = append(result.Tags.Members, IAMTag{Key: k, Value: v})
	}
	return result, nil
}

type ListRolePoliciesResult struct {
	XMLName     xml.Name `xml:"ListRolePoliciesResult"`
	IsTruncated bool     `xml:"IsTruncated"`
}

func (m *IAMMapper) listRolePolicies(params map[string]any, store *core.Store, identity *Identity) (*ListRolePoliciesResult, error) {
	return &ListRolePoliciesResult{}, nil
}

type ListAttachedRolePoliciesResult struct {
	XMLName           xml.Name        `xml:"ListAttachedRolePoliciesResult"`
	AttachedPolicies  AttachedPolList  `xml:"AttachedPolicies"`
	IsTruncated       bool            `xml:"IsTruncated"`
}

type AttachedPolList struct {
	Members []AttachedPolicy `xml:"member"`
}

type AttachedPolicy struct {
	PolicyName string `xml:"PolicyName"`
	PolicyArn  string `xml:"PolicyArn"`
}

func (m *IAMMapper) listAttachedRolePolicies(params map[string]any, store *core.Store, identity *Identity) (*ListAttachedRolePoliciesResult, error) {
	roleName, _ := params["RoleName"].(string)
	role, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}

	result := &ListAttachedRolePoliciesResult{}

	bindings := store.List("policy-binding")
	for _, b := range bindings {
		roleRef, _ := b.Spec["RoleRef"].(string)
		if roleRef != role.URN {
			continue
		}

		ap := AttachedPolicy{}

		// Check managed policy ARN first
		if policyARN, ok := b.Spec["PolicyARN"].(string); ok && policyARN != "" {
			ap.PolicyArn = policyARN
			// Extract name from ARN
			parts := strings.Split(policyARN, "/")
			ap.PolicyName = parts[len(parts)-1]
		} else if policyRef, ok := b.Spec["PolicyRef"].(string); ok && policyRef != "" {
			if pol, err := store.Get(policyRef); err == nil {
				ap.PolicyArn = pol.ProviderARN["aws"]
				ap.PolicyName, _ = pol.Spec["Name"].(string)
			}
		}

		result.AttachedPolicies.Members = append(result.AttachedPolicies.Members, ap)
	}

	return result, nil
}

type ListInstanceProfilesForRoleResult struct {
	XMLName xml.Name `xml:"ListInstanceProfilesForRoleResult"`
	IsTruncated bool `xml:"IsTruncated"`
}

func (m *IAMMapper) listInstanceProfilesForRole(params map[string]any, store *core.Store, identity *Identity) (*ListInstanceProfilesForRoleResult, error) {
	return &ListInstanceProfilesForRoleResult{}, nil
}

// --- Policy types ---

type GetPolicyResult struct {
	XMLName xml.Name  `xml:"GetPolicyResult"`
	Policy  IAMPolicy `xml:"Policy"`
}

type IAMPolicy struct {
	PolicyName       string `xml:"PolicyName"`
	PolicyId         string `xml:"PolicyId"`
	Arn              string `xml:"Arn"`
	Path             string `xml:"Path"`
	DefaultVersionId string `xml:"DefaultVersionId"`
	AttachmentCount  int    `xml:"AttachmentCount"`
	IsAttachable     bool   `xml:"IsAttachable"`
	Description      string `xml:"Description,omitempty"`
	CreateDate       string `xml:"CreateDate"`
	UpdateDate       string `xml:"UpdateDate"`
}

func (m *IAMMapper) createPolicy(params map[string]any, store *core.Store, identity *Identity) (*GetPolicyResult, error) {
	policyName, _ := params["PolicyName"].(string)
	if policyName == "" {
		return nil, &core.InvalidParameterError{Field: "PolicyName", Message: "PolicyName is required"}
	}
	policyDoc, _ := params["PolicyDocument"].(string)
	description, _ := params["Description"].(string)
	path, _ := params["Path"].(string)
	if path == "" {
		path = "/"
	}

	r, err := store.Create("policy", policyName, map[string]any{
		"Name":           policyName,
		"Description":    description,
		"PolicyDocument": policyDoc,
		"Path":           path,
	})
	if err != nil {
		return nil, err
	}

	awsID := awsutil.NewAWSIdentity(identity.AccountID, identity.Region)
	policyARN := awsID.IAMARN("policy" + path + policyName)
	store.SetProviderID(r.URN, "aws", policyARN)
	store.SetProviderARN(r.URN, "aws", policyARN)

	return &GetPolicyResult{Policy: buildIAMPolicy(r, policyARN)}, nil
}

func buildIAMPolicy(r *core.Resource, arn string) IAMPolicy {
	name, _ := r.Spec["Name"].(string)
	path, _ := r.Spec["Path"].(string)
	description, _ := r.Spec["Description"].(string)
	versionID, _ := r.Outputs["DefaultVersionID"].(string)
	attachCount := 0
	if ac, ok := r.Outputs["AttachmentCount"].(int); ok {
		attachCount = ac
	}

	return IAMPolicy{
		PolicyName:       name,
		PolicyId:         r.ID,
		Arn:              arn,
		Path:             path,
		DefaultVersionId: versionID,
		AttachmentCount:  attachCount,
		IsAttachable:     true,
		Description:      description,
		CreateDate:       r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		UpdateDate:       r.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
}

func (m *IAMMapper) getPolicy(params map[string]any, store *core.Store, identity *Identity) (*GetPolicyResult, error) {
	policyARN, _ := params["PolicyArn"].(string)
	r, err := store.GetByProviderID("aws", policyARN)
	if err != nil {
		return nil, err
	}
	return &GetPolicyResult{Policy: buildIAMPolicy(r, policyARN)}, nil
}

func (m *IAMMapper) deletePolicy(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	policyARN, _ := params["PolicyArn"].(string)
	r, err := store.GetByProviderID("aws", policyARN)
	if err != nil {
		return nil, err
	}
	return nil, store.Delete(r.URN)
}

// --- GetPolicyVersion ---

type GetPolicyVersionResult struct {
	XMLName       xml.Name       `xml:"GetPolicyVersionResult"`
	PolicyVersion IAMPolicyVersion `xml:"PolicyVersion"`
}

type IAMPolicyVersion struct {
	Document         string `xml:"Document"`
	VersionId        string `xml:"VersionId"`
	IsDefaultVersion bool   `xml:"IsDefaultVersion"`
	CreateDate       string `xml:"CreateDate"`
}

func (m *IAMMapper) getPolicyVersion(params map[string]any, store *core.Store, identity *Identity) (*GetPolicyVersionResult, error) {
	policyARN, _ := params["PolicyArn"].(string)
	r, err := store.GetByProviderID("aws", policyARN)
	if err != nil {
		return nil, err
	}

	doc, _ := r.Spec["PolicyDocument"].(string)
	return &GetPolicyVersionResult{
		PolicyVersion: IAMPolicyVersion{
			Document:         doc,
			VersionId:        "v1",
			IsDefaultVersion: true,
			CreateDate:       r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		},
	}, nil
}

// --- ListPolicyVersions ---

type ListPolicyVersionsResult struct {
	XMLName   xml.Name          `xml:"ListPolicyVersionsResult"`
	Versions  PolicyVersionList `xml:"Versions"`
	IsTruncated bool           `xml:"IsTruncated"`
}

type PolicyVersionList struct {
	Members []IAMPolicyVersion `xml:"member"`
}

func (m *IAMMapper) listPolicyVersions(params map[string]any, store *core.Store, identity *Identity) (*ListPolicyVersionsResult, error) {
	policyARN, _ := params["PolicyArn"].(string)
	r, err := store.GetByProviderID("aws", policyARN)
	if err != nil {
		return nil, err
	}

	doc, _ := r.Spec["PolicyDocument"].(string)
	return &ListPolicyVersionsResult{
		Versions: PolicyVersionList{
			Members: []IAMPolicyVersion{{
				Document:         doc,
				VersionId:        "v1",
				IsDefaultVersion: true,
				CreateDate:       r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			}},
		},
	}, nil
}

// --- AttachRolePolicy ---

func (m *IAMMapper) attachRolePolicy(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	roleName, _ := params["RoleName"].(string)
	policyARN, _ := params["PolicyArn"].(string)

	role, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}

	spec := map[string]any{
		"RoleRef": role.URN,
	}

	// Check if managed AWS policy
	if strings.HasPrefix(policyARN, "arn:aws:iam::aws:policy/") || strings.HasPrefix(policyARN, "arn:aws:iam::aws:policy/") {
		spec["PolicyARN"] = policyARN
	} else {
		// Custom policy — resolve to ref
		pol, err := store.GetByProviderID("aws", policyARN)
		if err != nil {
			return nil, err
		}
		spec["PolicyRef"] = pol.URN
	}

	_, err = store.Create("policy-binding", "", spec)
	return nil, err
}

// --- DetachRolePolicy ---

func (m *IAMMapper) detachRolePolicy(params map[string]any, store *core.Store, identity *Identity) (any, error) {
	roleName, _ := params["RoleName"].(string)
	policyARN, _ := params["PolicyArn"].(string)

	role, err := store.GetByProviderID("aws", roleName)
	if err != nil {
		return nil, err
	}

	bindings := store.List("policy-binding")
	for _, b := range bindings {
		roleRef, _ := b.Spec["RoleRef"].(string)
		if roleRef != role.URN {
			continue
		}
		// Match by PolicyARN (managed) or PolicyRef (custom)
		if bARN, ok := b.Spec["PolicyARN"].(string); ok && bARN == policyARN {
			store.Delete(b.URN)
			return nil, nil
		}
		if polRef, ok := b.Spec["PolicyRef"].(string); ok && polRef != "" {
			if pol, err := store.Get(polRef); err == nil {
				if pol.ProviderARN["aws"] == policyARN {
					store.Delete(b.URN)
					return nil, nil
				}
			}
		}
	}

	return nil, nil
}

// --- ListRoles ---

type ListRolesResult struct {
	XMLName     xml.Name    `xml:"ListRolesResult"`
	Roles       IAMRoleList `xml:"Roles"`
	IsTruncated bool        `xml:"IsTruncated"`
}

type IAMRoleList struct {
	Members []IAMRole `xml:"member"`
}

func (m *IAMMapper) listRoles(store *core.Store, identity *Identity) (*ListRolesResult, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}
	result := &ListRolesResult{}
	for _, r := range store.List("role") {
		roleName, _ := r.Spec["Name"].(string)
		arn := id.IAMARN("role/" + roleName)
		if a, ok := r.ProviderARN["aws"]; ok {
			arn = a
		}
		assumeDoc, _ := r.Spec["AssumeRolePolicyDocument"].(string)
		role := IAMRole{
			Path:                     "/",
			RoleName:                 roleName,
			RoleId:                   r.ID,
			Arn:                      arn,
			CreateDate:               r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			AssumeRolePolicyDocument: assumeDoc,
			MaxSessionDuration:       3600,
		}
		result.Roles.Members = append(result.Roles.Members, role)
	}
	return result, nil
}
