// Package ssm serves SSM Parameter Store (JSON protocol): parameters are
// records in the store, with their history. SecureString values are kept
// as given (KMS is not modeled) and returned to any caller, as IAM is not
// enforced; WithDecryption only decides whether a SecureString is shown.
package ssm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Kind is a parameter, keyed by its name (with its leading slash, if any).
const Kind = "ssm-parameter"

// maxHistory is the number of versions AWS keeps.
const maxHistory = 100

// Version is one version of a parameter.
type Version struct {
	Version          int64   `json:"version"`
	Value            string  `json:"value"`
	Type             string  `json:"type"`
	Description      string  `json:"description,omitempty"`
	KeyID            string  `json:"keyId,omitempty"`
	DataType         string  `json:"dataType"`
	Tier             string  `json:"tier"`
	LastModifiedDate float64 `json:"lastModifiedDate"`
}

// Spec is a parameter: its versions, latest last.
type Spec struct {
	History []Version `json:"history"`
}

func (s Spec) latest() Version { return s.History[len(s.History)-1] }

var codes = aws.ErrorCodes{
	NotFound: "ParameterNotFound", NotFoundStatus: http.StatusBadRequest,
	AlreadyExists:    "ParameterAlreadyExists",
	InvalidParameter: "ValidationException",
}

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.JSONService {
	s := &service{id: id, store: st}
	return &aws.JSONService{Name: "ssm", Codes: codes, Actions: map[string]aws.Action{
		"PutParameter":           s.putParameter,
		"GetParameter":           s.getParameter,
		"GetParameters":          s.getParameters,
		"GetParametersByPath":    s.getParametersByPath,
		"DescribeParameters":     s.describeParameters,
		"DeleteParameter":        s.deleteParameter,
		"AddTagsToResource":      s.addTags,
		"RemoveTagsFromResource": s.removeTags,
		"ListTagsForResource":    s.listTags,
	}}
}

func ssmError(code, msg string) error {
	return &aws.Error{Code: code, Message: msg, Status: http.StatusBadRequest}
}

func validation(msg string) error { return ssmError("ValidationException", msg) }

// isAWSError tells an API error (a missing parameter) from a failure of
// the store.
func isAWSError(err error) bool {
	var e *aws.Error
	return errors.As(err, &e)
}

var nameRE = regexp.MustCompile(`^/?[a-zA-Z0-9_.\-/]+$`)

// normalize checks a name; a name with a slash must start with one.
func normalize(name string) (string, error) {
	if name == "" {
		return "", validation("Parameter name is required")
	}
	if len(name) > 2048 || !nameRE.MatchString(name) || strings.Contains(name, "//") ||
		(strings.Contains(name, "/") && !strings.HasPrefix(name, "/")) {
		return "", validation(fmt.Sprintf("Parameter name %q: a hierarchical name must start with /, and use only a-zA-Z0-9_.-/", name))
	}
	lower := strings.ToLower(strings.TrimPrefix(name, "/"))
	if strings.HasPrefix(lower, "aws") || strings.HasPrefix(lower, "ssm") {
		return "", validation("parameter names cannot start with aws or ssm, in any case")
	}
	return name, nil
}

// arn of a parameter: the name without its leading slash after
// "parameter/".
func (s *service) arn(name string) string {
	return s.id.ARN("ssm", "parameter/"+strings.TrimPrefix(name, "/"))
}

func (s *service) get(name string) (*store.Object, Spec, error) {
	var spec Spec
	// An ARN names a parameter too, without telling /name from name.
	if rest, ok := strings.CutPrefix(name, s.arn("")); ok {
		if name = rest; strings.Contains(rest, "/") {
			name = "/" + rest
		}
	}
	o, err := s.store.Get(Kind, name)
	if apierr.IsNotFound(err) {
		return nil, spec, ssmError("ParameterNotFound", "no parameter "+name)
	}
	if err != nil {
		return nil, spec, err
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) putParameter(ctx context.Context, p aws.Params) (any, error) {
	name, err := normalize(p.String("Name"))
	if err != nil {
		return nil, err
	}
	// The Terraform provider sends an empty AllowedPattern when none is set.
	if p.String("AllowedPattern") != "" {
		return nil, aws.NotImplemented("ssm", "PutParameter with AllowedPattern")
	}
	value := p.String("Value")
	if value == "" {
		return nil, validation("Parameter value is required")
	}
	v := Version{
		Value: value, Type: p.String("Type"), Description: p.String("Description"),
		KeyID: p.String("KeyId"), DataType: p.String("DataType"), Tier: p.String("Tier"),
		LastModifiedDate: float64(time.Now().UnixMilli()) / 1000,
	}
	if v.Tier == "" || v.Tier == "Intelligent-Tiering" {
		v.Tier = "Standard"
		if len(value) > 4096 {
			v.Tier = "Advanced"
		}
	}
	if v.Tier != "Standard" && v.Tier != "Advanced" {
		return nil, validation("Tier: Standard, Advanced or Intelligent-Tiering")
	}
	if max := map[string]int{"Standard": 4096, "Advanced": 8192}[v.Tier]; len(value) > max {
		return nil, validation(fmt.Sprintf("Parameter value is longer than %d characters, the %s tier's maximum", max, v.Tier))
	}
	if v.DataType == "" {
		v.DataType = "text"
	}
	tags := p.Tags("Tags")

	o, spec, err := s.get(name)
	if err != nil && !isAWSError(err) {
		return nil, err
	}
	if err != nil {
		switch v.Type {
		case "String", "StringList", "SecureString":
		case "":
			return nil, validation("Type is required for a new parameter")
		default:
			return nil, validation("Type: String, StringList or SecureString")
		}
		if v.Type == "SecureString" && v.KeyID == "" {
			v.KeyID = "alias/aws/ssm"
		}
		v.Version = 1
		if _, err := s.store.Create(Kind, name, "", Spec{History: []Version{v}}, tags); err != nil {
			return nil, err
		}
		return map[string]any{"Version": 1, "Tier": v.Tier}, nil
	}
	if !p.Bool("Overwrite", false) {
		return nil, ssmError("ParameterAlreadyExists", "parameter exists already: put it with Overwrite to replace it")
	}
	if len(tags) > 0 {
		return nil, validation("Tags only apply when a parameter is created, not with Overwrite: tag an existing parameter with AddTagsToResource")
	}
	prev := spec.latest()
	if v.Type == "" {
		v.Type = prev.Type
	}
	if v.Description == "" && !p.Has("Description") {
		v.Description = prev.Description
	}
	if v.Type == "SecureString" && v.KeyID == "" {
		v.KeyID = prev.KeyID
		if v.KeyID == "" {
			v.KeyID = "alias/aws/ssm"
		}
	}
	v.Version = prev.Version + 1
	spec.History = append(spec.History, v)
	if len(spec.History) > maxHistory {
		spec.History = spec.History[len(spec.History)-maxHistory:]
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	return map[string]any{"Version": v.Version, "Tier": v.Tier}, nil
}

// selector splits name:version; the name may be an ARN.
func selector(full string) (name, sel string) {
	if i := strings.LastIndex(full, ":"); i > strings.LastIndex(full, "/") && i > 0 {
		return full[:i], full[i+1:]
	}
	return full, ""
}

func (s *service) resolve(full string) (Version, string, error) {
	name, sel := selector(full)
	_, spec, err := s.get(name)
	if err != nil {
		return Version{}, name, err
	}
	if sel == "" {
		return spec.latest(), name, nil
	}
	for _, v := range spec.History {
		if fmt.Sprint(v.Version) == sel {
			return v, name, nil
		}
	}
	return Version{}, name, ssmError("ParameterVersionNotFound", fmt.Sprintf("no version %s of %s", sel, name))
}

func (s *service) parameter(name, selector string, v Version, decrypt bool) map[string]any {
	value := v.Value
	if v.Type == "SecureString" && !decrypt {
		value = "kms-encrypted:" + v.KeyID // opaque, as AWS returns ciphertext
	}
	out := map[string]any{
		"Name": name, "Type": v.Type, "Value": value, "Version": v.Version,
		"LastModifiedDate": v.LastModifiedDate, "ARN": s.arn(name), "DataType": v.DataType,
	}
	if selector != "" {
		out["Selector"] = ":" + selector
	}
	return out
}

func (s *service) getParameter(ctx context.Context, p aws.Params) (any, error) {
	full := p.String("Name")
	v, name, err := s.resolve(full)
	if err != nil {
		return nil, err
	}
	_, sel := selector(full)
	return map[string]any{"Parameter": s.parameter(name, sel, v, p.Bool("WithDecryption", false))}, nil
}

func (s *service) getParameters(ctx context.Context, p aws.Params) (any, error) {
	params, invalid := []any{}, []string{}
	for _, full := range p.Strings("Names") {
		v, name, err := s.resolve(full)
		if err != nil {
			if !isAWSError(err) {
				return nil, err
			}
			invalid = append(invalid, full)
			continue
		}
		_, sel := selector(full)
		params = append(params, s.parameter(name, sel, v, p.Bool("WithDecryption", false)))
	}
	return map[string]any{"Parameters": params, "InvalidParameters": invalid}, nil
}

func (s *service) all() ([]*store.Object, error) {
	objs, err := s.store.List(Kind)
	sort.Slice(objs, func(i, j int) bool { return objs[i].ID < objs[j].ID })
	return objs, err
}

// page applies MaxResults and NextToken (an index) to a list.
func page[T any](items []T, p aws.Params, def int) ([]T, string) {
	start := 0
	fmt.Sscan(p.String("NextToken"), &start)
	start = min(max(start, 0), len(items))
	n := p.Int("MaxResults", def)
	if n <= 0 || n > def {
		n = def
	}
	end := min(start+n, len(items))
	next := ""
	if end < len(items) {
		next = fmt.Sprint(end)
	}
	return items[start:end], next
}

func (s *service) getParametersByPath(ctx context.Context, p aws.Params) (any, error) {
	path := p.String("Path")
	if !strings.HasPrefix(path, "/") {
		return nil, validation("Path must start with /")
	}
	prefix := strings.TrimSuffix(path, "/") + "/"
	recursive := p.Bool("Recursive", false)
	objs, err := s.all()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, o := range objs {
		rest, ok := strings.CutPrefix(o.ID, prefix)
		if !ok || (!recursive && strings.Contains(rest, "/")) {
			continue
		}
		ok, err := matchFilters(o, p.List("ParameterFilters"))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var spec Spec
		o.DecodeSpec(&spec)
		out = append(out, s.parameter(o.ID, "", spec.latest(), p.Bool("WithDecryption", false)))
	}
	items, next := page(out, p, 10)
	res := map[string]any{"Parameters": items}
	if next != "" {
		res["NextToken"] = next
	}
	return res, nil
}

// matchFilters applies ParameterFilters: Name (Equals, BeginsWith), Path
// (OneLevel, Recursive) and tag:<key> (Equals; no values: has the tag).
func matchFilters(o *store.Object, filters []aws.Params) (bool, error) {
	for _, f := range filters {
		key, option := f.String("Key"), f.String("Option")
		if !slices.Contains([]string{"", "Equals", "BeginsWith", "OneLevel", "Recursive"}, option) {
			return false, aws.NotImplemented("ssm", "the parameter filter option "+option)
		}
		values := f.Strings("Values")
		ok := false
		switch {
		case key == "Name":
			for _, want := range values {
				name, want := strings.TrimPrefix(o.ID, "/"), strings.TrimPrefix(want, "/")
				ok = ok || name == want || (option == "BeginsWith" && strings.HasPrefix(name, want))
			}
		case key == "Path":
			for _, path := range values {
				rest, has := strings.CutPrefix(o.ID, strings.TrimSuffix(path, "/")+"/")
				ok = ok || (has && (option == "Recursive" || !strings.Contains(rest, "/")))
			}
		case strings.HasPrefix(key, "tag:"):
			t, has := o.Tags[strings.TrimPrefix(key, "tag:")]
			ok = has && (len(values) == 0 || slices.Contains(values, t))
		default:
			return false, aws.NotImplemented("ssm", "the parameter filter "+key)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func (s *service) describeParameters(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.all()
	if err != nil {
		return nil, err
	}
	if p.Has("Filters") {
		return nil, aws.NotImplemented("ssm", "DescribeParameters with Filters (use ParameterFilters)")
	}
	out := []any{}
	for _, o := range objs {
		ok, err := matchFilters(o, p.List("ParameterFilters"))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var spec Spec
		o.DecodeSpec(&spec)
		v := spec.latest()
		m := map[string]any{
			"Name": o.ID, "ARN": s.arn(o.ID), "Type": v.Type, "Version": v.Version, "Tier": v.Tier,
			"LastModifiedDate": v.LastModifiedDate, "DataType": v.DataType, "Policies": []any{},
		}
		if v.Description != "" {
			m["Description"] = v.Description
		}
		if v.KeyID != "" {
			m["KeyId"] = v.KeyID
		}
		out = append(out, m)
	}
	items, next := page(out, p, 50)
	res := map[string]any{"Parameters": items}
	if next != "" {
		res["NextToken"] = next
	}
	return res, nil
}

func (s *service) deleteParameter(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.get(p.String("Name"))
	if err != nil {
		return nil, err
	}
	return map[string]any{}, s.store.Remove(o.Kind, o.ID)
}

// tagged finds the parameter a tag operation names.
func (s *service) tagged(p aws.Params) (*store.Object, error) {
	if t := p.String("ResourceType"); t != "Parameter" {
		return nil, ssmError("InvalidResourceType", "Cotton Cloud tags parameters only, not "+t)
	}
	id := p.String("ResourceId")
	o, _, err := s.get(id)
	if err != nil {
		// The provider may pass the name without its slash.
		if o2, _, err2 := s.get("/" + id); err2 == nil {
			return o2, nil
		}
		return nil, ssmError("InvalidResourceId", "parameter "+id+" not found")
	}
	return o, nil
}

func (s *service) addTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.tagged(p)
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, p.Tags("Tags"), nil)
	return map[string]any{}, err
}

func (s *service) removeTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.tagged(p)
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, nil, p.Strings("TagKeys"))
	return map[string]any{}, err
}

func (s *service) listTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.tagged(p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"TagList": aws.SortedTags(o.Tags)}, nil
}
