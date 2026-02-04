package runtime

import (
	"fmt"
	"strings"
	"testing"
)

func TestContainerLifecycle(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	ports := NewPortAllocator(32000, 32099)
	cr := NewContainerRuntime("", ports)

	name := "cotton-test-container"

	// Cleanup any leftover container from previous failed runs
	cr.RemoveContainer(name)

	// Create container with a command
	id, err := createContainerWithCmd(cr, name, "alpine:latest", "", nil,
		map[string]string{"TEST_VAR": "hello"},
		map[string]string{"cotton.test": "true"},
		"sleep", "60",
	)
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	defer cr.RemoveContainer(id)

	// Start
	if err := cr.StartContainer(id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}

	// Inspect
	info, err := cr.InspectContainer(id)
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}

	if info.State != "running" {
		t.Fatalf("expected running, got %s", info.State)
	}

	// Verify env var
	foundEnv := false
	for _, e := range info.Env {
		if e == "TEST_VAR=hello" {
			foundEnv = true
			break
		}
	}
	if !foundEnv {
		t.Fatalf("TEST_VAR=hello not found in env: %v", info.Env)
	}

	// Stop
	if err := cr.StopContainer(id, 2); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}

	// Verify stopped
	info, err = cr.InspectContainer(id)
	if err != nil {
		t.Fatalf("InspectContainer after stop: %v", err)
	}
	if info.State == "running" {
		t.Fatal("container should not be running after stop")
	}

	// Remove
	if err := cr.RemoveContainer(id); err != nil {
		t.Fatalf("RemoveContainer: %v", err)
	}

	// Verify gone
	_, err = cr.InspectContainer(id)
	if err == nil {
		t.Fatal("expected error inspecting removed container")
	}
}

func TestContainerWithPorts(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	ports := NewPortAllocator(32100, 32199)
	cr := NewContainerRuntime("", ports)

	name := "cotton-test-ports"
	hostPort, err := cr.AllocateHostPort()
	if err != nil {
		t.Fatal(err)
	}
	defer cr.ReleaseHostPort(hostPort)
	portMap := map[int]int{80: hostPort}

	id, err := createContainerWithCmd(cr, name, "alpine:latest", "", portMap,
		nil, nil, "sleep", "60")
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	defer cr.RemoveContainer(id)

	if err := cr.StartContainer(id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}

	info, err := cr.InspectContainer(id)
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}

	if info.Ports[80] != hostPort {
		t.Fatalf("expected port 80 -> %d, got %v", hostPort, info.Ports)
	}

	cr.StopContainer(id, 2)
}

// createContainerWithCmd creates a container with a command appended.
func createContainerWithCmd(cr *ContainerRuntime, name, image, network string, portMappings map[int]int, env, labels map[string]string, cmdArgs ...string) (string, error) {
	// Pull image first to ensure it's fully available (required for CI environments)
	pullCmd := cr.dockerCmd("pull", image)
	if output, err := pullCmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("pull image %s: %s: %w", image, string(output), err)
	}

	args := []string{"create", "--name", name}

	if network != "" {
		args = append(args, "--network", network)
	}

	for containerPort, hostPort := range portMappings {
		args = append(args, "-p", fmt.Sprintf("%d:%d", hostPort, containerPort))
	}

	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}

	for k, v := range labels {
		args = append(args, "--label", k+"="+v)
	}

	args = append(args, "--restart", "on-failure:3")
	args = append(args, "--log-driver", "json-file")
	args = append(args, image)
	args = append(args, cmdArgs...)

	cmd := cr.dockerCmd(args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("create container: %s: %w", string(output), err)
	}
	return strings.TrimSpace(string(output)), nil
}
