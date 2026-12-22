// Package iam serves IAM roles and managed-policy attachments as records.
//
// Nothing is enforced: roles exist because EKS and node groups require
// their ARNs.
// Managed policy ARNs are kept as strings, never resolved.
package iam

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.QueryService {
	s := &service{id: id, store: st}
	return &aws.QueryService{
		Name:      "iam",
		Namespace: "https://iam.amazonaws.com/doc/2010-05-08/",
		Codes: aws.ErrorCodes{
			NotFound: "NoSuchEntity", NotFoundStatus: http.StatusNotFound,
			AlreadyExists: "EntityAlreadyExists", InvalidParameter: "ValidationError",
		},
		Actions: map[string]aws.Action{
			"CreateRole":                  s.createRole,
			"GetRole":                     s.getRole,
			"DeleteRole":                  s.deleteRole,
			"UpdateRole":                  s.updateRole,
			"UpdateAssumeRolePolicy":      s.updateAssumeRolePolicy,
			"TagRole":                     s.tagRole,
			"UntagRole":                   s.untagRole,
			"ListRoleTags":                s.listRoleTags,
			"ListRolePolicies":            s.listRolePolicies,
			"PutRolePolicy":               s.putRolePolicy,
			"GetRolePolicy":               s.getRolePolicy,
			"DeleteRolePolicy":            s.deleteRolePolicy,
			"ListAttachedRolePolicies":    s.listAttachedRolePolicies,
			"AttachRolePolicy":            s.attachRolePolicy,
			"DetachRolePolicy":            s.detachRolePolicy,
			"ListInstanceProfilesForRole": s.listInstanceProfilesForRole,
		},
	}
}

type role struct {
	Path                     string    `xml:"Path"`
	RoleName                 string    `xml:"RoleName"`
	RoleID                   string    `xml:"RoleId"`
	Arn                      string    `xml:"Arn"`
	CreateDate               string    `xml:"CreateDate"`
	AssumeRolePolicyDocument string    `xml:"AssumeRolePolicyDocument"`
	Description              string    `xml:"Description,omitempty"`
	MaxSessionDuration       int       `xml:"MaxSessionDuration"`
	Tags                     []aws.Tag `xml:"Tags>member,omitempty"`
	RoleLastUsed             struct{}  `xml:"RoleLastUsed"`
}

type roleResult struct {
	XMLName xml.Name `xml:"Result"`
	Role    role     `xml:"Role"`
}

// escape URL-encodes a policy document as IAM does (RFC 3986: a space is
// %20, not +).
func escape(doc string) string { return strings.ReplaceAll(url.QueryEscape(doc), "+", "%20") }

func (s *service) role(o *store.Object) role {
	var spec model.IAMRoleSpec
	o.DecodeSpec(&spec)
	return role{
		Path:     spec.Path,
		RoleName: o.ID,
		RoleID:   spec.RoleID,
		Arn:      s.id.GlobalARN("iam", "role"+spec.Path+o.ID),
		// AWS returns the trust policy URL-encoded.
		AssumeRolePolicyDocument: escape(spec.AssumeRolePolicyDocument),
		CreateDate:               spec.CreateDate,
		Description:              spec.Description,
		MaxSessionDuration:       spec.MaxSessionDuration,
		Tags:                     aws.SortedTags(o.Tags),
	}
}

func (s *service) getRoleObject(name string) (*store.Object, error) {
	o, err := s.store.Get(model.KindIAMRole, name)
	if err != nil {
		return nil, &aws.Error{Code: "NoSuchEntity", Status: http.StatusNotFound, Message: "no role " + name}
	}
	return o, nil
}

func (s *service) createRole(ctx context.Context, p aws.Params) (any, error) {
	name, err := p.Required("RoleName")
	if err != nil {
		return nil, err
	}
	doc, err := p.Required("AssumeRolePolicyDocument")
	if err != nil {
		return nil, err
	}
	if p.Has("PermissionsBoundary") {
		return nil, aws.NotImplemented("iam", "CreateRole with PermissionsBoundary")
	}
	path := p.String("Path")
	if path == "" {
		path = "/"
	}
	spec := model.IAMRoleSpec{
		Path:                     path,
		RoleID:                   aws.NewUniqueID("AROA"),
		AssumeRolePolicyDocument: doc,
		Description:              p.String("Description"),
		MaxSessionDuration:       p.Int("MaxSessionDuration", 3600),
		CreateDate:               time.Now().UTC().Format(time.RFC3339),
	}
	o, err := s.store.Create(model.KindIAMRole, name, "", spec, p.Tags("Tags"))
	if apierr.IsAlreadyExists(err) {
		return nil, &aws.Error{Code: "EntityAlreadyExists", Status: http.StatusConflict, Message: "role " + name + " exists already"}
	}
	if err != nil {
		return nil, err
	}
	if err := s.activate(o); err != nil {
		return nil, err
	}
	return &roleResult{Role: s.role(o)}, nil
}

// activate marks a new record converged: IAM objects have no reconciler.
func (s *service) activate(o *store.Object) error {
	return s.store.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
}

func (s *service) getRole(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getRoleObject(p.String("RoleName"))
	if err != nil {
		return nil, err
	}
	return &roleResult{Role: s.role(o)}, nil
}

func (s *service) deleteRole(ctx context.Context, p aws.Params) (any, error) {
	name := p.String("RoleName")
	if _, err := s.getRoleObject(name); err != nil {
		return nil, err
	}
	attached, err := s.store.ListChildren(model.KindIAMPolicyAttachment, name)
	if err != nil {
		return nil, err
	}
	if len(attached) > 0 {
		return nil, &aws.Error{Code: "DeleteConflict", Status: http.StatusConflict, Message: "detach the role's managed policies before deleting it"}
	}
	inline, err := s.store.ListChildren(model.KindIAMRolePolicy, name)
	if err != nil {
		return nil, err
	}
	if len(inline) > 0 {
		return nil, &aws.Error{Code: "DeleteConflict", Status: http.StatusConflict, Message: "delete the role's inline policies before deleting it"}
	}
	return nil, s.store.Remove(model.KindIAMRole, name)
}

func (s *service) updateSpec(name string, fn func(*model.IAMRoleSpec)) error {
	o, err := s.getRoleObject(name)
	if err != nil {
		return err
	}
	var spec model.IAMRoleSpec
	o.DecodeSpec(&spec)
	fn(&spec)
	return s.store.UpdateSpec(model.KindIAMRole, name, spec)
}

func (s *service) updateRole(ctx context.Context, p aws.Params) (any, error) {
	return nil, s.updateSpec(p.String("RoleName"), func(spec *model.IAMRoleSpec) {
		if p.Has("Description") {
			spec.Description = p.String("Description")
		}
		spec.MaxSessionDuration = p.Int("MaxSessionDuration", spec.MaxSessionDuration)
	})
}

func (s *service) updateAssumeRolePolicy(ctx context.Context, p aws.Params) (any, error) {
	doc, err := p.Required("PolicyDocument")
	if err != nil {
		return nil, err
	}
	return nil, s.updateSpec(p.String("RoleName"), func(spec *model.IAMRoleSpec) {
		spec.AssumeRolePolicyDocument = doc
	})
}

func (s *service) tagRole(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getRoleObject(p.String("RoleName"))
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, p.Tags("Tags"), nil)
	return nil, err
}

func (s *service) untagRole(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getRoleObject(p.String("RoleName"))
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, nil, p.Strings("TagKeys"))
	return nil, err
}

type listRoleTagsResult struct {
	XMLName     xml.Name  `xml:"Result"`
	Tags        []aws.Tag `xml:"Tags>member"`
	IsTruncated bool      `xml:"IsTruncated"`
}

func (s *service) listRoleTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getRoleObject(p.String("RoleName"))
	if err != nil {
		return nil, err
	}
	return &listRoleTagsResult{Tags: aws.SortedTags(o.Tags)}, nil
}

type listRolePoliciesResult struct {
	XMLName     xml.Name `xml:"Result"`
	PolicyNames []string `xml:"PolicyNames>member"`
	IsTruncated bool     `xml:"IsTruncated"`
}

type getRolePolicyResult struct {
	XMLName        xml.Name `xml:"Result"`
	RoleName       string   `xml:"RoleName"`
	PolicyName     string   `xml:"PolicyName"`
	PolicyDocument string   `xml:"PolicyDocument"`
}

// putRolePolicy records an inline policy. Its document is kept as given
// (IAM is not enforced) but must be JSON; GetRolePolicy returns it
// URL-encoded, as AWS does.
func (s *service) putRolePolicy(ctx context.Context, p aws.Params) (any, error) {
	role := p.String("RoleName")
	name, err := p.Required("PolicyName")
	if err != nil {
		return nil, err
	}
	doc, err := p.Required("PolicyDocument")
	if err != nil {
		return nil, err
	}
	if !json.Valid([]byte(doc)) {
		return nil, &aws.Error{Code: "MalformedPolicyDocument", Status: 400, Message: "Syntax errors in policy."}
	}
	if _, err := s.getRoleObject(role); err != nil {
		return nil, err
	}
	spec := model.IAMRolePolicySpec{Role: role, Name: name, Document: doc}
	id := role + "|" + name
	if _, err := s.store.Get(model.KindIAMRolePolicy, id); err == nil {
		return nil, s.store.UpdateSpec(model.KindIAMRolePolicy, id, spec)
	}
	o, err := s.store.Create(model.KindIAMRolePolicy, id, role, spec, nil)
	if err != nil {
		return nil, err
	}
	return nil, s.activate(o)
}

func (s *service) rolePolicy(p aws.Params) (*store.Object, model.IAMRolePolicySpec, error) {
	var spec model.IAMRolePolicySpec
	role, name := p.String("RoleName"), p.String("PolicyName")
	if _, err := s.getRoleObject(role); err != nil {
		return nil, spec, err
	}
	o, err := s.store.Get(model.KindIAMRolePolicy, role+"|"+name)
	if err != nil {
		return nil, spec, &aws.Error{Code: "NoSuchEntity", Status: http.StatusNotFound,
			Message: "no role policy " + name}
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) getRolePolicy(ctx context.Context, p aws.Params) (any, error) {
	_, spec, err := s.rolePolicy(p)
	if err != nil {
		return nil, err
	}
	return &getRolePolicyResult{RoleName: spec.Role, PolicyName: spec.Name, PolicyDocument: escape(spec.Document)}, nil
}

func (s *service) deleteRolePolicy(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.rolePolicy(p)
	if err != nil {
		return nil, err
	}
	return nil, s.store.Remove(o.Kind, o.ID)
}

// listRolePolicies lists a role's inline policies.
func (s *service) listRolePolicies(ctx context.Context, p aws.Params) (any, error) {
	name := p.String("RoleName")
	if _, err := s.getRoleObject(name); err != nil {
		return nil, err
	}
	objs, err := s.store.ListChildren(model.KindIAMRolePolicy, name)
	if err != nil {
		return nil, err
	}
	res := &listRolePoliciesResult{}
	for _, o := range objs {
		var spec model.IAMRolePolicySpec
		o.DecodeSpec(&spec)
		res.PolicyNames = append(res.PolicyNames, spec.Name)
	}
	sort.Strings(res.PolicyNames)
	return res, nil
}

type attachedPolicy struct {
	PolicyName string `xml:"PolicyName"`
	PolicyArn  string `xml:"PolicyArn"`
}

type listAttachedRolePoliciesResult struct {
	XMLName          xml.Name         `xml:"Result"`
	AttachedPolicies []attachedPolicy `xml:"AttachedPolicies>member"`
	IsTruncated      bool             `xml:"IsTruncated"`
}

func attachmentID(role, policyARN string) string { return role + "|" + policyARN }

func (s *service) listAttachedRolePolicies(ctx context.Context, p aws.Params) (any, error) {
	name := p.String("RoleName")
	if _, err := s.getRoleObject(name); err != nil {
		return nil, err
	}
	objs, err := s.store.ListChildren(model.KindIAMPolicyAttachment, name)
	if err != nil {
		return nil, err
	}
	if prefix := p.String("PathPrefix"); prefix != "" && prefix != "/" {
		return nil, aws.NotImplemented("iam", "ListAttachedRolePolicies with PathPrefix")
	}
	res := &listAttachedRolePoliciesResult{AttachedPolicies: []attachedPolicy{}}
	for _, o := range objs {
		var spec model.IAMPolicyAttachmentSpec
		o.DecodeSpec(&spec)
		// arn:aws:iam::aws:policy/<path><name>
		resource := spec.PolicyARN[strings.Index(spec.PolicyARN, ":policy")+len(":policy"):]
		res.AttachedPolicies = append(res.AttachedPolicies, attachedPolicy{
			PolicyName: resource[strings.LastIndex(resource, "/")+1:],
			PolicyArn:  spec.PolicyARN,
		})
	}
	return res, nil
}

func (s *service) attachRolePolicy(ctx context.Context, p aws.Params) (any, error) {
	name := p.String("RoleName")
	arn, err := p.Required("PolicyArn")
	if err != nil {
		return nil, err
	}
	if _, err := s.getRoleObject(name); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(arn, "arn:") || !strings.Contains(arn, ":policy/") {
		return nil, &aws.Error{Code: "InvalidInput", Status: 400, Message: "ARN " + arn + " is not valid."}
	}
	id := attachmentID(name, arn)
	if _, err := s.store.Get(model.KindIAMPolicyAttachment, id); err == nil {
		return nil, nil // attaching twice is a no-op, as on AWS
	}
	o, err := s.store.Create(model.KindIAMPolicyAttachment, id, name, model.IAMPolicyAttachmentSpec{Role: name, PolicyARN: arn}, nil)
	if err != nil {
		return nil, err
	}
	return nil, s.activate(o)
}

func (s *service) detachRolePolicy(ctx context.Context, p aws.Params) (any, error) {
	name := p.String("RoleName")
	arn := p.String("PolicyArn")
	id := attachmentID(name, arn)
	if _, err := s.store.Get(model.KindIAMPolicyAttachment, id); err != nil {
		return nil, &aws.Error{Code: "NoSuchEntity", Status: http.StatusNotFound, Message: "no policy " + arn}
	}
	return nil, s.store.Remove(model.KindIAMPolicyAttachment, id)
}

type listInstanceProfilesResult struct {
	XMLName          xml.Name `xml:"Result"`
	InstanceProfiles struct{} `xml:"InstanceProfiles"`
	IsTruncated      bool     `xml:"IsTruncated"`
}

// Instance profiles are not implemented; a role never has any.
func (s *service) listInstanceProfilesForRole(ctx context.Context, p aws.Params) (any, error) {
	if _, err := s.getRoleObject(p.String("RoleName")); err != nil {
		return nil, err
	}
	return &listInstanceProfilesResult{}, nil
}
