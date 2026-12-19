package autoscaler

import (
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"

	"google.golang.org/grpc"

	"github.com/jlvoiseux/cotton_cloud/internal/autoscaler/protos"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// KindEndpoint records a cluster's listener port, so it stays the same
// across restarts and the autoscaler's config with it.
const KindEndpoint = "autoscaler-endpoint"

type endpointSpec struct {
	Port int `json:"port"`
}

// Listeners runs one gRPC server per cluster on the Mac's loopback.
type Listeners struct {
	Instance string
	Store    *store.Store
	// Host is the address to listen on (127.0.0.1).
	Host string

	mu      sync.Mutex
	servers map[string]*running
}

type running struct {
	srv  *grpc.Server
	port int
}

// Ensure serves a cluster and returns its port.
func (l *Listeners) Ensure(cluster string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.servers[cluster]; ok {
		return r.port, nil
	}
	if l.servers == nil {
		l.servers = map[string]*running{}
	}
	var spec endpointSpec
	o, err := l.Store.Get(KindEndpoint, cluster)
	if err == nil {
		o.DecodeSpec(&spec)
	}
	lis, lerr := net.Listen("tcp", net.JoinHostPort(l.Host, strconv.Itoa(spec.Port)))
	if lerr != nil && spec.Port != 0 {
		slog.Warn("autoscaler port taken, picking another", "cluster", cluster, "port", spec.Port, "error", lerr)
		lis, lerr = net.Listen("tcp", net.JoinHostPort(l.Host, "0"))
	}
	if lerr != nil {
		return 0, fmt.Errorf("autoscaler listener: %w", lerr)
	}
	port := lis.Addr().(*net.TCPAddr).Port
	if port != spec.Port {
		spec.Port = port
		if o == nil {
			o, err = l.Store.Create(KindEndpoint, cluster, "", spec, nil)
			if err == nil {
				l.Store.UpdateStatus(KindEndpoint, cluster, store.StatusUpdate{Phase: store.PhaseActive})
			}
		} else {
			err = l.Store.UpdateSpec(KindEndpoint, cluster, spec)
		}
		if err != nil {
			lis.Close()
			return 0, err
		}
	}
	srv := grpc.NewServer()
	protos.RegisterCloudProviderServer(srv, &Server{Instance: l.Instance, Cluster: cluster, Store: l.Store})
	go srv.Serve(lis)
	l.servers[cluster] = &running{srv: srv, port: port}
	slog.Info("autoscaler provider listening", "cluster", cluster, "port", port)
	return port, nil
}

// Stop stops a cluster's server and forgets its port.
func (l *Listeners) Stop(cluster string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.servers[cluster]; ok {
		r.srv.Stop()
		delete(l.servers, cluster)
	}
	if _, err := l.Store.Get(KindEndpoint, cluster); err == nil {
		l.Store.Remove(KindEndpoint, cluster)
	}
}

// Serving reports whether a cluster is served.
func (l *Listeners) Serving(cluster string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.servers[cluster]
	return ok
}

// Shutdown stops every server.
func (l *Listeners) Shutdown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range l.servers {
		r.srv.Stop()
	}
	l.servers = nil
}
