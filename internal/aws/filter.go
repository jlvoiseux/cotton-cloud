package aws

import (
	"fmt"
	"strings"
)

// Filter is an EC2-style filter: Filter.N.Name and Filter.N.Value.M.
type Filter struct {
	Name   string
	Values []string
}

// Filters reads the Filter list of a request.
func (p Params) Filters() []Filter {
	var out []Filter
	for _, f := range p.List("Filter") {
		out = append(out, Filter{Name: f.String("Name"), Values: f.Strings("Value")})
	}
	return out
}

// Match reports whether a resource matches every filter. fields maps each
// supported filter name to the resource's values for it; tags back the
// tag:<key> and tag-key filters. A filter the resource type does not
// support is an error, never silently ignored.
func Match(filters []Filter, fields map[string][]string, tags map[string]string) (bool, error) {
	for _, f := range filters {
		var have []string
		switch {
		case strings.HasPrefix(f.Name, "tag:"):
			if v, ok := tags[strings.TrimPrefix(f.Name, "tag:")]; ok {
				have = []string{v}
			}
		case f.Name == "tag-key":
			for k := range tags {
				have = append(have, k)
			}
		default:
			v, ok := fields[f.Name]
			if !ok {
				return false, &Error{Code: "InvalidParameterValue", Status: 400,
					Message: fmt.Sprintf("cotton cloud does not support the filter %q here", f.Name)}
			}
			have = v
		}
		if !anyMatch(have, f.Values) {
			return false, nil
		}
	}
	return true, nil
}

func anyMatch(have, want []string) bool {
	for _, h := range have {
		for _, w := range want {
			if matchWildcard(w, h) {
				return true
			}
		}
	}
	return false
}

// matchWildcard supports the * and ? wildcards EC2 filters accept.
func matchWildcard(pattern, s string) bool {
	if pattern == s {
		return true
	}
	if !strings.ContainsAny(pattern, "*?") {
		return false
	}
	if pattern == "" {
		return s == ""
	}
	switch pattern[0] {
	case '*':
		for i := 0; i <= len(s); i++ {
			if matchWildcard(pattern[1:], s[i:]) {
				return true
			}
		}
		return false
	case '?':
		return s != "" && matchWildcard(pattern[1:], s[1:])
	default:
		return s != "" && s[0] == pattern[0] && matchWildcard(pattern[1:], s[1:])
	}
}
