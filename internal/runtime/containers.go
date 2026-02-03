package runtime

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"
	"strings"
)

type ContainerRuntime struct {
	dockerHost string
	ports      *PortAllocator
}

func NewContainerRuntime(dockerHost string, ports *PortAllocator) *ContainerRuntime {
	return &ContainerRuntime{
		dockerHost: dockerHost,
		ports:      ports,
	}
}

type ContainerInfo struct {
	ID        string
	NetworkIP string
	Ports     map[int]int // containerPort -> hostPort
	State     string
	Env       []string
}

// CreateContainer creates a Docker container with the given configuration.
func (cr *ContainerRuntime) CreateContainer(name, image, network string, portMappings map[int]int, env map[string]string, labels map[string]string, cmd ...string) (string, error) {
	args := []string{"create", "--name", name}

	if network != "" {
		args = append(args, "--network", network)
	}

	for containerPort, hostPort := range portMappings {
		args = append(args, "-p", fmt.Sprintf("%d:%d", hostPort, containerPort))
	}

	for k, v := range env {
		args = append(args, "-e", fmt.Sprintf("%s=%s", k, v))
	}

	for k, v := range labels {
		args = append(args, "--label", fmt.Sprintf("%s=%s", k, v))
	}

	// Restart policy
	args = append(args, "--restart", "on-failure:3")

	// Log driver override
	args = append(args, "--log-driver", "json-file")

	// Extra host for container-to-host networking
	if runtime.GOOS == "linux" {
		args = append(args, "--add-host", "host.docker.internal:host-gateway")
	}

	args = append(args, image)
	args = append(args, cmd...)

	dockerCmd := cr.dockerCmd(args...)
	output, err := dockerCmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker create %s: %s: %w", name, string(output), err)
	}

	containerID := strings.TrimSpace(string(output))
	slog.Info("created container", "name", name, "id", containerID[:12])
	return containerID, nil
}

// StartContainer starts a previously created container.
func (cr *ContainerRuntime) StartContainer(id string) error {
	cmd := cr.dockerCmd("start", id)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker start %s: %s: %w", id, string(output), err)
	}
	return nil
}

// StopContainer stops a running container with a timeout.
func (cr *ContainerRuntime) StopContainer(id string, timeout int) error {
	cmd := cr.dockerCmd("stop", "-t", fmt.Sprintf("%d", timeout), id)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker stop %s: %s: %w", id, string(output), err)
	}
	return nil
}

// RemoveContainer removes a container.
func (cr *ContainerRuntime) RemoveContainer(id string) error {
	cmd := cr.dockerCmd("rm", "-f", id)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker rm %s: %s: %w", id, string(output), err)
	}
	return nil
}

// InspectContainer returns info about a container.
func (cr *ContainerRuntime) InspectContainer(id string) (*ContainerInfo, error) {
	cmd := cr.dockerCmd("inspect", id)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker inspect %s: %w", id, err)
	}

	var containers []map[string]any
	if err := json.Unmarshal(output, &containers); err != nil {
		return nil, fmt.Errorf("parse inspect output: %w", err)
	}
	if len(containers) == 0 {
		return nil, fmt.Errorf("container not found: %s", id)
	}

	c := containers[0]
	info := &ContainerInfo{
		ID:    id,
		Ports: make(map[int]int),
	}

	// State
	if state, ok := c["State"].(map[string]any); ok {
		info.State, _ = state["Status"].(string)
	}

	// Network IP
	if networkSettings, ok := c["NetworkSettings"].(map[string]any); ok {
		if networks, ok := networkSettings["Networks"].(map[string]any); ok {
			for _, netInfo := range networks {
				if ni, ok := netInfo.(map[string]any); ok {
					if ip, ok := ni["IPAddress"].(string); ok && ip != "" {
						info.NetworkIP = ip
						break
					}
				}
			}
		}
		// Port bindings
		if ports, ok := networkSettings["Ports"].(map[string]any); ok {
			for portProto, bindings := range ports {
				containerPort := 0
				fmt.Sscanf(portProto, "%d", &containerPort)
				if bindList, ok := bindings.([]any); ok && len(bindList) > 0 {
					if bind, ok := bindList[0].(map[string]any); ok {
						hostPort := 0
						if hp, ok := bind["HostPort"].(string); ok {
							fmt.Sscanf(hp, "%d", &hostPort)
						}
						if containerPort > 0 && hostPort > 0 {
							info.Ports[containerPort] = hostPort
						}
					}
				}
			}
		}
	}

	// Env
	if config, ok := c["Config"].(map[string]any); ok {
		if envs, ok := config["Env"].([]any); ok {
			for _, e := range envs {
				if es, ok := e.(string); ok {
					info.Env = append(info.Env, es)
				}
			}
		}
	}

	return info, nil
}

// ContainerLogs returns logs from a container since the given timestamp.
// The since parameter is an RFC3339 timestamp or duration (e.g. "5s").
func (cr *ContainerRuntime) ContainerLogs(id, since string) (string, error) {
	args := []string{"logs"}
	if since != "" {
		args = append(args, "--since="+since)
	}
	args = append(args, id)

	cmd := cr.dockerCmd(args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker logs %s: %s: %w", id, string(output), err)
	}
	return string(output), nil
}

// AllocateHostPort allocates a host port from the port pool.
func (cr *ContainerRuntime) AllocateHostPort(name string) (int, error) {
	return cr.ports.Allocate(name)
}

// ReleaseHostPort releases a previously allocated host port.
func (cr *ContainerRuntime) ReleaseHostPort(port int) {
	cr.ports.Release(port)
}

func (cr *ContainerRuntime) dockerCmd(args ...string) *exec.Cmd {
	cmd := exec.Command("docker", args...)
	if cr.dockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+cr.dockerHost)
	}
	return cmd
}
