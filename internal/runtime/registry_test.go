package runtime

import (
	"testing"
)

func TestResolveECRImage(t *testing.T) {
	rr := NewRegistryRuntime()

	tests := []struct {
		input    string
		expected string
	}{
		{
			"123456789012.dkr.ecr.us-east-1.amazonaws.com/my-repo:latest",
			"my-repo:latest",
		},
		{
			"123456789012.dkr.ecr.eu-west-1.amazonaws.com/app-backend:v1.2.3",
			"app-backend:v1.2.3",
		},
		{
			"999999999999.dkr.ecr.ap-southeast-1.amazonaws.com/service",
			"service:latest",
		},
		{
			"my-local-image:latest",
			"my-local-image:latest",
		},
	}

	for _, tt := range tests {
		result := rr.ResolveImage(tt.input)
		if result != tt.expected {
			t.Errorf("ResolveImage(%q) = %q, want %q", tt.input, result, tt.expected)
		}
	}
}

func TestMapAndLookup(t *testing.T) {
	rr := NewRegistryRuntime()

	rr.MapImage("ecr-url/foo:bar", "local-foo:bar")

	local := rr.GetLocalName("ecr-url/foo:bar")
	if local != "local-foo:bar" {
		t.Fatalf("expected local-foo:bar, got %q", local)
	}

	// ResolveImage should return mapped name
	resolved := rr.ResolveImage("ecr-url/foo:bar")
	if resolved != "local-foo:bar" {
		t.Fatalf("expected local-foo:bar from ResolveImage, got %q", resolved)
	}
}

func TestGetLocalNameMissing(t *testing.T) {
	rr := NewRegistryRuntime()
	if name := rr.GetLocalName("nonexistent"); name != "" {
		t.Fatalf("expected empty string, got %q", name)
	}
}

func TestFormatECRURL(t *testing.T) {
	url := FormatECRURL("123456789012", "us-east-1", "my-repo", "v1")
	expected := "123456789012.dkr.ecr.us-east-1.amazonaws.com/my-repo:v1"
	if url != expected {
		t.Fatalf("expected %q, got %q", expected, url)
	}

	// Default tag
	url = FormatECRURL("123456789012", "us-east-1", "my-repo", "")
	expected = "123456789012.dkr.ecr.us-east-1.amazonaws.com/my-repo:latest"
	if url != expected {
		t.Fatalf("expected %q, got %q", expected, url)
	}
}

func TestResolveImageCaching(t *testing.T) {
	rr := NewRegistryRuntime()

	url := "123456789012.dkr.ecr.us-east-1.amazonaws.com/my-repo:latest"
	result1 := rr.ResolveImage(url)
	result2 := rr.ResolveImage(url)

	if result1 != result2 {
		t.Fatalf("results differ: %q vs %q", result1, result2)
	}
	if result1 != "my-repo:latest" {
		t.Fatalf("expected my-repo:latest, got %q", result1)
	}

	// Should be stored
	local := rr.GetLocalName(url)
	if local != "my-repo:latest" {
		t.Fatalf("expected cached mapping, got %q", local)
	}
}
