// Package regional runs the services every VPC shares, as AWS runs regional
// services: the S3 store, the ECR registry and the observability stack.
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
	"sync"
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
	// Memory caps the container (0: no cap).
	Memory int64
	// ExtraPorts are more container ports published on the Mac (on free
	// ports), by name; Status.Extra records where.
	ExtraPorts map[string]int
}

// Status is what the reconciler records for a service.
type Status struct {
	Container string `json:"container"`
	// HostEndpoint is how the Mac reaches the service.
	HostEndpoint string `json:"hostEndpoint"`
	// NetworkEndpoint is how containers and pods on a VPC network reach it.
	NetworkEndpoint string `json:"networkEndpoint"`
	// Extra maps each of the service's ExtraPorts to its Mac endpoint.
	Extra map[string]string `json:"extra,omitempty"`
}

type spec struct {
	Name string `json:"name"`
}

// Set is the instance's regional services.
type Set struct {
	Instance string
	Services map[string]Service

	mu    sync.Mutex
	locks map[string]*sync.Mutex // held by a pass on a service, or a pause
}

func (s *Set) lock(service string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	if s.locks[service] == nil {
		s.locks[service] = &sync.Mutex{}
	}
	return s.locks[service]
}

// Pause keeps the reconciler off a service's container until resume is
// called, for work that needs it stopped (the registry's garbage
// collection): it waits for a pass in progress, and later passes leave
// the container as it is.
func (s *Set) Pause(service string) (resume func()) {
	l := s.lock(service)
	l.Lock()
	return l.Unlock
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
	l := r.Set.lock(o.ID)
	if !l.TryLock() {
		// Paused: down on purpose for now.
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	defer l.Unlock()
	if err := r.Docker.EnsureNetwork(ctx, r.Set.NetworkName(), runtime.ManagedLabels(r.Set.Instance, Kind, "network")); err != nil {
		return reconcile.Outcome{}, err
	}
	mounts := append([]string{}, svc.Mounts...)
	ports := []runtime.Port{{HostPort: svc.HostPort, ContainerPort: svc.ContainerPort}}
	for _, name := range sortedKeys(svc.ExtraPorts) {
		ports = append(ports, runtime.Port{ContainerPort: svc.ExtraPorts[name]})
	}
	c, err := r.Docker.EnsureContainer(ctx, runtime.ContainerSpec{
		Name:    r.Set.ContainerName(svc.Name),
		Image:   svc.Image,
		Cmd:     svc.Cmd,
		Env:     svc.Env,
		Labels:  runtime.ManagedLabels(r.Set.Instance, Kind, svc.Name),
		Network: r.Set.NetworkName(),
		Aliases: []string{svc.Hostname},
		Ports:   ports,
		Mounts:  mounts,
		Memory:  svc.Memory,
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
	for name, port := range svc.ExtraPorts {
		p := c.HostPort(port, "tcp")
		if p == 0 {
			return reconcile.Outcome{Phase: store.PhasePending}, fmt.Errorf("%s: port %d not published", c.Name, port)
		}
		if status.Extra == nil {
			status.Extra = map[string]string{}
		}
		status.Extra[name] = fmt.Sprintf("http://localhost:%d", p)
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

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
