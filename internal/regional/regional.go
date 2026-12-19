// Package regional runs the services every VPC shares, as AWS runs regional
// services: the S3 store, and later the registry and observability stack.
//
// Each service is a store object of kind "regional-service", created at
// startup and reconciled like everything else, so a container removed by
// hand comes back. The containers sit on the instance's regional network;
// the VPC reconciler also attaches them to every VPC network under their
// stable hostnames.
package regional

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

const Kind = "regional-service"

// Service describes one regional service.
type Service struct {
	Name          string
	Image         string
	Cmd           []string
	Env           []string
	ContainerPort int    // the port clients use
	HostPort      int    // published on the Mac; 0 picks a free port
	Hostname      string // stable name on every VPC network
	Mounts        []string
	// ProbePath is fetched over HTTP from the Mac; the service is active once
	// it answers with a status below 500.
	ProbePath string
	// Volumes are the named volumes holding the service's data. They survive
	// restarts and recreation; only a purge removes them.
	Volumes []string
}

// Status is what the reconciler records for a service.
type Status struct {
	Container string `json:"container"`
	// HostEndpoint is how the Mac reaches the service.
	HostEndpoint string `json:"hostEndpoint"`
	// NetworkEndpoint is how containers and pods on a VPC network reach it.
	NetworkEndpoint string `json:"networkEndpoint"`
}

type spec struct {
	Name string `json:"name"`
}

// Set is the instance's regional services.
type Set struct {
	Instance string
	Services map[string]Service
}

// NetworkName is the network the regional containers are created on.
func (s *Set) NetworkName() string { return s.Instance + "-regional" }

// ContainerName is the container of a service.
func (s *Set) ContainerName(service string) string { return s.Instance + "-" + service }

// Names lists the services, sorted.
func (s *Set) Names() []string {
	names := make([]string, 0, len(s.Services))
	for n := range s.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Ensure records every service in the store; existing ones are left
// alone, and services no longer in the set (observability turned off) are
// removed.
func (s *Set) Ensure(st *store.Store) error {
	existing, err := st.List(Kind)
	if err != nil {
		return err
	}
	for _, o := range existing {
		if _, ok := s.Services[o.ID]; !ok && !o.Deleting {
			if err := st.MarkDeleting(Kind, o.ID); err != nil {
				return err
			}
		}
	}
	for _, name := range s.Names() {
		if _, err := st.Get(Kind, name); err == nil {
			continue
		}
		if _, err := st.Create(Kind, name, "", spec{Name: name}, nil); err != nil {
			return err
		}
	}
	return nil
}

// Endpoint returns a service's recorded status (empty until it is up).
func Endpoint(st *store.Store, name string) (Status, bool) {
	o, err := st.Get(Kind, name)
	if err != nil || o.Phase != store.PhaseActive {
		return Status{}, false
	}
	var status Status
	o.DecodeStatus(&status)
	return status, true
}

// Reconciler keeps the regional containers running.
type Reconciler struct {
	Set    *Set
	Docker runtime.Docker
}

var _ reconcile.Reconciler = (*Reconciler)(nil)

func (r *Reconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	svc, ok := r.Set.Services[o.ID]
	if !ok {
		return reconcile.Outcome{}, fmt.Errorf("regional service %q is not configured", o.ID)
	}
	if err := r.Docker.EnsureNetwork(ctx, r.Set.NetworkName(), runtime.ManagedLabels(r.Set.Instance, Kind, "network")); err != nil {
		return reconcile.Outcome{}, err
	}
	mounts := append([]string{}, svc.Mounts...)
	c, err := r.Docker.EnsureContainer(ctx, runtime.ContainerSpec{
		Name:    r.Set.ContainerName(svc.Name),
		Image:   svc.Image,
		Cmd:     svc.Cmd,
		Env:     svc.Env,
		Labels:  runtime.ManagedLabels(r.Set.Instance, Kind, svc.Name),
		Network: r.Set.NetworkName(),
		Aliases: []string{svc.Hostname},
		Ports:   []runtime.Port{{HostPort: svc.HostPort, ContainerPort: svc.ContainerPort}},
		Mounts:  mounts,
	})
	if err != nil {
		return reconcile.Outcome{}, err
	}
	hostPort := c.HostPort(svc.ContainerPort, "tcp")
	if hostPort == 0 {
		return reconcile.Outcome{Phase: store.PhasePending}, fmt.Errorf("%s: port %d not published", c.Name, svc.ContainerPort)
	}
	status := Status{
		Container:       c.Name,
		HostEndpoint:    fmt.Sprintf("http://localhost:%d", hostPort),
		NetworkEndpoint: fmt.Sprintf("http://%s:%d", svc.Hostname, svc.ContainerPort),
	}
	if svc.ProbePath != "" && !probe(ctx, fmt.Sprintf("http://127.0.0.1:%d%s", hostPort, svc.ProbePath)) {
		return reconcile.Outcome{Phase: store.PhasePending, Status: status, RequeueAfter: 2 * time.Second}, nil
	}
	return reconcile.Outcome{Status: status}, nil
}

func probe(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500
}

// Finalize removes the container; data volumes stay unless purged.
func (r *Reconciler) Finalize(ctx context.Context, o *store.Object) error {
	return r.Docker.RemoveContainer(ctx, r.Set.ContainerName(o.ID))
}
