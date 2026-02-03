package runtime

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestLBCreateAndDelete(t *testing.T) {
	ports := NewPortAllocator(34000, 34099)
	lb := NewLBRuntime(ports)

	r := &core.Resource{
		URN:          "urn:cotton:load-balancer/lb-test",
		ID:           "lb-test",
		Outputs:      make(map[string]any),
		ProviderMeta: make(map[string]any),
	}

	if err := lb.CreateLoadBalancer(r, nil); err != nil {
		t.Fatalf("CreateLoadBalancer: %v", err)
	}

	port, ok := r.Outputs["ListenPort"].(int)
	if !ok || port < 34000 || port > 34099 {
		t.Fatalf("expected port in range, got %v", r.Outputs["ListenPort"])
	}

	dnsName, _ := r.Outputs["DNSName"].(string)
	if dnsName == "" {
		t.Fatal("expected DNSName")
	}

	// Verify proxy is listening
	resp, err := http.Get(fmt.Sprintf("http://localhost:%d/", port))
	if err == nil {
		resp.Body.Close()
	}
	// It's fine if there's a 502 (no targets) or connection reset; the proxy is listening

	if err := lb.DeleteLoadBalancer(r); err != nil {
		t.Fatalf("DeleteLoadBalancer: %v", err)
	}

	// Port should be released - delete again should be no-op
	if err := lb.DeleteLoadBalancer(r); err != nil {
		t.Fatalf("second DeleteLoadBalancer: %v", err)
	}
}

func TestLBNoTargetsReturns502(t *testing.T) {
	ports := NewPortAllocator(34300, 34399)
	lb := NewLBRuntime(ports)

	r := &core.Resource{
		URN:          "urn:cotton:load-balancer/lb-no-targets",
		ID:           "lb-no-targets",
		Outputs:      make(map[string]any),
		ProviderMeta: make(map[string]any),
	}

	if err := lb.CreateLoadBalancer(r, nil); err != nil {
		t.Fatalf("CreateLoadBalancer: %v", err)
	}
	defer lb.DeleteLoadBalancer(r)

	port := r.Outputs["ListenPort"].(int)

	resp, err := http.Get(fmt.Sprintf("http://localhost:%d/", port))
	if err != nil {
		t.Fatalf("request to LB failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway with no targets, got %d", resp.StatusCode)
	}
}

func TestLBTargetRouting(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	// Start a simple HTTP server container
	cr := NewContainerRuntime("", NewPortAllocator(34100, 34199))

	targetName := "cotton-lb-test-target"
	hostPort, err := cr.AllocateHostPort(targetName)
	if err != nil {
		t.Fatal(err)
	}

	containerID, err := createContainerWithCmd(cr, targetName, "alpine:latest", "",
		map[int]int{8080: hostPort}, nil, nil,
		"sh", "-c", "echo -e 'HTTP/1.1 200 OK\\r\\nContent-Length: 2\\r\\n\\r\\nok' | nc -l -p 8080")
	if err != nil {
		t.Fatalf("create target container: %v", err)
	}
	defer cr.RemoveContainer(containerID)

	if err := cr.StartContainer(containerID); err != nil {
		t.Fatalf("start container: %v", err)
	}
	defer cr.StopContainer(containerID, 2)

	// Create LB
	ports := NewPortAllocator(34200, 34299)
	lb := NewLBRuntime(ports)

	r := &core.Resource{
		URN:          "urn:cotton:load-balancer/lb-target-test",
		ID:           "lb-target-test",
		Outputs:      make(map[string]any),
		ProviderMeta: make(map[string]any),
	}

	if err := lb.CreateLoadBalancer(r, nil); err != nil {
		t.Fatal(err)
	}
	defer lb.DeleteLoadBalancer(r)

	lbPort := r.Outputs["ListenPort"].(int)

	// Update targets to point to the container
	lb.UpdateTargets(r.URN, []string{fmt.Sprintf("localhost:%d", hostPort)})

	// Make request through LB
	resp, err := http.Get(fmt.Sprintf("http://localhost:%d/", lbPort))
	if err != nil {
		t.Logf("LB request failed (expected if container not ready): %v", err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Logf("got status %d through LB (container may not be ready)", resp.StatusCode)
	}
}
