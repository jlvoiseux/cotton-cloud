package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws/route53"
	"github.com/jlvoiseux/cotton_cloud/internal/dns"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// DNSInfo is what /_cotton/dns reports, for `cotton resolver`.
type DNSInfo struct {
	Address string   `json:"address"` // ip:port on the Mac
	Zones   []string `json:"zones"`   // without the final dot
}

func (a *App) dnsPort() int {
	_, port, _ := net.SplitHostPort(a.DNS.Addr)
	n, _ := strconv.Atoi(port)
	return n
}

func zoneNames(st *store.Store) ([]string, error) {
	zones, err := route53.Zones(st)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var names []string
	for _, z := range zones {
		if !seen[z.Name] {
			seen[z.Name] = true
			names = append(names, z.Name)
		}
	}
	return names, nil
}

func (a *App) dnsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		names, err := zoneNames(a.Store)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		info := DNSInfo{Address: a.DNS.Addr, Zones: []string{}}
		for _, n := range names {
			info.Zones = append(info.Zones, n[:len(n)-1])
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(info)
	})
}

// runCoreDNSSync keeps every running cluster's CoreDNS forwarding the
// hosted zones to the responder.
func (a *App) runCoreDNSSync(ctx context.Context) {
	for {
		a.syncCoreDNS(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func (a *App) syncCoreDNS(ctx context.Context) {
	names, err := zoneNames(a.Store)
	if err != nil {
		return
	}
	clusters, err := a.Store.List(model.KindEKSCluster)
	if err != nil {
		return
	}
	for _, c := range clusters {
		if c.Deleting || c.Phase != store.PhaseActive {
			continue
		}
		kube, err := a.Clusters.Kube(ctx, model.K3dClusterName(a.Config.Instance, c.ID))
		if err != nil {
			continue // stopped or not up yet
		}
		if changed, err := dns.SyncCoreDNS(ctx, kube, names, a.dnsPort()); err != nil {
			slog.Debug("coredns forwarding", "cluster", c.ID, "error", err)
		} else if changed {
			slog.Info("coredns forwarding updated", "cluster", c.ID, "zones", len(names))
		}
	}
}
