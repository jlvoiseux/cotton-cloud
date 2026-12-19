package console

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	awseks "github.com/jlvoiseux/cotton-cloud/internal/aws/eks"
	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
	"github.com/jlvoiseux/cotton-cloud/internal/usage"
)

type fixture struct {
	st      *store.Store
	docker  *runtime.FakeDocker
	console *httptest.Server
}

// setup runs the console against an in-memory store and the real EKS API,
// with a cluster "dev" (tagged as managed by OpenTofu), a node group
// "game" and a Postgres instance.
func setup(t *testing.T) *fixture {
	t.Helper()
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	facade := aws.NewFacade()
	facade.AddRest(awseks.New(id, st))
	api := httptest.NewServer(facade)
	t.Cleanup(api.Close)

	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{CIDR: "10.10.0.0/16"}, map[string]string{"env": "dev"})
	st.Create(model.KindSubnet, "subnet-a", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", CIDR: "10.10.0.0/20", AvailabilityZone: "us-east-1a"}, nil)
	st.Create(model.KindSubnet, "subnet-b", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", CIDR: "10.10.16.0/20", AvailabilityZone: "us-east-1b"}, nil)
	ctx := context.Background()
	eksClient := sdkeks.NewFromConfig(sdkaws.Config{Region: "us-east-1", BaseEndpoint: sdkaws.String(api.URL), Credentials: credentials.NewStaticCredentialsProvider("cotton", "cotton", "")})
	if _, err := eksClient.CreateCluster(ctx, &sdkeks.CreateClusterInput{
		Name: sdkaws.String("dev"), RoleArn: sdkaws.String("arn:aws:iam::123456789012:role/eks"), Version: sdkaws.String("1.34"),
		ResourcesVpcConfig: &ekstypes.VpcConfigRequest{SubnetIds: []string{"subnet-a", "subnet-b"}},
		Tags:               map[string]string{"env": "dev", "managed-by": "opentofu"},
	}); err != nil {
		t.Fatal(err)
	}
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 1,
		Status: model.EKSClusterStatus{Endpoint: "https://127.0.0.1:6550", CAData: "Q0E="}})
	if _, err := eksClient.CreateNodegroup(ctx, &sdkeks.CreateNodegroupInput{
		ClusterName: sdkaws.String("dev"), NodegroupName: sdkaws.String("game"), NodeRole: sdkaws.String("arn:aws:iam::123456789012:role/node"),
		Subnets:       []string{"subnet-a", "subnet-b"},
		ScalingConfig: &ekstypes.NodegroupScalingConfig{MinSize: sdkaws.Int32(1), MaxSize: sdkaws.Int32(2), DesiredSize: sdkaws.Int32(1)},
		Tags:          map[string]string{"cotton.cloud/udp-ports": "7000-7099", "cotton.cloud/udp-host-port": "17000", "managed-by": "opentofu"},
	}); err != nil {
		t.Fatal(err)
	}
	st.Create(model.KindDBInstance, "game-db", "", map[string]any{"engine": "postgres", "engineVersion": "17", "dbName": "game",
		"masterUsername": "admin", "masterPassword": "s3cret", "vpcId": "vpc-1"}, map[string]string{"env": "dev"})
	st.UpdateStatus(model.KindDBInstance, "game-db", store.StatusUpdate{Phase: store.PhaseActive,
		Status: model.DBStatus{Container: "t-rds-game-db", Address: "game-db.rds.cotton.internal", Port: 5432, HostPort: 15432}})
	st.Record(model.KindDBInstance, "game-db", store.EventWarning, "ReconcileError", "container exited")

	docker := runtime.NewFakeDocker()
	docker.FakeStats = map[string]runtime.ContainerStats{
		"k3d-t-dev-server-0": {Name: "k3d-t-dev-server-0", Running: true, CPUPercent: 12, MemBytes: 700 << 20, MemLimit: 8 << 30},
	}
	docker.EnsureContainer(ctx, runtime.ContainerSpec{Name: "k3d-t-dev-server-0", Image: "rancher/k3s"})
	docker.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-rds-game-db", Image: "postgres:17-alpine"})
	docker.EnsureContainer(ctx, runtime.ContainerSpec{Name: "t-dev-game-0", Image: "rancher/k3s"})
	docker.Volumes["t-gone-ebs-retain"] = true
	sampler := &usage.Sampler{Instance: "t", Store: st, Docker: docker}
	sampler.Sample(ctx)

	c, err := New(Deps{
		Instance: "t", Region: "us-east-1", Store: st,
		APIURL:      func() string { return api.URL },
		S3URL:       func() string { return "http://127.0.0.1:1" },
		HeadlampURL: func() string { return "http://127.0.0.1:4573" },
		Usage:       sampler,
		Orphans:     &usage.Orphans{Instance: "t", Store: st, Docker: docker},
		SetEnvironment: func(env string, stopped bool) error {
			return environments.Set(st, env, stopped)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	return &fixture{st: st, docker: docker, console: srv}
}

func (f *fixture) get(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(f.console.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPages(t *testing.T) {
	f := setup(t)
	for path, want := range map[string][]string{
		"/":                               {"dev", "game-db", "container exited"},
		"/eks":                            {`href="/eks/dev"`, "OpenTofu"},
		"/eks/dev":                        {`href="http://127.0.0.1:4573/c/dev/"`, "https://127.0.0.1:6550", "7000-7099 → 17000-17199", "1 / 1 / 2", "game"},
		"/vpc":                            {"vpc-1", "10.10.0.0/16"},
		"/vpc/vpc-1":                      {"subnet-a", "game-db"},
		"/databases":                      {"game-db", "127.0.0.1:15432"},
		"/databases/rds-instance/game-db": {"postgres://admin@127.0.0.1:15432/game", "postgres://admin:s3cret@", "game-db.rds.cotton.internal:5432"},
		"/events?type=warning":            {"container exited"},
		"/usage":                          {"cluster dev", "700 MiB", "RDS game-db", "node-memory", "t-gone-ebs-retain", "Bring-up"},
		"/monitoring":                     {"stack is off", `href="http://127.0.0.1:4573"`},
		"/ecr":                            {"No repositories"},
	} {
		code, body := f.get(t, path)
		if code != http.StatusOK {
			t.Errorf("GET %s: %d\n%s", path, code, body)
			continue
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("GET %s: no %q", path, w)
			}
		}
	}
	if code, _ := f.get(t, "/eks/nope"); code != http.StatusNotFound {
		t.Errorf("unknown cluster: %d", code)
	}
}

// Without Headlamp, no page links to it.
func TestNoHeadlamp(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	c, err := New(Deps{Instance: "t", Region: "us-east-1", Store: st})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitoring", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Headlamp") {
		t.Errorf("/monitoring (%d) links to Headlamp", rec.Code)
	}
}

func TestKubeconfig(t *testing.T) {
	f := setup(t)
	code, body := f.get(t, "/eks/dev/kubeconfig")
	for _, want := range []string{"server: https://127.0.0.1:6550", "certificate-authority-data: Q0E=", "get-token, --cluster-name, dev"} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("kubeconfig (%d) lacks %q:\n%s", code, want, body)
		}
	}
}

func TestLiveStream(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.console.URL+"/live", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	lines.Scan() // ": connected"
	f.st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseFailed, Message: "boom"})
	for lines.Scan() {
		if lines.Text() == "event: change" {
			return
		}
	}
	t.Fatalf("no change event: %v", lines.Err())
}

func TestManagedByTofu(t *testing.T) {
	for tags, want := range map[string]bool{
		"managed-by=opentofu": true,
		"ManagedBy=Terraform": true,
		"managed_by=tofu":     true,
		"managed-by=pulumi":   false,
		"owner=opentofu":      false,
	} {
		k, v, _ := strings.Cut(tags, "=")
		if got := managedByTofu(map[string]string{k: v}); got != want {
			t.Errorf("%s: %v", tags, got)
		}
	}
}

func TestStopEnvironment(t *testing.T) {
	f := setup(t)
	if _, body := f.get(t, "/"); !strings.Contains(body, `hx-post="/environments/dev/stop"`) {
		t.Fatal("no stop button for dev")
	}
	resp, err := http.PostForm(f.console.URL+"/environments/dev/stop", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !environments.Stopped(f.st, map[string]string{"env": "dev"}) {
		t.Fatal("dev not stopped")
	}
	if _, body := f.get(t, "/"); !strings.Contains(body, `hx-post="/environments/dev/start"`) {
		t.Error("no start button once stopped")
	}
}

func TestUsageOwnersAndOrphans(t *testing.T) {
	f := setup(t)
	_, body := f.get(t, "/usage")
	if i := strings.Index(body, "regional services"); i >= 0 && strings.Contains(body[i:], "t-dev-game-0") {
		t.Error("a node group's node is listed under the regional services")
	}
	if err := usage.SetTarget(f.st, "volumes", 12*model.GiB); err != nil {
		t.Fatal(err)
	}
	if _, body := f.get(t, "/usage"); !strings.Contains(body, "12 GiB") {
		t.Error("target not shown")
	}
	for _, path := range []string{"/s3/b/upload", "/eks/dev/nodegroups/game/scale", "/usage/budget/volumes"} {
		resp, err := http.Post(f.console.URL+path, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			t.Errorf("POST %s served: the console only reads these", path)
		}
	}
	resp, _ := http.PostForm(f.console.URL+"/usage/orphans/delete", url.Values{"kind": {usage.OrphanRetainVolume}, "name": {"t-gone-ebs-retain"}})
	if resp.StatusCode != http.StatusOK || f.docker.Volumes["t-gone-ebs-retain"] {
		t.Errorf("orphan not deleted: %d", resp.StatusCode)
	}
}
