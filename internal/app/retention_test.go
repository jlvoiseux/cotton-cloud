package app

import (
	"context"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
)

func TestRegistryGC(t *testing.T) {
	d := runtime.NewFakeDocker()
	set := regionalServices(Config{Instance: "cc", RegistryPort: 5000})
	a := &App{Docker: d, Regional: set, Config: Config{Instance: "cc"}}
	ctx := context.Background()
	if _, err := d.EnsureContainer(ctx, runtime.ContainerSpec{Name: "cc-ecr", Image: imageRegistry}); err != nil {
		t.Fatal(err)
	}
	if err := a.registryGC(ctx); err != nil {
		t.Fatal(err)
	}
	if len(d.Runs) != 1 || d.Runs[0].Cmd[0] != "garbage-collect" || d.Runs[0].Mounts[0] != "cc-ecr-data:/var/lib/registry" {
		t.Errorf("runs = %+v", d.Runs)
	}
	if !d.Containers["cc-ecr"].Running {
		t.Error("registry not restarted")
	}
	d.ExecExit = 1
	if err := a.registryGC(ctx); err == nil {
		t.Error("failed collection not reported")
	}
	if !d.Containers["cc-ecr"].Running {
		t.Error("registry not restarted after a failed collection")
	}
}
