package runtime

import (
	"fmt"
	"log/slog"
	"os/exec"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func (rm *RuntimeManager) CreateNetwork(r *core.Resource) error {
	if !rm.docker {
		return nil
	}

	cidr, _ := r.Spec["CIDRBlock"].(string)
	name := fmt.Sprintf("cotton-%s", r.ID)

	cmd := exec.Command("docker", "network", "create",
		"--driver", "bridge",
		"--subnet", cidr,
		name,
	)
	if rm.Config.DockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+rm.Config.DockerHost)
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker network create %s: %s: %w", name, string(out), err)
	}

	// Get gateway IP for container-to-host communication
	inspectCmd := rm.dockerCmd("network", "inspect", name, "--format", "{{range .IPAM.Config}}{{.Gateway}}{{end}}")
	gatewayOut, err := inspectCmd.Output()
	if err != nil {
		slog.Warn("failed to get network gateway", "name", name, "error", err)
	} else {
		if r.Outputs == nil {
			r.Outputs = make(map[string]any)
		}
		r.Outputs["GatewayIP"] = strings.TrimSpace(string(gatewayOut))
	}

	slog.Info("created Docker network", "name", name, "subnet", cidr, "gateway", r.Outputs["GatewayIP"])
	return nil
}

func (rm *RuntimeManager) DeleteNetwork(r *core.Resource) error {
	if !rm.docker {
		return nil
	}

	name := fmt.Sprintf("cotton-%s", r.ID)

	cmd := exec.Command("docker", "network", "rm", name)
	if rm.Config.DockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+rm.Config.DockerHost)
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		slog.Warn("failed to delete Docker network", "name", name, "error", err, "output", string(out))
		return nil // error tolerance on delete
	}

	slog.Info("deleted Docker network", "name", name)
	return nil
}
