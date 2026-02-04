package runtime

import (
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

type RuntimeManager struct {
	LBPorts    *PortAllocator
	AppPorts   *PortAllocator
	Storage    *StorageRuntime
	Tables     *TableRuntime
	Registry   *RegistryRuntime
	Builder    *BuildRuntime
	Containers *ContainerRuntime
	LB         *LBRuntime
	Config     *core.Config
	docker     bool
	stopLoop   chan struct{}
	loopDone   chan struct{}
	logSince   map[string]time.Time
}

func NewRuntimeManager(cfg *core.Config) *RuntimeManager {
	rm := &RuntimeManager{
		LBPorts:  NewPortAllocator(cfg.LBPortStart, cfg.LBPortEnd),
		AppPorts: NewPortAllocator(cfg.AppPortStart, cfg.AppPortEnd),
		Storage:  NewStorageRuntime(cfg.DataDir),
		Tables:   NewTableRuntime(cfg.SeedDir),
		Registry: NewRegistryRuntime(),
		Builder:    NewBuildRuntime(cfg.SourceDir, cfg.DockerHost),
		Containers: NewContainerRuntime(cfg.DockerHost, NewPortAllocator(cfg.AppPortStart, cfg.AppPortEnd)),
		LB:         NewLBRuntime(NewPortAllocator(cfg.LBPortStart, cfg.LBPortEnd)),
		Config:     cfg,
	}

	if !cfg.NoRuntime {
		rm.docker = detectDocker(cfg.DockerHost)
		if rm.docker {
			slog.Info("Docker available, runtime engine enabled")
		} else {
			slog.Warn("Docker not available, runtime engine disabled")
		}
	} else {
		slog.Info("Runtime engine disabled via --no-runtime")
	}

	return rm
}

func (rm *RuntimeManager) DockerAvailable() bool {
	return rm.docker
}

func (rm *RuntimeManager) CreateLoadBalancer(r *core.Resource, s core.ResourceStore) error {
	if !rm.docker {
		return nil
	}
	return rm.LB.CreateLoadBalancer(r, s)
}

func (rm *RuntimeManager) DeleteLoadBalancer(r *core.Resource) error {
	if !rm.docker {
		return nil
	}
	return rm.LB.DeleteLoadBalancer(r)
}

func (rm *RuntimeManager) ConfigureListener(r *core.Resource, s core.ResourceStore) error {
	if !rm.docker {
		return nil
	}
	return rm.LB.ConfigureListener(r, s)
}

func (rm *RuntimeManager) CreateTable(r *core.Resource) error {
	name, _ := r.Spec["Name"].(string)
	hashKey, _ := r.Spec["HashKey"].(string)
	rangeKey, _ := r.Spec["RangeKey"].(string)
	rm.Tables.CreateTable(name, hashKey, rangeKey)
	return nil
}

func (rm *RuntimeManager) DeleteTable(r *core.Resource) error {
	name, _ := r.Spec["Name"].(string)
	rm.Tables.DeleteTable(name)
	return nil
}

// Shutdown performs graceful shutdown of all runtime resources.
// Sequence: (1) stop status loop, (2) stop LB proxies, (3) stop+remove containers,
// (4) remove Docker networks, (5) flush table data.
func (rm *RuntimeManager) Shutdown(store core.ResourceStore) {
	slog.Info("runtime shutdown starting")

	// 1. Stop status loop
	rm.StopStatusLoop()

	if !rm.docker {
		slog.Info("runtime shutdown complete (no Docker)")
		return
	}

	// 2. Stop all LB proxies
	rm.LB.ShutdownAll()

	// 3. Stop and remove all containers for each service
	services := store.List("container-service")
	for _, svc := range services {
		serviceName, _ := svc.Spec["Name"].(string)
		if serviceName == "" {
			continue
		}
		containers := rm.findServiceContainers(serviceName)
		for _, id := range containers {
			// Release allocated ports
			if info, err := rm.Containers.InspectContainer(id); err == nil {
				for _, hostPort := range info.Ports {
					rm.Containers.ReleaseHostPort(hostPort)
				}
			}
			if err := rm.Containers.StopContainer(id, 10); err != nil {
				slog.Warn("shutdown: failed to stop container", "id", id, "error", err)
			}
			if err := rm.Containers.RemoveContainer(id); err != nil {
				slog.Warn("shutdown: failed to remove container", "id", id, "error", err)
			}
		}
	}

	// 4. Remove Docker networks
	networks := store.List("network")
	for _, net := range networks {
		name := fmt.Sprintf("cotton-%s", net.ID)
		cmd := rm.dockerCmd("network", "rm", name)
		if out, err := cmd.CombinedOutput(); err != nil {
			slog.Warn("shutdown: failed to remove network", "name", name, "error", err, "output", string(out))
		} else {
			slog.Info("shutdown: removed network", "name", name)
		}
	}

	slog.Info("runtime shutdown complete")
}

// CleanupOrphans removes any leftover Docker containers and networks with the cotton- prefix.
// If ForceRebuild is set, also removes cotton-* images.
func (rm *RuntimeManager) CleanupOrphans() {
	if !rm.docker {
		return
	}

	// Remove orphaned containers (only those with cotton.service label, i.e. managed by runtime)
	cmd := rm.dockerCmd("ps", "-a", "-q", "--filter", "label=cotton.service")
	output, err := cmd.Output()
	if err == nil {
		ids := strings.TrimSpace(string(output))
		if ids != "" {
			for _, id := range strings.Split(ids, "\n") {
				id = strings.TrimSpace(id)
				if id == "" {
					continue
				}
				slog.Info("cleaning orphaned container", "id", id)
				rm.dockerCmd("rm", "-f", id).Run()
			}
		}
	}

	// Remove orphaned networks
	cmd = rm.dockerCmd("network", "ls", "--filter", "name=cotton-", "--format", "{{.Name}}")
	output, err = cmd.Output()
	if err == nil {
		names := strings.TrimSpace(string(output))
		if names != "" {
			for _, name := range strings.Split(names, "\n") {
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				slog.Info("cleaning orphaned network", "name", name)
				rm.dockerCmd("network", "rm", name).Run()
			}
		}
	}

	// Remove cotton-* images if ForceRebuild
	if rm.Config.ForceRebuild {
		cmd = rm.dockerCmd("images", "--filter", "reference=cotton-*", "-q")
		output, err = cmd.Output()
		if err == nil {
			ids := strings.TrimSpace(string(output))
			if ids != "" {
				for _, id := range strings.Split(ids, "\n") {
					id = strings.TrimSpace(id)
					if id == "" {
						continue
					}
					slog.Info("removing cached image", "id", id)
					rm.dockerCmd("rmi", "-f", id).Run()
				}
			}
		}
	}
}

func (rm *RuntimeManager) dockerCmd(args ...string) *exec.Cmd {
	cmd := exec.Command("docker", args...)
	if rm.Config.DockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+rm.Config.DockerHost)
	}
	return cmd
}

func detectDocker(dockerHost string) bool {
	cmd := exec.Command("docker", "info")
	if dockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+dockerHost)
	}
	return cmd.Run() == nil
}

// NoOpRuntime is used when --no-runtime is set or Docker is unavailable.
type NoOpRuntime struct{}

func (n *NoOpRuntime) CreateNetwork(r *core.Resource) error                              { return nil }
func (n *NoOpRuntime) DeleteNetwork(r *core.Resource) error                              { return nil }
func (n *NoOpRuntime) StartService(r *core.Resource, s core.ResourceStore) error         { return nil }
func (n *NoOpRuntime) ReconcileService(r *core.Resource, s core.ResourceStore) error     { return nil }
func (n *NoOpRuntime) StopService(r *core.Resource, s core.ResourceStore) error          { return nil }
func (n *NoOpRuntime) CreateLoadBalancer(r *core.Resource, s core.ResourceStore) error  { return nil }
func (n *NoOpRuntime) DeleteLoadBalancer(r *core.Resource) error                         { return nil }
func (n *NoOpRuntime) ConfigureListener(r *core.Resource, s core.ResourceStore) error    { return nil }
func (n *NoOpRuntime) CreateTable(r *core.Resource) error                                { return nil }
func (n *NoOpRuntime) DeleteTable(r *core.Resource) error                                { return nil }
