package app

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jlvoiseux/cotton-cloud/internal/headlamp"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/observability"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/registry"
	"github.com/jlvoiseux/cotton-cloud/internal/s3proxy"
)

// Images are pinned; all publish arm64 builds.
const (
	imageSeaweedFS = "chrislusf/seaweedfs:4.03"
	imageRegistry  = "registry:2.8.3"
	imageNginx     = "nginx:1.28.0-alpine-slim"
)

// regionalServices defines the services every VPC shares.
func regionalServices(cfg Config) *regional.Set {
	s3Volume := cfg.Instance + "-s3-data"
	ecrVolume := cfg.Instance + "-ecr-data"
	set := &regional.Set{
		Instance: cfg.Instance,
		Services: map[string]regional.Service{
			"s3": {
				Name:  "s3",
				Image: imageSeaweedFS,
				// One process: master, volume server, filer and S3 gateway.
				// No IAM config: requests are accepted with any signature, as
				// Cotton Cloud does not enforce IAM. Those signed chunk by
				// chunk need the S3 proxy or the front.
				// Bound to every address: it otherwise listens on its first
				// network only, and not on those of the VPCs.
				Cmd:           []string{"server", "-ip.bind=0.0.0.0", "-dir=/data", "-s3", fmt.Sprintf("-s3.port=%d", s3Port), "-volume.max=0", "-metricsPort=9327"},
				ContainerPort: s3Port,
				// The Mac goes through the S3 proxy on cfg.S3Port, VPCs
				// through the front (s3Front); the store's own port is an
				// implementation detail.
				HostPort:  0,
				Hostname:  s3StoreHostname,
				ProbePath: "/healthz",
				Mounts:    []string{s3Volume + ":/data"},
				// The filer, for the S3 proxy's ListBuckets: the store
				// shows no bucket to requests without an IAM identity.
				ExtraPorts: map[string]int{"filer": 8888},
				Memory:     2 * model.GiB,
			},
			"ecr": {
				Name:  "ecr",
				Image: imageRegistry,
				// No authentication: ECR tokens are accepted as any
				// credentials would be. Deletes are enabled for
				// BatchDeleteImage and forced repository deletes.
				Env: []string{"REGISTRY_STORAGE_DELETE_ENABLED=true",
					// Metrics for Prometheus, on the VPC networks only.
					"REGISTRY_HTTP_DEBUG_ADDR=:5001", "REGISTRY_HTTP_DEBUG_PROMETHEUS_ENABLED=true"},
				ContainerPort: 5000,
				// Clients go through the front (registryFront).
				Hostname:  registryStoreHostname,
				ProbePath: "/v2/",
				Mounts:    []string{ecrVolume + ":/var/lib/registry"},
				Memory:    512 * model.MiB,
			},
		},
	}
	if cfg.Mirror {
		for _, m := range mirrors {
			set.Services[m.service()] = regional.Service{
				Name:  m.service(),
				Image: imageRegistry,
				// A pull-through cache: what a node pulls from the upstream
				// is kept, so the next cluster's nodes pull it from here.
				Env:           []string{"REGISTRY_PROXY_REMOTEURL=" + m.Remote, "REGISTRY_STORAGE_DELETE_ENABLED=true"},
				ContainerPort: 5000,
				Hostname:      m.hostname(),
				ProbePath:     "/v2/",
				Mounts:        []string{cfg.Instance + "-" + m.service() + "-data:/var/lib/registry"},
				Memory:        128 * model.MiB,
			}
		}
	}
	return set
}

// headlampService is Headlamp, nil when it is off.
func headlampService(cfg Config) *headlamp.Headlamp {
	if cfg.HeadlampPort < 0 {
		return nil
	}
	return &headlamp.Headlamp{Instance: cfg.Instance, Dir: filepath.Join(cfg.DataDir, "headlamp")}
}

// mirror is an upstream registry the clusters pull through a cache.
type mirror struct {
	Registry string // as image names spell it
	Remote   string
	Name     string
}

func (m mirror) service() string  { return "mirror-" + m.Name }
func (m mirror) hostname() string { return m.Name + ".mirror.cotton.internal" }

// mirrors are the upstreams of the images the platform and the guide use.
var mirrors = []mirror{
	{"docker.io", "https://registry-1.docker.io", "docker"},
	{"ghcr.io", "https://ghcr.io", "ghcr"},
	{"quay.io", "https://quay.io", "quay"},
	{"registry.k8s.io", "https://registry.k8s.io", "k8s"},
}

const (
	registryHostname      = "registry.cotton.internal"
	registryStoreHostname = "registry-store.cotton.internal"
	s3Hostname            = "s3.cotton.internal"
	s3StoreHostname       = "s3-store.cotton.internal"
	s3Port                = 8333
)

// registryFront writes the configuration of what clients of the registry
// talk to, and returns its service: see registry.FrontConfig.
func registryFront(cfg Config, apiPort string) (regional.Service, error) {
	return nginxFront(regional.Service{
		Name:          "ecr-front",
		ContainerPort: 5000,
		HostPort:      cfg.RegistryPort,
		Hostname:      registryHostname,
		ProbePath:     "/v2/",
	}, filepath.Join(cfg.DataDir, "registry"), registry.FrontConfig(registryStoreHostname, apiPort))
}

// s3Front is what VPCs reach the S3 store through: see s3proxy.FrontConfig.
func s3Front(cfg Config) (regional.Service, error) {
	return nginxFront(regional.Service{
		Name:          "s3-front",
		ContainerPort: s3Port,
		Hostname:      s3Hostname,
		ProbePath:     "/healthz",
	}, filepath.Join(cfg.DataDir, "s3"), s3proxy.FrontConfig(s3Hostname, s3StoreHostname, s3Port))
}

// nginxFront writes conf in dir and completes svc to run nginx on it.
func nginxFront(svc regional.Service, dir, conf string) (regional.Service, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return regional.Service{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "nginx.conf"), []byte(conf), 0o644); err != nil {
		return regional.Service{}, err
	}
	svc.Image = imageNginx
	svc.Env = []string{fmt.Sprintf("COTTON_CONFIG_HASH=%x", sha256.Sum256([]byte(conf)))} // a change recreates it
	svc.Mounts = []string{dir + ":/etc/cotton:ro"}
	svc.Cmd = []string{"nginx", "-c", "/etc/cotton/nginx.conf", "-g", "daemon off;"}
	svc.Memory = 64 * model.MiB
	return svc, nil
}

func observabilityStack(cfg Config) *observability.Stack {
	return &observability.Stack{Instance: cfg.Instance, Dir: filepath.Join(cfg.DataDir, "observability"), GrafanaPort: cfg.GrafanaPort}
}
