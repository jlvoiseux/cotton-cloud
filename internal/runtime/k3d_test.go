package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/k3d-io/k3d/v5/pkg/runtimes"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

// fakeRuntime answers node listings; any other call panics.
type fakeRuntime struct {
	runtimes.Runtime
	nodes []*k3d.Node
	err   error
}

func (f *fakeRuntime) GetNodesByLabel(context.Context, map[string]string) ([]*k3d.Node, error) {
	return f.nodes, f.err
}

// fakeAPI answers container inspections; any other call panics.
type fakeAPI struct {
	client.APIClient
	inspectErr error
}

func (f *fakeAPI) ContainerInspect(context.Context, string) (container.InspectResponse, error) {
	return container.InspectResponse{}, f.inspectErr
}

func TestK3dDockerFailureIsNotAbsence(t *testing.T) {
	ctx := context.Background()
	down := errors.New("cannot connect to the Docker daemon")
	k := &k3dClusters{rt: &fakeRuntime{err: down}, docker: &fakeAPI{inspectErr: down}}
	if info, err := k.Get(ctx, "c"); !errors.Is(err, down) || info != nil {
		t.Errorf("Get = %v, %v; want the Docker error", info, err)
	}
	if err := k.Delete(ctx, "c"); !errors.Is(err, down) {
		t.Errorf("Delete = %v; want the Docker error", err)
	}
	if err := k.DeleteNode(ctx, "n"); !errors.Is(err, down) {
		t.Errorf("DeleteNode = %v; want the Docker error", err)
	}
	if _, err := k.Kube(ctx, "c"); !errors.Is(err, down) {
		t.Errorf("Kube = %v; want the Docker error", err)
	}
}

func TestK3dAbsent(t *testing.T) {
	ctx := context.Background()
	k := &k3dClusters{rt: &fakeRuntime{}, docker: &fakeAPI{inspectErr: errdefs.NotFound(errors.New("no such container"))}}
	if info, err := k.Get(ctx, "c"); err != nil || info != nil {
		t.Errorf("Get = %v, %v; want nil, nil", info, err)
	}
	if err := k.Delete(ctx, "c"); err != nil {
		t.Errorf("Delete = %v", err)
	}
	if err := k.DeleteNode(ctx, "n"); err != nil {
		t.Errorf("DeleteNode = %v", err)
	}
}

func TestK3dKubeCache(t *testing.T) {
	ctx := context.Background()
	cached := fake.NewClientset()
	k := &k3dClusters{rt: &fakeRuntime{}, kubes: map[string]cachedKube{"c": {key: "k", client: cached}}}
	if got, err := k.Kube(ctx, "c"); err != nil || got != cached {
		t.Fatalf("Kube = %v, %v; want the cached client", got, err)
	}
	if err := k.Delete(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	if _, ok := k.kubes["c"]; ok {
		t.Error("Delete kept the cluster's client")
	}
}

func TestParseGetent(t *testing.T) {
	out := "0.250.250.254   STREAM host.docker.internal\n0.250.250.254   DGRAM  \n0.250.250.254   RAW    \n"
	if ip, err := parseGetent(out); err != nil || ip.String() != "0.250.250.254" {
		t.Fatalf("parseGetent = %v, %v", ip, err)
	}
	if _, err := parseGetent("getent: host not found\n"); err == nil {
		t.Fatal("no address must be an error")
	}
}
