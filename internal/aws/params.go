package aws

import (
	"strconv"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
)

// Params is a decoded request: query parameters parsed into nested maps and
// lists (protocol.ParseQueryParams), or a JSON body. The accessors smooth
// over the two list spellings of the query protocol: EC2's "Name.N" and
// the other services' "Name.member.N".
type Params map[string]any

func (p Params) String(key string) string {
	switch v := p[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// Required returns the string value of key, or an InvalidParameterError.
func (p Params) Required(key string) (string, error) {
	v := p.String(key)
	if v == "" {
		return "", &apierr.InvalidParameterError{Field: key, Message: "is required"}
	}
	return v, nil
}

func (p Params) Has(key string) bool {
	_, ok := p[key]
	return ok
}

func (p Params) Int(key string, def int) int {
	switch v := p[key].(type) {
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	case float64:
		return int(v)
	}
	return def
}

func (p Params) Bool(key string, def bool) bool {
	switch v := p[key].(type) {
	case string:
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	case bool:
		return v
	}
	return def
}

// Map returns a nested structure, or an empty Params.
func (p Params) Map(key string) Params {
	if m, ok := p[key].(map[string]any); ok {
		return Params(m)
	}
	return Params{}
}

// List returns the elements of a list of structures.
func (p Params) List(key string) []Params {
	var out []Params
	for _, item := range p.rawList(key) {
		if m, ok := item.(map[string]any); ok {
			out = append(out, Params(m))
		}
	}
	return out
}

// Strings returns the elements of a list of strings.
func (p Params) Strings(key string) []string {
	var out []string
	for _, item := range p.rawList(key) {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (p Params) rawList(key string) []any {
	switch v := p[key].(type) {
	case []any:
		return v
	case map[string]any:
		// "Name.member.N" (query) or {"member": [...]}
		if inner, ok := v["member"].([]any); ok {
			return inner
		}
		if inner, ok := v["item"].([]any); ok {
			return inner
		}
		// RDS and ElastiCache name their members: "SubnetIds.SubnetIdentifier.N".
		if len(v) == 1 {
			for _, inner := range v {
				if list, ok := inner.([]any); ok {
					return list
				}
			}
		}
	}
	return nil
}

// Tags reads a tag list. EC2 nests it in TagSpecification.N.Tag.N; the other
// query services use Tags.member.N; JSON services use [{"Key","Value"}] or
// a plain map. Key names are matched case-insensitively.
func (p Params) Tags(key string) map[string]string {
	tags := map[string]string{}
	if m, ok := p[key].(map[string]any); ok && len(p.rawList(key)) == 0 {
		for k, v := range m {
			if s, ok := v.(string); ok {
				tags[k] = s
			}
		}
		return tags
	}
	for _, t := range p.List(key) {
		var k, v string
		for name, val := range t {
			s, _ := val.(string)
			switch strings.ToLower(name) {
			case "key":
				k = s
			case "value":
				v = s
			}
		}
		if k != "" {
			tags[k] = v
		}
	}
	return tags
}

// EC2TagSpecifications reads the tags of TagSpecification.N for one
// resource type.
func (p Params) EC2TagSpecifications(resourceType string) map[string]string {
	tags := map[string]string{}
	for _, spec := range p.List("TagSpecification") {
		if rt := spec.String("ResourceType"); rt != "" && rt != resourceType {
			continue
		}
		for k, v := range spec.Tags("Tag") {
			tags[k] = v
		}
	}
	return tags
}
