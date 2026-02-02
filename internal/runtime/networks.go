package runtime

import (
	"fmt"
	"log/slog"
	"os/exec"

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

	slog.Info("created Docker network", "name", name, "subnet", cidr)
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
