package runtime

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

type RegistryRuntime struct {
	mu       sync.RWMutex
	mappings map[string]string // providerURL -> localName
}

func NewRegistryRuntime() *RegistryRuntime {
	return &RegistryRuntime{
		mappings: make(map[string]string),
	}
}

// ResolveImage strips the ECR URL prefix to get a local Docker image name.
// Input:  123456789012.dkr.ecr.us-east-1.amazonaws.com/my-repo:latest
// Output: my-repo:latest
func (rr *RegistryRuntime) ResolveImage(providerURL string) string {
	rr.mu.RLock()
	if local, ok := rr.mappings[providerURL]; ok {
		rr.mu.RUnlock()
		return local
	}
	rr.mu.RUnlock()

	local := stripECRPrefix(providerURL)

	rr.mu.Lock()
	rr.mappings[providerURL] = local
	rr.mu.Unlock()

	return local
}

// MapImage stores a custom mapping from provider URL to local image name.
func (rr *RegistryRuntime) MapImage(providerURL, localName string) {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	rr.mappings[providerURL] = localName
}

// GetLocalName returns the local name for a provider URL, or empty string if not mapped.
func (rr *RegistryRuntime) GetLocalName(providerURL string) string {
	rr.mu.RLock()
	defer rr.mu.RUnlock()
	return rr.mappings[providerURL]
}

// ImageExists checks if a Docker image exists locally.
func (rr *RegistryRuntime) ImageExists(name string) bool {
	err := exec.Command("docker", "image", "inspect", name).Run()
	return err == nil
}

// stripECRPrefix removes the ECR URL prefix.
// 123456789012.dkr.ecr.us-east-1.amazonaws.com/my-repo:tag -> my-repo:tag
func stripECRPrefix(url string) string {
	// Match pattern: {account}.dkr.ecr.{region}.amazonaws.com/{repo}:{tag}
	idx := strings.Index(url, ".dkr.ecr.")
	if idx == -1 {
		return url
	}

	suffix := url[idx:]
	slashIdx := strings.Index(suffix, "/")
	if slashIdx == -1 {
		return url
	}

	repoTag := suffix[slashIdx+1:]
	if repoTag == "" {
		return url
	}

	// If no tag, add :latest
	if !strings.Contains(repoTag, ":") {
		repoTag += ":latest"
	}

	return repoTag
}

// FormatECRURL creates an ECR URL from account, region, and repo name.
func FormatECRURL(accountID, region, repoName, tag string) string {
	if tag == "" {
		tag = "latest"
	}
	return fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s:%s", accountID, region, repoName, tag)
}
