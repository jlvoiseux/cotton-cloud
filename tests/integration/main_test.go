package integration

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	code := m.Run()
	// Safety-net: force-clean any cotton- Docker resources left by tests
	if out, err := exec.Command("docker", "ps", "-a", "-q", "--filter", "name=cotton-").Output(); err == nil {
		if ids := strings.TrimSpace(string(out)); ids != "" {
			for _, id := range strings.Split(ids, "\n") {
				exec.Command("docker", "rm", "-f", id).Run()
			}
		}
	}
	if out, err := exec.Command("docker", "network", "ls", "--filter", "name=cotton-", "--format", "{{.Name}}").Output(); err == nil {
		if names := strings.TrimSpace(string(out)); names != "" {
			for _, name := range strings.Split(names, "\n") {
				exec.Command("docker", "network", "rm", name).Run()
			}
		}
	}
	os.Exit(code)
}
