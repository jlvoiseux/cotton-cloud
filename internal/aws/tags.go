package aws

import "sort"

// Tag is a tag as the APIs list them: <Key>/<Value> elements in XML,
// {"Key", "Value"} in JSON.
type Tag struct {
	Key   string
	Value string
}

// SortedTags lists tags by key; never nil, so an empty list is encoded.
func SortedTags(m map[string]string) []Tag {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Tag, 0, len(keys))
	for _, k := range keys {
		out = append(out, Tag{k, m[k]})
	}
	return out
}
