// Package ssm serves SSM Parameter Store (JSON protocol): parameters are
// records in the store, with their history. SecureString values are kept
// as given (KMS is not modeled) and returned to any caller, as IAM is not
// enforced; WithDecryption only decides whether a SecureString is shown.
package ssm

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Kind is a parameter, keyed by its name (with its leading slash, if any).
const Kind = "ssm-parameter"

// maxHistory is the number of versions AWS keeps.
const maxHistory = 100

// Version is one version of a parameter.
type Version struct {
	Version          int64    `json:"version"`
	Value            string   `json:"value"`
	Type             string   `json:"type"`
	Description      string   `json:"description,omitempty"`
	KeyID            string   `json:"keyId,omitempty"`
	AllowedPattern   string   `json:"allowedPattern,omitempty"`
	DataType         string   `json:"dataType"`
	Tier             string   `json:"tier"`
	Labels           []string `json:"labels,omitempty"`
	LastModifiedDate float64  `json:"lastModifiedDate"`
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
		"GetParameterHistory":    s.getParameterHistory,
		"DescribeParameters":     s.describeParameters,
		"DeleteParameter":        s.deleteParameter,
		"DeleteParameters":       s.deleteParameters,
		"AddTagsToResource":      s.addTags,
		"RemoveTagsFromResource": s.removeTags,
		"ListTagsForResource":    s.listTags,
		"LabelParameterVersion":  s.labelParameterVersion,
	}}
}

func ssmError(code, msg string) error {
	return &aws.Error{Code: code, Message: msg, Status: http.StatusBadRequest}
}

func validation(msg string) error { return ssmError("ValidationException", msg) }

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
		return "", validation("Parameter name: can't be prefixed with \"aws\" or \"ssm\" (case-insensitive).")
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
	o, err := s.store.Get(Kind, name)
	if err != nil {
		return nil, spec, ssmError("ParameterNotFound", "Parameter "+name+" not found.")
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) putParameter(ctx context.Context, p aws.Params) (any, error) {
	name, err := normalize(p.String("Name"))
	if err != nil {
		return nil, err
	}
	value := p.String("Value")
	if value == "" {
		return nil, validation("Parameter value is required")
	}
	v := Version{
		Value: value, Type: p.String("Type"), Description: p.String("Description"),
		KeyID: p.String("KeyId"), AllowedPattern: p.String("AllowedPattern"),
		DataType: p.String("DataType"), Tier: p.String("Tier"),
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
	if v.AllowedPattern != "" {
		re, err := regexp.Compile(v.AllowedPattern)
		if err != nil {
			return nil, validation("AllowedPattern: " + err.Error())
		}
		if !re.MatchString(value) {
			return nil, ssmError("ParameterPatternMismatchException", "Parameter value does not match its AllowedPattern")
		}
	}
	tags := map[string]string{}
	for _, t := range p.List("Tags") {
		tags[t.String("Key")] = t.String("Value")
	}

	o, spec, err := s.get(name)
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
		return nil, ssmError("ParameterAlreadyExists", "The parameter already exists. To overwrite this value, set the overwrite option in the request to true.")
	}
	if len(tags) > 0 {
		return nil, validation("Tags and Overwrite can't be used together. To create a parameter with tags, please remove overwrite flag. To update tags for an existing parameter, please use AddTagsToResource or RemoveTagsFromResource.")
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
	if !p.Has("AllowedPattern") {
		v.AllowedPattern = prev.AllowedPattern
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

// selector splits name:version or name:label.
func selector(full string) (name, sel string) {
	if i := strings.LastIndex(full, ":"); i > 0 {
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
		for _, l := range v.Labels {
			if l == sel {
				return v, name, nil
			}
		}
	}
	return Version{}, name, ssmError("ParameterVersionNotFound", fmt.Sprintf("Systems Manager could not find version %s of %s.", sel, name))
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
	if start > len(items) {
		start = len(items)
	}
	n := p.Int("MaxResults", def)
	if n <= 0 {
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
	var out []any
	for _, o := range objs {
		rest, ok := strings.CutPrefix(o.ID, prefix)
		if !ok || (!recursive && strings.Contains(rest, "/")) {
			continue
		}
		var spec Spec
		o.DecodeSpec(&spec)
		if !matchFilters(o, spec.latest(), p.List("ParameterFilters")) {
			continue
		}
		out = append(out, s.parameter(o.ID, "", spec.latest(), p.Bool("WithDecryption", false)))
	}
	items, next := page(out, p, 10)
	res := map[string]any{"Parameters": items}
	if next != "" {
		res["NextToken"] = next
	}
	return res, nil
}

func (s *service) getParameterHistory(ctx context.Context, p aws.Params) (any, error) {
	_, spec, err := s.get(p.String("Name"))
	if err != nil {
		return nil, err
	}
	var out []any
	for _, v := range spec.History {
		value := v.Value
		if v.Type == "SecureString" && !p.Bool("WithDecryption", false) {
			value = "kms-encrypted:" + v.KeyID
		}
		out = append(out, map[string]any{
			"Name": p.String("Name"), "Type": v.Type, "Value": value, "Version": v.Version,
			"Description": v.Description, "KeyId": v.KeyID, "AllowedPattern": v.AllowedPattern,
			"LastModifiedDate": v.LastModifiedDate, "Labels": v.Labels, "Tier": v.Tier, "DataType": v.DataType,
		})
	}
	items, next := page(out, p, 50)
	res := map[string]any{"Parameters": items}
	if next != "" {
		res["NextToken"] = next
	}
	return res, nil
}

// matchFilters applies DescribeParameters' ParameterFilters: Name, Type,
// Path, KeyId, Tier, DataType, Label and tag:<key>.
func matchFilters(o *store.Object, v Version, filters []aws.Params) bool {
	for _, f := range filters {
		key, option := f.String("Key"), f.String("Option")
		values := f.Strings("Values")
		var field string
		switch {
		case key == "Name":
			field = o.ID
		case key == "Type":
			field = v.Type
		case key == "KeyId":
			field = v.KeyID
		case key == "Tier":
			field = v.Tier
		case key == "DataType":
			field = v.DataType
		case key == "Path":
			ok := false
			for _, path := range values {
				prefix := strings.TrimSuffix(path, "/") + "/"
				rest, has := strings.CutPrefix(o.ID, prefix)
				if has && (option == "Recursive" || !strings.Contains(rest, "/")) {
					ok = true
				}
			}
			if !ok {
				return false
			}
			continue
		case strings.HasPrefix(key, "tag:"):
			t, has := o.Tags[strings.TrimPrefix(key, "tag:")]
			if !has {
				return false
			}
			field = t
			if len(values) == 0 {
				continue
			}
		default:
			continue
		}
		ok := false
		for _, want := range values {
			switch option {
			case "BeginsWith":
				ok = ok || strings.HasPrefix(field, want)
			case "Contains":
				ok = ok || strings.Contains(field, want)
			default:
				ok = ok || field == want || (key == "Name" && strings.TrimPrefix(field, "/") == strings.TrimPrefix(want, "/"))
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (s *service) describeParameters(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.all()
	if err != nil {
		return nil, err
	}
	filters := p.List("ParameterFilters")
	for _, f := range p.List("Filters") { // the older spelling
		filters = append(filters, aws.Params{"Key": f.String("Key"), "Option": "Equals", "Values": f["Values"]})
	}
	var out []any
	for _, o := range objs {
		var spec Spec
		o.DecodeSpec(&spec)
		v := spec.latest()
		if !matchFilters(o, v, filters) {
			continue
		}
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
		if v.AllowedPattern != "" {
			m["AllowedPattern"] = v.AllowedPattern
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

func (s *service) deleteParameters(ctx context.Context, p aws.Params) (any, error) {
	deleted, invalid := []string{}, []string{}
	for _, name := range p.Strings("Names") {
		if o, _, err := s.get(name); err == nil && s.store.Remove(o.Kind, o.ID) == nil {
			deleted = append(deleted, name)
		} else {
			invalid = append(invalid, name)
		}
	}
	return map[string]any{"DeletedParameters": deleted, "InvalidParameters": invalid}, nil
}

func (s *service) labelParameterVersion(ctx context.Context, p aws.Params) (any, error) {
	o, spec, err := s.get(p.String("Name"))
	if err != nil {
		return nil, err
	}
	labels := p.Strings("Labels")
	target := spec.latest().Version
	if p.Has("ParameterVersion") {
		target = int64(p.Int("ParameterVersion", 0))
	}
	found := false
	for i := range spec.History {
		v := &spec.History[i]
		// A label names one version: move it.
		var kept []string
		for _, l := range v.Labels {
			if !contains(labels, l) {
				kept = append(kept, l)
			}
		}
		v.Labels = kept
		if v.Version == target {
			v.Labels = append(v.Labels, labels...)
			found = true
		}
	}
	if !found {
		return nil, ssmError("ParameterVersionNotFound", fmt.Sprintf("version %d of %s not found", target, o.ID))
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	return map[string]any{"InvalidLabels": []string{}, "ParameterVersion": target}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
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
	tags := map[string]string{}
	for k, v := range o.Tags {
		tags[k] = v
	}
	for _, t := range p.List("Tags") {
		tags[t.String("Key")] = t.String("Value")
	}
	return map[string]any{}, s.store.SetTags(o.Kind, o.ID, tags)
}

func (s *service) removeTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.tagged(p)
	if err != nil {
		return nil, err
	}
	tags := map[string]string{}
	for k, v := range o.Tags {
		tags[k] = v
	}
	for _, k := range p.Strings("TagKeys") {
		delete(tags, k)
	}
	return map[string]any{}, s.store.SetTags(o.Kind, o.ID, tags)
}

func (s *service) listTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.tagged(p)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(o.Tags))
	for k := range o.Tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	list := []any{}
	for _, k := range keys {
		list = append(list, map[string]string{"Key": k, "Value": o.Tags[k]})
	}
	return map[string]any{"TagList": list}, nil
}
