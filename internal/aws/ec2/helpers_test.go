package ec2

import "testing"

func TestZoneIDPrefix(t *testing.T) {
	for region, want := range map[string]string{"us-east-1": "use1", "eu-west-3": "euw3", "local": "local", "us--1": "us--1"} {
		if got := zoneIDPrefix(region); got != want {
			t.Errorf("zoneIDPrefix(%q) = %q, want %q", region, got, want)
		}
	}
}

func TestAvailableIPs(t *testing.T) {
	for cidr, want := range map[string]int{"10.0.1.0/24": 251, "10.0.0.0/16": 65531, "10.0.0.0/12": 1<<20 - 5, "10.0.0.0/28": 11, "fd00::/64": 0, "bad": 0} {
		if got := availableIPs(cidr); got != want {
			t.Errorf("availableIPs(%q) = %d, want %d", cidr, got, want)
		}
	}
}
