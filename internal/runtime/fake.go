package runtime

import (
	"context"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"sync"
)

// FakeDocker is an in-memory Docker for reconciler tests.
type FakeDocker struct {
	mu         sync.Mutex
	Networks   map[string]map[string]string // name -> labels
	Containers map[string]*FakeContainer
	Volumes    map[string]bool
	nextPort   int
	// Fail, when set, makes every call fail with it (Docker is down).
	Fail error
	// ExecExit is the exit code of every Exec (0: success).
	ExecExit int
	// Execs records the commands run, per container.
	Execs map[string][][]string
	// ExecOutput is what Exec prints, keyed by the command's first word.
	ExecOutput map[string]string
	// ExecFunc, when set, answers Exec instead of ExecExit and ExecOutput.
	ExecFunc func(container string, cmd []string) (int, string)
	// FakeStats replaces what Stats reports for a container.
	FakeStats map[string]ContainerStats
	// FakeDisk is what DiskUsage reports; without volumes, every volume
	// is listed empty.
	FakeDisk DiskUsage
	// Pulled records PullPlatform: tag -> ref@platform.
	Pulled map[string]string
	// Runs records RunOnce.
	Runs []ContainerSpec
	// Files holds copied files, "container:/path" -> content.
	Files map[string][]byte
}

type FakeContainer struct {
	Spec     ContainerSpec
	Running  bool
	Networks map[string][]string // network -> aliases
	Ports    map[string]int
	Created  int // times (re)created
}

func NewFakeDocker() *FakeDocker {
	return &FakeDocker{
		Networks:   map[string]map[string]string{},
		Containers: map[string]*FakeContainer{},
		Volumes:    map[string]bool{},
		nextPort:   30000,
	}
}

func (f *FakeDocker) EnsureNetwork(ctx context.Context, name string, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if _, ok := f.Networks[name]; !ok {
		f.Networks[name] = labels
	}
	return nil
}

func (f *FakeDocker) RemoveNetwork(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	for n, c := range f.Containers {
		if _, ok := c.Networks[name]; ok {
			return fmt.Errorf("network %s has active endpoints (%s)", name, n)
		}
	}
	delete(f.Networks, name)
	return nil
}

func (f *FakeDocker) EnsureContainer(ctx context.Context, spec ContainerSpec) (*Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return nil, f.Fail
	}
	c, ok := f.Containers[spec.Name]
	if ok && c.Spec.hash() != spec.hash() {
		ok = false
	}
	if !ok {
		if spec.Network != "" {
			if _, exists := f.Networks[spec.Network]; !exists {
				return nil, fmt.Errorf("network %s not found", spec.Network)
			}
		}
		created := 1
		if old := f.Containers[spec.Name]; old != nil {
			created = old.Created + 1
		}
		c = &FakeContainer{Spec: spec, Networks: map[string][]string{}, Ports: map[string]int{}, Created: created}
		if spec.Network != "" {
			c.Networks[spec.Network] = spec.Aliases
		}
		for _, p := range spec.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "tcp"
			}
			hp := p.HostPort
			if hp == 0 {
				f.nextPort++
				hp = f.nextPort
			}
			c.Ports[fmt.Sprintf("%d/%s", p.ContainerPort, proto)] = hp
		}
		f.Containers[spec.Name] = c
		for _, m := range spec.Mounts {
			if src, _, _ := strings.Cut(m, ":"); !strings.HasPrefix(src, "/") {
				f.Volumes[src] = true
			}
		}
	}
	c.Running = true
	return f.inspect(spec.Name), nil
}

func (f *FakeDocker) InspectContainer(ctx context.Context, name string) (*Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return nil, f.Fail
	}
	return f.inspect(name), nil
}

func (f *FakeDocker) inspect(name string) *Container {
	c, ok := f.Containers[name]
	if !ok {
		return nil
	}
	out := &Container{Name: name, Running: c.Running, Networks: map[string]string{}, Aliases: map[string][]string{}, Ports: map[string]int{}, Labels: c.Spec.Labels}
	for n, aliases := range c.Networks {
		out.Networks[n] = "172.18.0.2"
		if len(aliases) > 0 {
			out.Aliases[n] = append([]string(nil), aliases...)
		}
	}
	for k, v := range c.Ports {
		out.Ports[k] = v
	}
	return out
}

func (f *FakeDocker) StopContainer(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if c, ok := f.Containers[name]; ok {
		c.Running = false
	}
	return nil
}

func (f *FakeDocker) RemoveContainer(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	delete(f.Containers, name)
	return nil
}

func (f *FakeDocker) Connect(ctx context.Context, network, container string, aliases []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	c, ok := f.Containers[container]
	if !ok {
		return fmt.Errorf("container %s not found", container)
	}
	if _, ok := f.Networks[network]; !ok {
		return fmt.Errorf("network %s not found", network)
	}
	if _, ok := c.Networks[network]; !ok {
		c.Networks[network] = aliases
	}
	return nil
}

func (f *FakeDocker) NetworkContainers(ctx context.Context, network string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return nil, f.Fail
	}
	var out []string
	for name, c := range f.Containers {
		if _, ok := c.Networks[network]; ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (f *FakeDocker) Disconnect(ctx context.Context, network, container string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if c, ok := f.Containers[container]; ok {
		delete(c.Networks, network)
	}
	return nil
}

func (f *FakeDocker) RemoveVolume(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Volumes, name)
	return nil
}

func (f *FakeDocker) ListVolumes(ctx context.Context, prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for name := range f.Volumes {
		if strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (f *FakeDocker) ListManaged(ctx context.Context, labels map[string]string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
outer:
	for name, c := range f.Containers {
		for k, v := range labels {
			if c.Spec.Labels[k] != v {
				continue outer
			}
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// Stop simulates a container that died.
func (f *FakeDocker) Stop(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.Containers[name]; ok {
		c.Running = false
	}
}

// Container returns a container's state, or nil.
func (f *FakeDocker) Container(name string) *FakeContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Containers[name]
}

func (f *FakeDocker) ListNetworks(ctx context.Context, labels map[string]string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
outer:
	for name, l := range f.Networks {
		for k, v := range labels {
			if l[k] != v {
				continue outer
			}
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (f *FakeDocker) Exec(ctx context.Context, name string, cmd []string) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return 0, "", f.Fail
	}
	c, ok := f.Containers[name]
	if !ok || !c.Running {
		return 0, "", fmt.Errorf("container %s is not running", name)
	}
	if f.Execs == nil {
		f.Execs = map[string][][]string{}
	}
	f.Execs[name] = append(f.Execs[name], cmd)
	if f.ExecFunc != nil {
		code, out := f.ExecFunc(name, cmd)
		return code, out, nil
	}
	return f.ExecExit, f.ExecOutput[cmd[0]], nil
}

// Stats reports every fake container whose name has one of prefixes, with
// FakeStats when set.
func (f *FakeDocker) Stats(ctx context.Context, prefixes []string) ([]ContainerStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ContainerStats
	for name, c := range f.Containers {
		if !hasAnyPrefix(name, prefixes) {
			continue
		}
		s := ContainerStats{Name: name, Image: c.Spec.Image, Running: c.Running}
		if fs, ok := f.FakeStats[name]; ok {
			s = fs
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// FakeVM is what VM reports.
var FakeVM = VM{MemBytes: 32 << 30, CPUs: 10}

func (f *FakeDocker) VM(ctx context.Context) (VM, error) {
	if f.Fail != nil {
		return VM{}, f.Fail
	}
	return FakeVM, nil
}

func (f *FakeDocker) DiskUsage(ctx context.Context) (DiskUsage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return DiskUsage{}, f.Fail
	}
	du := f.FakeDisk
	if du.Volumes == nil {
		du.Volumes = map[string]int64{}
		for v := range f.Volumes {
			du.Volumes[v] = 0
		}
	}
	return du, nil
}

func (f *FakeDocker) PullPlatform(ctx context.Context, ref, platform, tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if f.Pulled == nil {
		f.Pulled = map[string]string{}
	}
	f.Pulled[tag] = ref + "@" + platform
	return nil
}

func (f *FakeDocker) RunOnce(ctx context.Context, spec ContainerSpec) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return 0, "", f.Fail
	}
	f.Runs = append(f.Runs, spec)
	return f.ExecExit, "", nil
}

func (f *FakeDocker) CopyFrom(ctx context.Context, ctr, path string, w io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	b, ok := f.Files[ctr+":"+path]
	if !ok {
		return fmt.Errorf("no file %s in %s", path, ctr)
	}
	_, err := w.Write(b)
	return err
}

func (f *FakeDocker) CopyTo(ctx context.Context, ctr, dir, name string, r io.Reader, size int64) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if f.Files == nil {
		f.Files = map[string][]byte{}
	}
	f.Files[ctr+":"+path.Join(dir, name)] = b
	return nil
}

func (f *FakeDocker) StartContainer(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.Containers[name]
	if !ok {
		return fmt.Errorf("container %s not found", name)
	}
	c.Running = true
	return nil
}
