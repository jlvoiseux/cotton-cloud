package app

import (
	"path/filepath"

	"github.com/jlvoiseux/cotton_cloud/internal/observability"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
)

// Images are pinned; every one was checked on arm64 (docs/spikes.md).
const (
	imageSeaweedFS = "chrislusf/seaweedfs:4.03"
	imageRegistry  = "registry:2.8.3"
)

// regionalServices defines the services every VPC shares.
func regionalServices(cfg Config) *regional.Set {
	s3Volume := cfg.Instance + "-s3-data"
	ecrVolume := cfg.Instance + "-ecr-data"
	return &regional.Set{
		Instance: cfg.Instance,
		Services: map[string]regional.Service{
			"s3": {
				Name:  "s3",
				Image: imageSeaweedFS,
				// One process: master, volume server, filer and S3 gateway.
				// No IAM config: every signed request is accepted, as Cotton
				// Cloud does not enforce IAM.
				Cmd:           []string{"server", "-dir=/data", "-s3", "-s3.port=8333", "-volume.max=0", "-metricsPort=9327"},
				ContainerPort: 8333,
				// The Mac goes through the S3 proxy on cfg.S3Port; the
				// store's own port is an implementation detail.
				HostPort:  0,
				Hostname:  "s3.cotton.internal",
				ProbePath: "/healthz",
				Mounts:    []string{s3Volume + ":/data"},
				Volumes:   []string{s3Volume},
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
				HostPort:      cfg.RegistryPort,
				Hostname:      registryHostname,
				ProbePath:     "/v2/",
				Mounts:        []string{ecrVolume + ":/var/lib/registry"},
				Volumes:       []string{ecrVolume},
			},
		},
	}
}

const registryHostname = "registry.cotton.internal"

func observabilityStack(cfg Config) *observability.Stack {
	return &observability.Stack{Instance: cfg.Instance, Dir: filepath.Join(cfg.DataDir, "observability"), GrafanaPort: cfg.GrafanaPort}
}
