// Package runtime is the thin layer Cotton Cloud drives the machine through:
// Docker for networks and service containers, k3d for Kubernetes clusters.
// Reconcilers depend on the interfaces here so tests can use fakes.
package runtime

import (
	"archive/tar"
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

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types"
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

// Port publishes a container port on the Mac's 127.0.0.1: services are for
// this Mac only.
type Port struct {
	HostPort      int // 0 picks a free port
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
	// Memory caps the container in bytes, 0 for none.
	Memory int64 `json:",omitempty"`
	// CPUs is a CPU quota in cores, 0 for none.
	CPUs float64 `json:",omitempty"`
	// Entrypoint replaces the image's, if set.
	Entrypoint []string `json:",omitempty"`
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
	// Aliases are the container's DNS names on each network, as given
	// (Docker's own names, such as the short ID, left out).
	Aliases map[string][]string
	Ports   map[string]int // "5432/tcp" -> host port
	Labels  map[string]string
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
	// NetworkContainers lists the containers attached to a network (none
	// when it does not exist).
	NetworkContainers(ctx context.Context, network string) ([]string, error)
	// NetworkSubnets lists a network's subnets, in CIDR notation (none when
	// it does not exist).
	NetworkSubnets(ctx context.Context, network string) ([]string, error)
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
	// VM describes the machine Docker runs on (the OrbStack or Docker Desktop VM).
	VM(ctx context.Context) (VM, error)
	// DiskUsage measures volumes and images. It can take seconds.
	DiskUsage(ctx context.Context) (DiskUsage, error)
	// RunOnce runs a container to completion and removes it, returning
	// its exit code and output.
	RunOnce(ctx context.Context, spec ContainerSpec) (int, string, error)
	// CopyFrom writes the file at path in a container to w.
	CopyFrom(ctx context.Context, container, path string, w io.Writer) error
	// CopyTo writes r (size bytes) to dir/name in a container.
	CopyTo(ctx context.Context, container, dir, name string, r io.Reader, size int64) error
	// StartContainer starts an existing, stopped container.
	StartContainer(ctx context.Context, name string) error
}

// VM is the Docker host's capacity.
type VM struct {
	MemBytes int64
	CPUs     int
}

// DiskUsage is what Docker's data takes on the VM's disk.
type DiskUsage struct {
	Volumes     map[string]int64 // name -> bytes
	ImagesBytes int64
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
	} else if !cerrdefs.IsNotFound(err) {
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
	if cerrdefs.IsNotFound(err) {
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
		if err := d.create(ctx, spec, hash, container.RestartPolicyUnlessStopped); err != nil {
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

func (d *dockerClient) create(ctx context.Context, spec ContainerSpec, hash string, restart container.RestartPolicyMode) error {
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
		port := nat.Port(fmt.Sprintf("%d/%s", p.ContainerPort, proto))
		exposed[port] = struct{}{}
		hostPort := ""
		if p.HostPort != 0 {
			hostPort = strconv.Itoa(p.HostPort)
		}
		bindings[port] = append(bindings[port], nat.PortBinding{HostIP: "127.0.0.1", HostPort: hostPort})
	}
	cfg := &container.Config{
		Image:        spec.Image,
		Entrypoint:   spec.Entrypoint,
		Cmd:          spec.Cmd,
		Env:          spec.Env,
		Labels:       labels,
		ExposedPorts: exposed,
	}
	hostCfg := &container.HostConfig{
		Binds:         spec.Mounts,
		PortBindings:  bindings,
		RestartPolicy: container.RestartPolicy{Name: restart},
		ExtraHosts:    []string{"host.docker.internal:host-gateway"},
		Resources:     container.Resources{Memory: spec.Memory, NanoCPUs: int64(spec.CPUs * 1e9)},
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
	return drainPull(ref, rc)
}

// drainPull reads a pull's progress stream: the pull only completes once
// it is drained, and errors arrive inside it.
func drainPull(ref string, rc io.ReadCloser) error {
	defer rc.Close()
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
	if cerrdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c := &Container{
		Name:     strings.TrimPrefix(info.Name, "/"),
		Running:  info.State != nil && info.State.Running,
		Networks: map[string]string{},
		Aliases:  map[string][]string{},
		Ports:    map[string]int{},
		Labels:   info.Config.Labels,
	}
	if info.NetworkSettings != nil {
		for name, ep := range info.NetworkSettings.Networks {
			c.Networks[name] = ep.IPAddress
			for _, a := range ep.Aliases {
				if a != c.Name && (info.Config == nil || a != info.Config.Hostname) && !strings.HasPrefix(info.ID, a) {
					c.Aliases[name] = append(c.Aliases[name], a)
				}
			}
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

// RemoveContainer removes a container with its anonymous volumes (mongo's
// image declares one we do not mount); named ones stay.
func (d *dockerClient) RemoveContainer(ctx context.Context, name string) error {
	err := d.c.ContainerRemove(ctx, name, container.RemoveOptions{Force: true, RemoveVolumes: true})
	if cerrdefs.IsNotFound(err) {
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
	if err := d.c.ContainerStop(ctx, name, container.StopOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
		return err
	}
	slog.Info("container stopped", "container", name)
	return nil
}

func (d *dockerClient) Connect(ctx context.Context, net, ctr string, aliases []string) error {
	// The container's own network keeps the default route. At equal priority
	// the first network by name has it, and the names hold random VPC IDs: a
	// peered node would answer its published ports or not by chance.
	err := d.c.NetworkConnect(ctx, net, ctr, &network.EndpointSettings{Aliases: aliases, GwPriority: -1})
	if err != nil && (strings.Contains(err.Error(), "already exists") || strings.Contains(err.Error(), "already attached")) {
		return nil
	}
	return err
}

func (d *dockerClient) Disconnect(ctx context.Context, net, ctr string) error {
	err := d.c.NetworkDisconnect(ctx, net, ctr, true)
	if err != nil && (cerrdefs.IsNotFound(err) || strings.Contains(err.Error(), "is not connected")) {
		return nil
	}
	return err
}

func (d *dockerClient) NetworkContainers(ctx context.Context, name string) ([]string, error) {
	n, err := d.c.NetworkInspect(ctx, name, network.InspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range n.Containers {
		out = append(out, c.Name)
	}
	sort.Strings(out)
	return out, nil
}

func (d *dockerClient) NetworkSubnets(ctx context.Context, name string) ([]string, error) {
	n, err := d.c.NetworkInspect(ctx, name, network.InspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range n.IPAM.Config {
		out = append(out, c.Subnet)
	}
	return out, nil
}

func (d *dockerClient) RemoveVolume(ctx context.Context, name string) error {
	err := d.c.VolumeRemove(ctx, name, true)
	if cerrdefs.IsNotFound(err) {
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
	// The attached stream does not follow ctx: a command that hangs would
	// hold its reconciler forever.
	defer context.AfterFunc(ctx, attached.Close)()
	var out strings.Builder
	_, err = stdcopy.StdCopy(&out, &out, attached.Reader)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return 0, "", fmt.Errorf("exec in %s: %w", name, err)
	}
	info, err := d.c.ContainerExecInspect(ctx, created.ID)
	if err != nil {
		return 0, "", fmt.Errorf("exec in %s: %w", name, err)
	}
	return info.ExitCode, out.String(), nil
}

func (d *dockerClient) VM(ctx context.Context) (VM, error) {
	info, err := d.c.Info(ctx)
	if err != nil {
		return VM{}, err
	}
	return VM{MemBytes: info.MemTotal, CPUs: info.NCPU}, nil
}

func (d *dockerClient) DiskUsage(ctx context.Context) (DiskUsage, error) {
	// Not containers: sizing every node's writable layer is slow.
	du, err := d.c.DiskUsage(ctx, types.DiskUsageOptions{Types: []types.DiskUsageObject{types.ImageObject, types.VolumeObject}})
	if err != nil {
		return DiskUsage{}, err
	}
	// Layers shared by several images are counted once.
	out := DiskUsage{ImagesBytes: du.LayersSize, Volumes: map[string]int64{}}
	for _, v := range du.Volumes {
		if v.UsageData != nil && v.UsageData.Size >= 0 {
			out.Volumes[v.Name] = v.UsageData.Size
		}
	}
	return out, nil
}

func (d *dockerClient) RunOnce(ctx context.Context, spec ContainerSpec) (int, string, error) {
	d.RemoveContainer(ctx, spec.Name)
	if err := d.create(ctx, spec, spec.hash(), container.RestartPolicyDisabled); err != nil {
		return 0, "", err
	}
	defer d.RemoveContainer(context.WithoutCancel(ctx), spec.Name)
	if err := d.c.ContainerStart(ctx, spec.Name, container.StartOptions{}); err != nil {
		return 0, "", fmt.Errorf("start %s: %w", spec.Name, err)
	}
	waitC, errC := d.c.ContainerWait(ctx, spec.Name, container.WaitConditionNotRunning)
	var code int
	select {
	case w := <-waitC:
		code = int(w.StatusCode)
	case err := <-errC:
		return 0, "", fmt.Errorf("wait for %s: %w", spec.Name, err)
	}
	logs, err := d.c.ContainerLogs(ctx, spec.Name, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return code, "", err
	}
	defer logs.Close()
	var out strings.Builder
	stdcopy.StdCopy(&out, &out, logs)
	return code, out.String(), nil
}

func (d *dockerClient) CopyFrom(ctx context.Context, ctr, path string, w io.Writer) error {
	rc, _, err := d.c.CopyFromContainer(ctx, ctr, path)
	if err != nil {
		return fmt.Errorf("copy %s from %s: %w", path, ctr, err)
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	for {
		h, err := tr.Next()
		if err != nil {
			return fmt.Errorf("copy %s from %s: %w", path, ctr, err)
		}
		if h.Typeflag == tar.TypeReg {
			_, err = io.Copy(w, tr)
			return err
		}
	}
}

func (d *dockerClient) CopyTo(ctx context.Context, ctr, dir, name string, r io.Reader, size int64) error {
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: size, Typeflag: tar.TypeReg})
		if err == nil {
			_, err = io.Copy(tw, r)
		}
		if err == nil {
			err = tw.Close()
		}
		pw.CloseWithError(err)
	}()
	err := d.c.CopyToContainer(ctx, ctr, dir, pr, container.CopyToContainerOptions{})
	// Unblocks the writer if Docker stopped reading early.
	pr.CloseWithError(err)
	if err != nil {
		return fmt.Errorf("copy %s to %s: %w", name, ctr, err)
	}
	return nil
}

func (d *dockerClient) StartContainer(ctx context.Context, name string) error {
	return d.c.ContainerStart(ctx, name, container.StartOptions{})
}
