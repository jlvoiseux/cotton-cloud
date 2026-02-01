package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
}

func TestVersion(t *testing.T) {
	if Version == "" {
		t.Fatal("Version must not be empty")
	}
	if !strings.HasPrefix(Version, "0.") {
		t.Fatalf("unexpected version format: %s", Version)
	}
}
