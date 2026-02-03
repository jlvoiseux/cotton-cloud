package runtime

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

type LBRuntime struct {
	mu         sync.Mutex
	proxies    map[string]*lbProxy // URN -> proxy
	lbPorts    *PortAllocator
}

type lbProxy struct {
	port     int
	server   *http.Server
	targets  []string // host:port endpoints
	mu       sync.RWMutex
	counter  uint64
	listener net.Listener
}

func NewLBRuntime(lbPorts *PortAllocator) *LBRuntime {
	return &LBRuntime{
		proxies: make(map[string]*lbProxy),
		lbPorts: lbPorts,
	}
}

func (lb *LBRuntime) CreateLoadBalancer(r *core.Resource, s core.ResourceStore) error {
	name, _ := r.Spec["Name"].(string)
	port, err := lb.lbPorts.Allocate(name)
	if err != nil {
		return fmt.Errorf("allocate LB port: %w", err)
	}

	proxy := &lbProxy{
		port: port,
	}

	// Create reverse proxy with round-robin
	rp := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			proxy.mu.RLock()
			targets := proxy.targets
			proxy.mu.RUnlock()

			if len(targets) == 0 {
				// Scheme is left empty; the wrapping handler prevents this path.
				return
			}

			idx := atomic.AddUint64(&proxy.counter, 1) % uint64(len(targets))
			target := targets[idx]

			targetURL, _ := url.Parse("http://" + target)
			req.URL.Scheme = targetURL.Scheme
			req.URL.Host = targetURL.Host
			req.Host = targetURL.Host
		},
	}

	// Wrap the reverse proxy to return 502 when no targets are registered,
	// avoiding the "unsupported protocol scheme" error from an empty Director.
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.mu.RLock()
		hasTargets := len(proxy.targets) > 0
		proxy.mu.RUnlock()

		if !hasTargets {
			http.Error(w, "no healthy upstream targets", http.StatusBadGateway)
			return
		}
		rp.ServeHTTP(w, r)
	})

	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		lb.lbPorts.Release(port)
		return fmt.Errorf("listen on port %d: %w", port, err)
	}

	proxy.listener = listener
	proxy.server = &http.Server{Handler: handler}

	go func() {
		if err := proxy.server.Serve(listener); err != nil && err != http.ErrServerClosed {
			slog.Warn("LB proxy error", "port", port, "error", err)
		}
	}()

	lb.mu.Lock()
	lb.proxies[r.URN] = proxy
	lb.mu.Unlock()

	r.Outputs["ListenPort"] = port
	// Use host.docker.internal for container-to-host communication (works on Docker Desktop and Linux 20.10+)
	r.Outputs["DNSName"] = fmt.Sprintf("host.docker.internal:%d", port)
	r.ProviderMeta["aws_dns_name"] = fmt.Sprintf("cotton-lb-%s-%d.us-east-1.elb.amazonaws.com", r.ID, port)

	slog.Info("created LB proxy", "port", port, "urn", r.URN)
	return nil
}

func (lb *LBRuntime) DeleteLoadBalancer(r *core.Resource) error {
	lb.mu.Lock()
	proxy, ok := lb.proxies[r.URN]
	if ok {
		delete(lb.proxies, r.URN)
	}
	lb.mu.Unlock()

	if !ok {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	proxy.server.Shutdown(ctx)
	lb.lbPorts.Release(proxy.port)

	slog.Info("deleted LB proxy", "port", proxy.port, "urn", r.URN)
	return nil
}

func (lb *LBRuntime) ConfigureListener(listenerResource *core.Resource, s core.ResourceStore) error {
	lbRef, _ := listenerResource.Spec["LoadBalancerRef"].(string)
	if lbRef == "" {
		return nil
	}

	lb.mu.Lock()
	proxy, ok := lb.proxies[lbRef]
	lb.mu.Unlock()
	if !ok {
		return nil
	}

	// Find target group from default actions
	defaultActions, _ := listenerResource.Spec["DefaultActions"].([]map[string]any)
	for _, action := range defaultActions {
		actionType, _ := action["Type"].(string)
		if actionType == "forward" {
			tgRef, _ := action["TargetGroupRef"].(string)
			if tgRef == "" {
				continue
			}
			tg, err := s.Get(tgRef)
			if err != nil {
				continue
			}

			// Read targets from TG outputs
			targets, _ := tg.Outputs["Targets"].([]map[string]any)
			var endpoints []string
			for _, t := range targets {
				if ep, ok := t["Endpoint"].(string); ok {
					endpoints = append(endpoints, ep)
				}
			}

			proxy.mu.Lock()
			proxy.targets = endpoints
			proxy.mu.Unlock()

			slog.Info("configured LB listener", "targets", len(endpoints))
		}
	}

	return nil
}

// ShutdownAll gracefully shuts down all LB proxies.
func (lb *LBRuntime) ShutdownAll() {
	lb.mu.Lock()
	proxies := make(map[string]*lbProxy, len(lb.proxies))
	for k, v := range lb.proxies {
		proxies[k] = v
	}
	lb.mu.Unlock()

	for urn, proxy := range proxies {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		proxy.server.Shutdown(ctx)
		cancel()
		lb.lbPorts.Release(proxy.port)
		slog.Info("shutdown LB proxy", "port", proxy.port, "urn", urn)
	}

	lb.mu.Lock()
	lb.proxies = make(map[string]*lbProxy)
	lb.mu.Unlock()
}

// UpdateTargets updates the target list for a load balancer.
func (lb *LBRuntime) UpdateTargets(lbURN string, endpoints []string) {
	lb.mu.Lock()
	proxy, ok := lb.proxies[lbURN]
	lb.mu.Unlock()
	if !ok {
		return
	}

	proxy.mu.Lock()
	proxy.targets = endpoints
	proxy.mu.Unlock()
}

// GetPort returns the listen port for a load balancer, or 0 if not found.
func (lb *LBRuntime) GetPort(lbURN string) int {
	lb.mu.Lock()
	proxy, ok := lb.proxies[lbURN]
	lb.mu.Unlock()
	if !ok {
		return 0
	}
	return proxy.port
}

