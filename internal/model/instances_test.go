package model

import "testing"

func TestSizes(t *testing.T) {
	for name, want := range map[string]Resources{
		"m7g.xlarge":  {16 * GiB, 4},
		"c7g.4xlarge": {32 * GiB, 16},
		"t3.medium":   {4 * GiB, 2},
		"r6i.large":   {16 * GiB, 2},
	} {
		if got, err := InstanceType(name); err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", name, got, err, want)
		}
	}
	for _, bad := range []string{"x1.large", "m7g", "m7g.huge", "mac2.metal"} {
		if _, err := InstanceType(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	for class, want := range map[string]int64{"db.t4g.micro": GiB, "db.t4g.medium": 4 * GiB, "cache.t4g.micro": GiB / 2, "cache.m7g.large": 8 * GiB} {
		if got, err := DBClass(class); err != nil || got.MemoryBytes != want {
			t.Errorf("%s = %v, %v", class, got, err)
		}
	}
	// Scaled: half, rounded to 64 MiB, the tags win, CPUs bounded.
	r, _ := DBClass("db.t4g.micro")
	if s, _ := Scaled(r, 0.5, nil, 0); s.MemoryBytes != 512*MiB {
		t.Errorf("scaled micro = %v", s)
	}
	if s, err := Scaled(Resources{16 * GiB, 6}, 0.5, map[string]string{TagMemory: "10Gi"}, 5); err != nil || s.MemoryBytes != 10*GiB || s.VCPUs != 5 {
		t.Errorf("tagged = %v, %v", s, err)
	}
	if _, err := Scaled(Resources{}, 0.5, map[string]string{TagMemory: "lots"}, 0); err == nil {
		t.Error("bad memory tag accepted")
	}
	if FormatBytes(1536*MiB) != "1.5 GiB" || FormatBytes(512*MiB) != "512 MiB" {
		t.Errorf("format: %s, %s", FormatBytes(1536*MiB), FormatBytes(512*MiB))
	}
	// Nodes are arm64 only.
	for ami, ok := range map[string]bool{"": true, "AL2023_ARM_64_STANDARD": true, "BOTTLEROCKET_ARM_64": true,
		"AL2023_x86_64_STANDARD": false, "BOTTLEROCKET_x86_64": false, "WINDOWS_CORE_2022_x86_64": false, "CUSTOM": false} {
		if err := CheckAMIType(ami); (err == nil) != ok {
			t.Errorf("%q: %v, want accepted %v", ami, err, ok)
		}
	}
}
