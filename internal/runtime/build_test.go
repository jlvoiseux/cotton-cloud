package runtime

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestBuildImageWithPatches(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	// Create source directory with Dockerfile and app.sh
	srcDir := t.TempDir()
	dockerfile := "FROM alpine:latest\nCOPY app.sh /app.sh\nRUN chmod +x /app.sh\n"
	os.WriteFile(filepath.Join(srcDir, "Dockerfile"), []byte(dockerfile), 0644)
	os.WriteFile(filepath.Join(srcDir, "app.sh"), []byte("#!/bin/sh\necho <PLACEHOLDER>\n"), 0755)

	br := NewBuildRuntime(srcDir, "")

	buildProject := &core.Resource{
		Spec: map[string]any{
			"Source": map[string]any{
				"FolderPath": "",
			},
			"EnvironmentVariables": map[string]any{
				"PLACEHOLDER": "hello",
			},
		},
	}

	imageName := "cotton-test-build:latest"

	err := br.BuildImage(buildProject, imageName)
	if err != nil {
		t.Fatalf("BuildImage: %v", err)
	}

	// Verify image exists
	err = exec.Command("docker", "image", "inspect", imageName).Run()
	if err != nil {
		t.Fatal("image not found after build")
	}

	// Verify content was patched by running the container
	out, err := exec.Command("docker", "run", "--rm", imageName, "/app.sh").Output()
	if err != nil {
		t.Fatalf("docker run: %v", err)
	}
	if string(out) != "hello\n" {
		t.Fatalf("expected 'hello', got %q", string(out))
	}

	// Clean up
	exec.Command("docker", "rmi", imageName).Run()
}

func TestBuildImageWithSourcePatches(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	srcDir := t.TempDir()
	os.WriteFile(filepath.Join(srcDir, "Dockerfile"), []byte("FROM alpine:latest\nCOPY config.txt /config.txt\n"), 0644)
	os.WriteFile(filepath.Join(srcDir, "config.txt"), []byte("host=OLD_HOST\nport=OLD_PORT\n"), 0644)

	br := NewBuildRuntime(srcDir, "")

	buildProject := &core.Resource{
		Spec: map[string]any{
			"Source": map[string]any{
				"FolderPath": "",
			},
			"_COTTON_SOURCE_PATCHES": []any{
				map[string]any{"file": "config.txt", "find": "OLD_HOST", "replace": "localhost"},
				map[string]any{"file": "config.txt", "find": "OLD_PORT", "replace": "8080"},
			},
		},
	}

	imageName := "cotton-test-patches:latest"
	err := br.BuildImage(buildProject, imageName)
	if err != nil {
		t.Fatalf("BuildImage: %v", err)
	}

	out, err := exec.Command("docker", "run", "--rm", imageName, "cat", "/config.txt").Output()
	if err != nil {
		t.Fatalf("docker run: %v", err)
	}
	expected := "host=localhost\nport=8080\n"
	if string(out) != expected {
		t.Fatalf("expected %q, got %q", expected, string(out))
	}

	exec.Command("docker", "rmi", imageName).Run()
}

func TestBuildImageMissingSource(t *testing.T) {
	br := NewBuildRuntime("/nonexistent", "")

	buildProject := &core.Resource{
		Spec: map[string]any{
			"Source": map[string]any{
				"FolderPath": "missing",
			},
		},
	}

	err := br.BuildImage(buildProject, "should-fail:latest")
	if err == nil {
		t.Fatal("expected error for missing source directory")
	}
}

func TestCopyDir(t *testing.T) {
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "sub"), 0755)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello"), 0644)
	os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("world"), 0644)

	dst := t.TempDir()
	if err := copyDir(src, dst); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dst, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("expected 'hello', got %q", string(data))
	}

	data, err = os.ReadFile(filepath.Join(dst, "sub", "b.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "world" {
		t.Fatalf("expected 'world', got %q", string(data))
	}
}

func TestPatchFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	os.WriteFile(file, []byte("hello OLD world"), 0644)

	patchFile(file, "OLD", "NEW")

	data, _ := os.ReadFile(file)
	if string(data) != "hello NEW world" {
		t.Fatalf("expected 'hello NEW world', got %q", string(data))
	}
}

func TestApplyEnvVarPatches(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.txt"), []byte("url=<API_URL>\n"), 0644)

	applyEnvVarPatches(dir, "API_URL", "http://localhost:8080")

	data, _ := os.ReadFile(filepath.Join(dir, "config.txt"))
	if string(data) != "url=http://localhost:8080\n" {
		t.Fatalf("expected patched content, got %q", string(data))
	}
}
