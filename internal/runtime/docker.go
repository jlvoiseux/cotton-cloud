// Package runtime is the thin layer Cotton Cloud drives the machine through:
// Docker for networks and service containers, k3d for Kubernetes clusters.
// Reconcilers depend on the interfaces here so tests can use fakes.
package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	k3ddocker "github.com/k3d-io/k3d/v5/pkg/runtimes/docker"
)

// Labels put on everything Cotton Cloud creates, so it can find (and clean
// up) its own objects and nothing else.
const (
	LabelInstance = "cotton.cloud/instance"
	LabelManaged  = "cotton.cloud/managed"
	LabelKind     = "cotton.cloud/kind"
	LabelID       = "cotton.cloud/id"
	labelSpecHash = "cotton.cloud/spec-hash"
)

// ManagedLabels returns the labels for an object's runtime resources.
func ManagedLabels(instance, kind, id string) map[string]string {
	return map[string]string{LabelManaged: "true", LabelInstance: instance, LabelKind: kind, LabelID: id}
}

type Port struct {
	HostIP        string // default 127.0.0.1: services are for this Mac only
	HostPort      int    // 0 picks a free port
	ContainerPort int
	Protocol      string // tcp (default) or udp
}

type ContainerSpec struct {
	Name    string
	Image   string
	Cmd     []string
	Env     []string
	Labels  map[string]string
	Network string   // network to create the container on
	Aliases []string // DNS names on that network
	Ports   []Port
	Mounts  []string // "volume:/path" (named volume) or "/host/path:/path[:ro]"
}

// hash identifies the spec; a container whose spec changed is recreated.
func (s ContainerSpec) hash() string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

type Container struct {
	Name     string
	Running  bool
	Networks map[string]string // network name -> IP
	Ports    map[string]int    // "5432/tcp" -> host port
	Labels   map[string]string
}

// HostPort returns the host port published for a container port.
func (c *Container) HostPort(containerPort int, proto string) int {
	if proto == "" {
		proto = "tcp"
	}
	return c.Ports[fmt.Sprintf("%d/%s", containerPort, proto)]
}

type Docker interface {
	EnsureNetwork(ctx context.Context, name string, labels map[string]string) error
	RemoveNetwork(ctx context.Context, name string) error
	// EnsureContainer creates the container if missing, recreates it if its
	// spec changed (named volumes survive), and starts it if stopped.
	EnsureContainer(ctx context.Context, spec ContainerSpec) (*Container, error)
	// InspectContainer returns nil, nil when the container does not exist.
	InspectContainer(ctx context.Context, name string) (*Container, error)
	RemoveContainer(ctx context.Context, name string) error
	// StopContainer stops a container if it exists and runs.
	StopContainer(ctx context.Context, name string) error
	// Connect attaches a container to a network, if not attached already.
	Connect(ctx context.Context, network, container string, aliases []string) error
	Disconnect(ctx context.Context, network, container string) error
	RemoveVolume(ctx context.Context, name string) error
	// ListVolumes lists the volumes whose names start with prefix. Volumes
	// created by mounting carry no labels, so they are found by name.
	ListVolumes(ctx context.Context, prefix string) ([]string, error)
	// ListManaged lists the containers carrying all the given labels.
	ListManaged(ctx context.Context, labels map[string]string) ([]string, error)
	// ListNetworks lists the networks carrying all the given labels.
	ListNetworks(ctx context.Context, labels map[string]string) ([]string, error)
	// Exec runs a command in a running container and returns its exit code
	// and combined output.
	Exec(ctx context.Context, container string, cmd []string) (int, string, error)
	// Stats samples the containers whose names start with one of prefixes.
	Stats(ctx context.Context, prefixes []string) ([]ContainerStats, error)
}

type dockerClient struct {
	c client.APIClient
}

// NewDocker connects to the Docker daemon the way the docker CLI (and k3d)
// does, following DOCKER_HOST and the current Docker context.
func NewDocker() (Docker, error) {
	c, err := k3ddocker.GetDockerClient()
	if err != nil {
		return nil, fmt.Errorf("connect to docker: %w", err)
	}
	return &dockerClient{c: c}, nil
}

func (d *dockerClient) EnsureNetwork(ctx context.Context, name string, labels map[string]string) error {
	if _, err := d.c.NetworkInspect(ctx, name, network.InspectOptions{}); err == nil {
		return nil
	} else if !client.IsErrNotFound(err) {
		return err
	}
	_, err := d.c.NetworkCreate(ctx, name, network.CreateOptions{Driver: "bridge", Labels: labels})
	if err != nil && strings.Contains(err.Error(), "already exists") {
		return nil
	}
	return err
}

func (d *dockerClient) RemoveNetwork(ctx context.Context, name string) error {
	err := d.c.NetworkRemove(ctx, name)
	if client.IsErrNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerClient) EnsureContainer(ctx context.Context, spec ContainerSpec) (*Container, error) {
	hash := spec.hash()
	existing, err := d.InspectContainer(ctx, spec.Name)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Labels[labelSpecHash] != hash {
		slog.Info("container spec changed, recreating", "container", spec.Name)
		if err := d.RemoveContainer(ctx, spec.Name); err != nil {
			return nil, err
		}
		existing = nil
	}
	if existing == nil {
		if err := d.create(ctx, spec, hash); err != nil {
			return nil, err
		}
	}
	if existing == nil || !existing.Running {
		if err := d.c.ContainerStart(ctx, spec.Name, container.StartOptions{}); err != nil {
			return nil, fmt.Errorf("start %s: %w", spec.Name, err)
		}
	}
	return d.InspectContainer(ctx, spec.Name)
}

func (d *dockerClient) create(ctx context.Context, spec ContainerSpec, hash string) error {
	if err := d.ensureImage(ctx, spec.Image); err != nil {
		return err
	}
	labels := map[string]string{labelSpecHash: hash}
	for k, v := range spec.Labels {
		labels[k] = v
	}
	exposed := nat.PortSet{}
	bindings := nat.PortMap{}
	for _, p := range spec.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		hostIP := p.HostIP
		if hostIP == "" {
			hostIP = "127.0.0.1"
		}
		port := nat.Port(fmt.Sprintf("%d/%s", p.ContainerPort, proto))
		exposed[port] = struct{}{}
		hostPort := ""
		if p.HostPort != 0 {
			hostPort = strconv.Itoa(p.HostPort)
		}
		bindings[port] = append(bindings[port], nat.PortBinding{HostIP: hostIP, HostPort: hostPort})
	}
	cfg := &container.Config{
		Image:        spec.Image,
		Cmd:          spec.Cmd,
		Env:          spec.Env,
		Labels:       labels,
		ExposedPorts: exposed,
	}
	hostCfg := &container.HostConfig{
		Binds:         spec.Mounts,
		PortBindings:  bindings,
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		ExtraHosts:    []string{"host.docker.internal:host-gateway"},
	}
	netCfg := &network.NetworkingConfig{}
	if spec.Network != "" {
		netCfg.EndpointsConfig = map[string]*network.EndpointSettings{
			spec.Network: {Aliases: spec.Aliases},
		}
	}
	_, err := d.c.ContainerCreate(ctx, cfg, hostCfg, netCfg, nil, spec.Name)
	if err != nil {
		return fmt.Errorf("create %s: %w", spec.Name, err)
	}
	slog.Info("container created", "container", spec.Name, "image", spec.Image)
	return nil
}

func (d *dockerClient) ensureImage(ctx context.Context, ref string) error {
	if _, err := d.c.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	slog.Info("pulling image", "image", ref)
	rc, err := d.c.ImagePull(ctx, ref, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("pull %s: %w", ref, err)
	}
	defer rc.Close()
	// The pull only completes once the progress stream is drained; errors
	// arrive inside it.
	dec := json.NewDecoder(rc)
	for {
		var msg struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&msg); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("pull %s: %w", ref, err)
		}
		if msg.Error != "" {
			return fmt.Errorf("pull %s: %s", ref, msg.Error)
		}
	}
}

func (d *dockerClient) InspectContainer(ctx context.Context, name string) (*Container, error) {
	info, err := d.c.ContainerInspect(ctx, name)
	if client.IsErrNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c := &Container{
		Name:     strings.TrimPrefix(info.Name, "/"),
		Running:  info.State != nil && info.State.Running,
		Networks: map[string]string{},
		Ports:    map[string]int{},
		Labels:   info.Config.Labels,
	}
	if info.NetworkSettings != nil {
		for name, ep := range info.NetworkSettings.Networks {
			c.Networks[name] = ep.IPAddress
		}
		for port, bindings := range info.NetworkSettings.Ports {
			for _, b := range bindings {
				if p, err := strconv.Atoi(b.HostPort); err == nil {
					c.Ports[string(port)] = p
					break
				}
			}
		}
	}
	return c, nil
}

func (d *dockerClient) RemoveContainer(ctx context.Context, name string) error {
	err := d.c.ContainerRemove(ctx, name, container.RemoveOptions{Force: true})
	if client.IsErrNotFound(err) {
		return nil
	}
	if err == nil {
		slog.Info("container removed", "container", name)
	}
	return err
}

func (d *dockerClient) StopContainer(ctx context.Context, name string) error {
	c, err := d.InspectContainer(ctx, name)
	if err != nil || c == nil || !c.Running {
		return err
	}
	if err := d.c.ContainerStop(ctx, name, container.StopOptions{}); err != nil && !client.IsErrNotFound(err) {
		return err
	}
	slog.Info("container stopped", "container", name)
	return nil
}

func (d *dockerClient) Connect(ctx context.Context, net, ctr string, aliases []string) error {
	err := d.c.NetworkConnect(ctx, net, ctr, &network.EndpointSettings{Aliases: aliases})
	if err != nil && (strings.Contains(err.Error(), "already exists") || strings.Contains(err.Error(), "already attached")) {
		return nil
	}
	return err
}

func (d *dockerClient) Disconnect(ctx context.Context, net, ctr string) error {
	err := d.c.NetworkDisconnect(ctx, net, ctr, true)
	if err != nil && (client.IsErrNotFound(err) || strings.Contains(err.Error(), "is not connected")) {
		return nil
	}
	return err
}

func (d *dockerClient) RemoveVolume(ctx context.Context, name string) error {
	err := d.c.VolumeRemove(ctx, name, true)
	if client.IsErrNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerClient) ListVolumes(ctx context.Context, prefix string) ([]string, error) {
	resp, err := d.c.VolumeList(ctx, volume.ListOptions{Filters: filters.NewArgs(filters.Arg("name", prefix))})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, v := range resp.Volumes {
		// The name filter matches substrings.
		if strings.HasPrefix(v.Name, prefix) {
			names = append(names, v.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (d *dockerClient) ListManaged(ctx context.Context, labels map[string]string) ([]string, error) {
	f := filters.NewArgs()
	for k, v := range labels {
		f.Add("label", k+"="+v)
	}
	list, err := d.c.ContainerList(ctx, container.ListOptions{All: true, Filters: f})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, c := range list {
		if len(c.Names) > 0 {
			names = append(names, strings.TrimPrefix(c.Names[0], "/"))
		}
	}
	sort.Strings(names)
	return names, nil
}

func (d *dockerClient) ListNetworks(ctx context.Context, labels map[string]string) ([]string, error) {
	f := filters.NewArgs()
	for k, v := range labels {
		f.Add("label", k+"="+v)
	}
	list, err := d.c.NetworkList(ctx, network.ListOptions{Filters: f})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range list {
		names = append(names, n.Name)
	}
	sort.Strings(names)
	return names, nil
}

func (d *dockerClient) Exec(ctx context.Context, name string, cmd []string) (int, string, error) {
	created, err := d.c.ContainerExecCreate(ctx, name, container.ExecOptions{Cmd: cmd, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return 0, "", fmt.Errorf("exec in %s: %w", name, err)
	}
	attached, err := d.c.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return 0, "", fmt.Errorf("exec in %s: %w", name, err)
	}
	defer attached.Close()
	var out strings.Builder
	if _, err := stdcopy.StdCopy(&out, &out, attached.Reader); err != nil {
		return 0, "", fmt.Errorf("exec in %s: %w", name, err)
	}
	info, err := d.c.ContainerExecInspect(ctx, created.ID)
	if err != nil {
		return 0, "", fmt.Errorf("exec in %s: %w", name, err)
	}
	return info.ExitCode, out.String(), nil
}
