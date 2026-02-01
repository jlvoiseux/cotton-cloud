package mappers

import (
	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

// ec2FilterMapping maps AWS EC2 filter names to core resource field paths.
var ec2FilterMapping = map[string]map[string]string{
	"network": {
		"vpc-id":     "ProviderID.aws",
		"cidr-block": "Spec.CIDRBlock",
		"state":      "Status.State",
		"tag:Name":   "Tags.Name",
	},
	"route-table": {
		"route-table-id": "ProviderID.aws",
		"vpc-id":         "ProviderID.aws", // handled specially for RT
		"tag:Name":       "Tags.Name",
	},
	"subnet": {
		"vpc-id":            "ProviderID.aws", // will be resolved via network lookup
		"subnet-id":         "ProviderID.aws",
		"cidr-block":        "Spec.CIDRBlock",
		"state":             "Status.State",
		"availability-zone": "Spec.AvailabilityZone",
		"tag:Name":          "Tags.Name",
	},
}

func mapEC2Filters(resType string, params map[string]any) []core.Filter {
	mapping, ok := ec2FilterMapping[resType]
	if !ok {
		return nil
	}

	filterList, ok := params["Filter"].([]any)
	if !ok {
		return nil
	}

	var filters []core.Filter
	for _, item := range filterList {
		fm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := fm["Name"].(string)
		corePath, ok := mapping[name]
		if !ok {
			// Try tag: prefix
			if len(name) > 4 && name[:4] == "tag:" {
				corePath = "Tags." + name[4:]
			} else {
				continue
			}
		}

		var values []string
		if valList, ok := fm["Value"].([]any); ok {
			for _, v := range valList {
				if s, ok := v.(string); ok {
					values = append(values, s)
				}
			}
		}
		if len(values) > 0 {
			filters = append(filters, core.Filter{Field: corePath, Values: values})
		}
	}
	return filters
}
