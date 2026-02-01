package awsutil

// EC2 tag format: []map with Key/Value
func ParseEC2Tags(tagList []any) map[string]string {
	result := make(map[string]string)
	for _, item := range tagList {
		if m, ok := item.(map[string]any); ok {
			key, _ := m["Key"].(string)
			value, _ := m["Value"].(string)
			if key != "" {
				result[key] = value
			}
		}
	}
	return result
}

func FormatEC2Tags(tags map[string]string) []map[string]string {
	var result []map[string]string
	for k, v := range tags {
		result = append(result, map[string]string{"Key": k, "Value": v})
	}
	return result
}

// ECS/JSON tag format: []map with key/value (lowercase)
func ParseECSTags(tagList []any) map[string]string {
	result := make(map[string]string)
	for _, item := range tagList {
		if m, ok := item.(map[string]any); ok {
			key, _ := m["key"].(string)
			value, _ := m["value"].(string)
			if key != "" {
				result[key] = value
			}
		}
	}
	return result
}

func FormatECSTags(tags map[string]string) []map[string]string {
	var result []map[string]string
	for k, v := range tags {
		result = append(result, map[string]string{"key": k, "value": v})
	}
	return result
}

// IAM tag format: []map with Key/Value
func ParseIAMTags(tagList []any) map[string]string {
	return ParseEC2Tags(tagList) // Same format as EC2
}

func FormatIAMTags(tags map[string]string) []map[string]string {
	return FormatEC2Tags(tags) // Same format as EC2
}

// ParseTagSpecifications parses EC2 TagSpecification parameters
func ParseTagSpecifications(specs []any) map[string]string {
	result := make(map[string]string)
	for _, spec := range specs {
		if m, ok := spec.(map[string]any); ok {
			if tagList, ok := m["Tag"].([]any); ok {
				for k, v := range ParseEC2Tags(tagList) {
					result[k] = v
				}
			}
		}
	}
	return result
}
