package protocol

import (
	"sort"
	"strconv"
	"strings"
)

// ParseQueryParams parses AWS dot-notation parameters into a nested map.
// Examples:
//
//	CidrBlock=10.0.0.0/16 → {"CidrBlock": "10.0.0.0/16"}
//	SecurityGroupId.1=sg-a → {"SecurityGroupId": ["sg-a"]}
//	Filter.1.Name=vpc-id&Filter.1.Value.1=vpc-123 → {"Filter": [{"Name":"vpc-id","Value":["vpc-123"]}]}
func ParseQueryParams(params map[string][]string) map[string]any {
	result := make(map[string]any)
	for key, values := range params {
		if len(values) == 0 {
			continue
		}
		val := values[0]
		parts := strings.Split(key, ".")
		setNested(result, parts, val)
	}
	return normalizeMap(result)
}

func setNested(m map[string]any, parts []string, val string) {
	if len(parts) == 0 {
		return
	}
	if len(parts) == 1 {
		m[parts[0]] = val
		return
	}

	key := parts[0]
	rest := parts[1:]

	// Check if next segment is numeric (1-based index → array)
	if idx, err := strconv.Atoi(rest[0]); err == nil {
		arr, ok := m[key].(map[int]any)
		if !ok {
			arr = make(map[int]any)
			m[key] = arr
		}
		if len(rest) == 1 {
			arr[idx] = val
		} else {
			inner, ok := arr[idx].(map[string]any)
			if !ok {
				inner = make(map[string]any)
				arr[idx] = inner
			}
			setNested(inner, rest[1:], val)
		}
		return
	}

	inner, ok := m[key].(map[string]any)
	if !ok {
		inner = make(map[string]any)
		m[key] = inner
	}
	setNested(inner, rest, val)
}

// normalizeMap converts map[int]any index maps to []any slices
func normalizeMap(m map[string]any) map[string]any {
	result := make(map[string]any, len(m))
	for k, v := range m {
		switch val := v.(type) {
		case map[int]any:
			result[k] = indexMapToSlice(val)
		case map[string]any:
			result[k] = normalizeMap(val)
		default:
			result[k] = v
		}
	}
	return result
}

func indexMapToSlice(m map[int]any) []any {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)

	result := make([]any, len(keys))
	for i, k := range keys {
		switch val := m[k].(type) {
		case map[string]any:
			result[i] = normalizeMap(val)
		case map[int]any:
			result[i] = indexMapToSlice(val)
		default:
			result[i] = val
		}
	}
	return result
}
