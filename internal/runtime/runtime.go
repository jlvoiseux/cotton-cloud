package runtime

import (
	"log/slog"
	"os/exec"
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

func (rm *RuntimeManager) CreateLoadBalancer(r *core.Resource) error {
	if !rm.docker {
		return nil
	}
	return rm.LB.CreateLoadBalancer(r)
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
func (n *NoOpRuntime) CreateLoadBalancer(r *core.Resource) error                         { return nil }
func (n *NoOpRuntime) DeleteLoadBalancer(r *core.Resource) error                         { return nil }
func (n *NoOpRuntime) ConfigureListener(r *core.Resource, s core.ResourceStore) error    { return nil }
func (n *NoOpRuntime) CreateTable(r *core.Resource) error                                { return nil }
func (n *NoOpRuntime) DeleteTable(r *core.Resource) error                                { return nil }
