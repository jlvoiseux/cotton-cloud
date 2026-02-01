package core

import (
	"strings"
	"testing"
)

func TestGenerateID(t *testing.T) {
	id := GenerateID("net")
	if !strings.HasPrefix(id, "net-") {
		t.Errorf("ID %q should start with 'net-'", id)
	}
	// "net-" (4) + 8 hex chars = 12
	if len(id) != 12 {
		t.Errorf("ID %q length = %d, want 12", id, len(id))
	}
}

func TestGenerateIDUniqueness(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		id := GenerateID("test")
		if seen[id] {
			t.Fatalf("duplicate ID generated: %s", id)
		}
		seen[id] = true
	}
}

func TestFormatURN(t *testing.T) {
	urn := FormatURN("network", "net-0a1b2c3d")
	if urn != "urn:cotton:network/net-0a1b2c3d" {
		t.Errorf("URN = %q, want %q", urn, "urn:cotton:network/net-0a1b2c3d")
	}
}

func TestParseURN(t *testing.T) {
	resType, id, err := ParseURN("urn:cotton:network/net-0a1b2c3d")
	if err != nil {
		t.Fatalf("ParseURN() error: %v", err)
	}
	if resType != "network" {
		t.Errorf("resType = %q, want %q", resType, "network")
	}
	if id != "net-0a1b2c3d" {
		t.Errorf("id = %q, want %q", id, "net-0a1b2c3d")
	}
}

func TestParseURNRoundTrip(t *testing.T) {
	types := []string{"network", "subnet", "container-cluster", "security-group"}
	for _, typ := range types {
		id := GenerateID("test")
		urn := FormatURN(typ, id)
		gotType, gotID, err := ParseURN(urn)
		if err != nil {
			t.Fatalf("ParseURN(%q) error: %v", urn, err)
		}
		if gotType != typ {
			t.Errorf("type = %q, want %q", gotType, typ)
		}
		if gotID != id {
			t.Errorf("id = %q, want %q", gotID, id)
		}
	}
}

func TestParseURNInvalid(t *testing.T) {
	invalids := []string{
		"",
		"not-a-urn",
		"urn:cotton:",
		"urn:cotton:/",
		"urn:cotton:network/",
		"urn:cotton:/id",
		"urn:other:network/id",
	}
	for _, urn := range invalids {
		_, _, err := ParseURN(urn)
		if err == nil {
			t.Errorf("ParseURN(%q) should have returned error", urn)
		}
	}
}
