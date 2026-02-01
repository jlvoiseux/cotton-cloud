package core

import (
	"fmt"
	"strings"
)

type Filter struct {
	Field  string
	Values []string
}

func (s *Store) FilterResources(resType string, filters []Filter) []*Resource {
	resources := s.List(resType)
	if len(filters) == 0 {
		return resources
	}

	var result []*Resource
	for _, r := range resources {
		if matchesAllFilters(r, filters) {
			result = append(result, r)
		}
	}
	return result
}

func matchesAllFilters(r *Resource, filters []Filter) bool {
	for _, f := range filters {
		if !matchesFilter(r, f) {
			return false
		}
	}
	return true
}

func matchesFilter(r *Resource, f Filter) bool {
	val := resolveFieldPath(r, f.Field)
	if val == "" {
		return false
	}
	for _, v := range f.Values {
		if val == v {
			return true
		}
	}
	return false
}

func resolveFieldPath(r *Resource, path string) string {
	parts := strings.SplitN(path, ".", 2)
	root := parts[0]
	var rest string
	if len(parts) > 1 {
		rest = parts[1]
	}

	var m map[string]any
	switch root {
	case "Spec":
		m = r.Spec
	case "Status":
		m = r.Status
	case "Outputs":
		m = r.Outputs
	case "Tags":
		if rest == "" {
			return ""
		}
		if v, ok := r.Tags[rest]; ok {
			return v
		}
		return ""
	case "ProviderID":
		if rest == "" {
			return ""
		}
		if v, ok := r.ProviderID[rest]; ok {
			return v
		}
		return ""
	default:
		return ""
	}

	if m == nil {
		return ""
	}
	if rest == "" {
		return ""
	}

	return resolveMapPath(m, rest)
}

func resolveMapPath(m map[string]any, path string) string {
	parts := strings.SplitN(path, ".", 2)
	val, ok := m[parts[0]]
	if !ok {
		return ""
	}

	if len(parts) == 1 {
		return fmt.Sprintf("%v", val)
	}

	if nested, ok := val.(map[string]any); ok {
		return resolveMapPath(nested, parts[1])
	}
	return ""
}
