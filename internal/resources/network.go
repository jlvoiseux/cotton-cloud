package resources

import (
	"fmt"
	"math"
	"net"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterNetwork(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "network",
		IDPrefix: "net",
		SpecFields: []core.FieldDef{
			{Name: "CIDRBlock", Type: "string", Required: true},
			{Name: "EnableDNSHostnames", Type: "bool", Required: false, Default: false},
			{Name: "EnableDNSSupport", Type: "bool", Required: false, Default: true},
			{Name: "Tenancy", Type: "string", Required: false, Default: "default"},
		},
		StatusDefaults: map[string]any{"State": "available"},
		OnCreate:       networkOnCreate,
		OnDelete:       networkOnDelete,
	})
}

func networkOnCreate(r *core.Resource, s core.ResourceStore) error {
	// Create default route table
	rt, err := s.Create("route-table", "", map[string]any{
		"NetworkRef": r.URN,
		"IsDefault":  true,
	})
	if err != nil {
		return fmt.Errorf("creating default route table: %w", err)
	}

	// Create default security group with allow-all egress
	sg, err := s.Create("security-group", "", map[string]any{
		"NetworkRef":  r.URN,
		"Description": "default VPC security group",
		"IsDefault":   true,
		"EgressRules": []map[string]any{
			{
				"Protocol":   "-1",
				"FromPort":   0,
				"ToPort":     0,
				"CIDRBlocks": []string{"0.0.0.0/0"},
			},
		},
	})
	if err != nil {
		return fmt.Errorf("creating default security group: %w", err)
	}

	r.Outputs["DefaultRouteTableID"] = rt.ID
	r.Outputs["DefaultSecurityGroupID"] = sg.ID
	r.Outputs["MainRouteTableID"] = rt.ID
	r.Outputs["CIDRAssociationID"] = core.GenerateID("vpc-cidr-assoc")
	r.Outputs["DHCPOptionsID"] = core.GenerateID("dopt")
	r.Outputs["OwnerID"] = "123456789012"

	if rt := s.Runtime(); rt != nil {
		if err := rt.CreateNetwork(r); err != nil {
			return fmt.Errorf("creating Docker network: %w", err)
		}
	}

	return nil
}

func networkOnDelete(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		if err := rt.DeleteNetwork(r); err != nil {
			_ = err // error tolerance on delete
		}
	}

	// Delete default route table
	if rtID, ok := r.Outputs["DefaultRouteTableID"].(string); ok {
		rtURN := core.FormatURN("route-table", rtID)
		if err := s.Delete(rtURN); err != nil {
			// Log but continue
			_ = err
		}
	}
	// Delete default security group
	if sgID, ok := r.Outputs["DefaultSecurityGroupID"].(string); ok {
		sgURN := core.FormatURN("security-group", sgID)
		if err := s.Delete(sgURN); err != nil {
			_ = err
		}
	}
	return nil
}

func RegisterSubnet(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "subnet",
		IDPrefix: "subnet",
		SpecFields: []core.FieldDef{
			{Name: "NetworkRef", Type: "ref", Required: true, RefType: "network"},
			{Name: "CIDRBlock", Type: "string", Required: true},
			{Name: "AvailabilityZone", Type: "string", Required: true},
			{Name: "MapPublicIPOnLaunch", Type: "bool", Required: false, Default: false},
		},
		StatusDefaults: map[string]any{"State": "available"},
		ComputeOutputs: subnetComputeOutputs,
	})
}

func subnetComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if cidr, ok := r.Spec["CIDRBlock"].(string); ok {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err == nil {
			ones, bits := ipNet.Mask.Size()
			total := int(math.Pow(2, float64(bits-ones)))
			// AWS reserves 5 IPs per subnet
			available := total - 5
			if available < 0 {
				available = 0
			}
			r.Status["AvailableIPCount"] = available
		}
	}

	if az, ok := r.Spec["AvailabilityZone"].(string); ok {
		r.Outputs["AvailabilityZoneID"] = azToZoneID(az)
	}
}

func azToZoneID(az string) string {
	// Map az names to zone IDs
	mapping := map[string]string{
		"us-east-1a": "use1-az1",
		"us-east-1b": "use1-az2",
		"us-east-1c": "use1-az3",
		"us-east-1d": "use1-az4",
		"us-east-1e": "use1-az5",
		"us-east-1f": "use1-az6",
	}
	if id, ok := mapping[az]; ok {
		return id
	}
	// Fallback: generate from az name
	parts := strings.SplitN(az, "-", 3)
	if len(parts) == 3 {
		region := parts[0][:2] + parts[1][:1]
		suffix := parts[2]
		return region + suffix[:len(suffix)-1] + "-az" + string(suffix[len(suffix)-1]-'a'+'1')
	}
	return az
}

func RegisterRouteTable(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "route-table",
		IDPrefix: "rtb",
		SpecFields: []core.FieldDef{
			{Name: "NetworkRef", Type: "ref", Required: true, RefType: "network"},
			{Name: "Routes", Type: "[]map", Required: false},
			{Name: "IsDefault", Type: "bool", Required: false, Default: false},
		},
		StatusDefaults: map[string]any{"State": "active"},
	})
}

func RegisterRouteTableAssociation(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "route-table-association",
		IDPrefix: "rtbassoc",
		SpecFields: []core.FieldDef{
			{Name: "SubnetRef", Type: "ref", Required: true, RefType: "subnet"},
			{Name: "RouteTableRef", Type: "ref", Required: true, RefType: "route-table"},
		},
	})
}
