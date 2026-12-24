package runtime

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

// FakeClusters is an in-memory k3d for reconciler tests. Each cluster has
// a fake Kubernetes API in which added nodes appear as Node objects.
type FakeClusters struct {
	mu       sync.Mutex
	Clusters map[string]*FakeCluster
	// Fail, when set, makes every call fail with it.
	Fail error
	// Creates counts Create calls per cluster.
	Creates map[string]int
}

type FakeCluster struct {
	Spec       ClusterSpec
	Running    bool
	Incomplete bool // as an interrupted create leaves it
	Outdated   bool // as an older Cotton Cloud made it
	Nodes      map[string]*FakeNode
	Kube       *fake.Clientset // supports server-side apply
}

type FakeNode struct {
	Spec     NodeSpec
	Running  bool
	Outdated bool
}

func NewFakeClusters() *FakeClusters {
	return &FakeClusters{Clusters: map[string]*FakeCluster{}, Creates: map[string]int{}}
}

func (f *FakeClusters) Get(ctx context.Context, name string) (*ClusterInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return nil, f.Fail
	}
	c, ok := f.Clusters[name]
	if !ok {
		return nil, nil
	}
	info := &ClusterInfo{Name: name, Running: c.Running && !c.Incomplete, Incomplete: c.Incomplete, Outdated: c.Outdated}
	if c.Running {
		info.Endpoint = "https://127.0.0.1:6443"
		info.CAData = []byte("-----BEGIN CERTIFICATE-----\nfake\n-----END CERTIFICATE-----\n")
	}
	return info, nil
}

func (f *FakeClusters) Create(ctx context.Context, spec ClusterSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	if _, ok := f.Clusters[spec.Name]; ok {
		return fmt.Errorf("cluster %s exists", spec.Name)
	}
	f.Creates[spec.Name]++
	f.Clusters[spec.Name] = &FakeCluster{Spec: spec, Running: true, Nodes: map[string]*FakeNode{}, Kube: fake.NewClientset()}
	return nil
}

func (f *FakeClusters) Start(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	c, ok := f.Clusters[name]
	if !ok {
		return fmt.Errorf("cluster %s not found", name)
	}
	c.Running = true
	for _, n := range c.Nodes {
		n.Running = true
	}
	return nil
}

func (f *FakeClusters) Upgrade(ctx context.Context, name, hostname string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.Clusters[name]
	if !ok {
		return fmt.Errorf("cluster %s not found", name)
	}
	c.Outdated, c.Running = false, false
	return nil
}

func (f *FakeClusters) Delete(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	delete(f.Clusters, name)
	return nil
}

func (f *FakeClusters) Leftovers(ctx context.Context, prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for name, c := range f.Clusters {
		if c.Incomplete && strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (f *FakeClusters) List(ctx context.Context, labels map[string]string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
outer:
	for name, c := range f.Clusters {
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

func (f *FakeClusters) AddNode(ctx context.Context, cluster string, spec NodeSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	c, ok := f.Clusters[cluster]
	if !ok {
		return fmt.Errorf("cluster %s not found", cluster)
	}
	if _, ok := c.Nodes[spec.Name]; ok {
		return fmt.Errorf("node %s exists", spec.Name)
	}
	c.Nodes[spec.Name] = &FakeNode{Spec: spec, Running: true}
	_, err := c.Kube.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Labels: spec.KubeLabels}}, metav1.CreateOptions{})
	return err
}

func (f *FakeClusters) Stop(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	c, ok := f.Clusters[name]
	if !ok {
		return fmt.Errorf("cluster %s not found", name)
	}
	c.Running = false
	for _, n := range c.Nodes {
		n.Running = false
	}
	return nil
}

func (f *FakeClusters) StartNode(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.Clusters {
		if n, ok := c.Nodes[name]; ok {
			n.Running = true
			return nil
		}
	}
	return fmt.Errorf("node %s not found", name)
}

func (f *FakeClusters) DeleteNode(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return f.Fail
	}
	for _, c := range f.Clusters {
		delete(c.Nodes, name)
	}
	return nil
}

func (f *FakeClusters) Nodes(ctx context.Context, cluster string, labels map[string]string) ([]NodeInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		return nil, f.Fail
	}
	c, ok := f.Clusters[cluster]
	if !ok {
		return nil, nil
	}
	var out []NodeInfo
outer:
	for name, n := range c.Nodes {
		for k, v := range labels {
			if n.Spec.Labels[k] != v {
				continue outer
			}
		}
		out = append(out, NodeInfo{Name: name, Running: n.Running, Outdated: n.Outdated})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *FakeClusters) Kube(ctx context.Context, cluster string) (kubernetes.Interface, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.Clusters[cluster]
	if !ok {
		return nil, fmt.Errorf("cluster %s not found", cluster)
	}
	return c.Kube, nil
}

// StopNode simulates a node container that died.
func (f *FakeClusters) StopNode(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.Clusters {
		if n, ok := c.Nodes[name]; ok {
			n.Running = false
		}
	}
}

// Cluster returns a cluster's state, or nil.
func (f *FakeClusters) Cluster(name string) *FakeCluster {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Clusters[name]
}
