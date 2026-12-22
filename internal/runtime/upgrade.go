package runtime

import (
	"context"
	"fmt"
	"log/slog"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
)

// NodeSetup is the version of what Cotton Cloud sets on node containers
// (memory settings, host entries, kubelet configuration). Raise it when
// that changes: nodes labelled with another version, or none, are replaced.
// A variable for tests.
var NodeSetup = "2"

const labelNodeSetup = "cotton.cloud/node-setup"

// outdated returns the names of a cluster's nodes of another setup.
func (k *k3dClusters) outdated(ctx context.Context, cluster string) (map[string]bool, error) {
	list := func(labels map[string]string) ([]*k3d.Node, error) {
		labels[k3d.LabelClusterName] = cluster
		return k.rt.GetNodesByLabel(ctx, labels)
	}
	all, err := list(map[string]string{})
	if err != nil {
		return nil, err
	}
	current, err := list(map[string]string{labelNodeSetup: NodeSetup})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range all {
		out[n.Name] = true
	}
	for _, n := range current {
		delete(out, n.Name)
	}
	return out, nil
}

// nodeState are the folders of a server node that are neither in a volume
// nor written at each start: the registries, the node's password (without
// it the cluster refuses the node) and the token webhook's configuration.
var nodeState = []string{"/etc/rancher", "/etc/cotton"}

// Upgrade replaces the server container of a cluster made by an older
// Cotton Cloud, and leaves it stopped. The new one takes over its volumes,
// and so the cluster's state. The old container is kept aside, renamed,
// until the new one is complete: an interrupted upgrade starts over from it.
func (k *k3dClusters) Upgrade(ctx context.Context, cluster, hostname string) error {
	name := "k3d-" + cluster + "-server-0"
	aside := name + "-old"
	k.nodeOps.Lock()
	defer k.nodeOps.Unlock()
	// The volumes always stay: they are the cluster's.
	remove := func(ctr string) error {
		err := k.docker.ContainerRemove(ctx, ctr, container.RemoveOptions{Force: true})
		if err != nil && !cerrdefs.IsNotFound(err) {
			return fmt.Errorf("upgrade %s: %w", cluster, err)
		}
		return nil
	}

	old, err := k.docker.ContainerInspect(ctx, aside)
	switch {
	case cerrdefs.IsNotFound(err):
		slog.Info("upgrading cluster: replacing its server node", "cluster", cluster)
		if err := k.docker.ContainerStop(ctx, name, container.StopOptions{}); err != nil {
			return fmt.Errorf("upgrade %s: %w", cluster, err)
		}
		if err := k.docker.ContainerRename(ctx, name, aside); err != nil {
			return fmt.Errorf("upgrade %s: %w", cluster, err)
		}
		if old, err = k.docker.ContainerInspect(ctx, aside); err != nil {
			return fmt.Errorf("upgrade %s: %w", cluster, err)
		}
	case err != nil:
		return fmt.Errorf("upgrade %s: %w", cluster, err)
	default:
		if err := remove(name); err != nil {
			return err
		}
	}

	cfg, host := *old.Config, *old.HostConfig
	cfg.Labels = map[string]string{labelNodeSetup: NodeSetup}
	for key, v := range old.Config.Labels {
		if key != labelNodeSetup {
			cfg.Labels[key] = v
		}
	}
	cfg.Env = append([]string{serverEnv}, old.Config.Env...)
	host.VolumesFrom = []string{aside}
	cl, err := k.cluster(ctx, cluster)
	if err != nil {
		return err
	}
	env, err := k.environmentLocked(ctx, cl)
	if err != nil {
		return fmt.Errorf("upgrade %s: %w", cluster, err)
	}
	host.ExtraHosts = extraHosts(env)
	// Peerings attach the node to their networks again.
	nets := &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{
		old.Config.Labels[k3d.LabelNetwork]: {Aliases: []string{hostname}}}}
	if _, err := k.docker.ContainerCreate(ctx, &cfg, &host, nets, nil, name); err != nil {
		return fmt.Errorf("upgrade %s: %w", cluster, err)
	}
	for _, dir := range nodeState {
		files, _, err := k.docker.CopyFromContainer(ctx, aside, dir)
		if err != nil {
			return fmt.Errorf("upgrade %s: read %s: %w", cluster, dir, err)
		}
		err = k.docker.CopyToContainer(ctx, name, "/etc", files, container.CopyToContainerOptions{})
		files.Close()
		if err != nil {
			return fmt.Errorf("upgrade %s: write %s: %w", cluster, dir, err)
		}
	}
	if err := k.rt.WriteToNode(ctx, kubeletConfig.Content, kubeletConfig.Path, 0o644, &k3d.Node{Name: name}); err != nil {
		return fmt.Errorf("upgrade %s: %w", cluster, err)
	}
	return remove(aside)
}
