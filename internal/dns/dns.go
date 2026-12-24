// Package dns answers DNS queries from the Route 53 hosted zones.
//
// The responder listens on the Mac's loopback (UDP and TCP). macOS sends
// it the queries for each zone through /etc/resolver files (see `cotton
// resolver`); clusters reach it through their CoreDNS, which forwards the
// zones to host.k3d.internal over TCP (see corefile).
//
// It is authoritative for the zones and nothing else: queries outside
// every zone are refused. CNAMEs and alias records are followed within
// the zones; wildcards match as in Route 53.
package dns

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"

	mdns "github.com/miekg/dns"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/route53"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Responder serves the zones in the store.
type Responder struct {
	Store *store.Store
	Addr  string // host:port, both UDP and TCP

	udp, tcp *mdns.Server
}

// Start listens; Addr is updated to the bound address (port 0 picks one,
// the same for UDP and TCP).
func (r *Responder) Start() error {
	pc, err := net.ListenPacket("udp", r.Addr)
	if err != nil {
		return fmt.Errorf("dns: %w", err)
	}
	l, err := net.Listen("tcp", pc.LocalAddr().String())
	if err != nil {
		pc.Close()
		return fmt.Errorf("dns: %w", err)
	}
	r.Addr = pc.LocalAddr().String()
	r.udp = &mdns.Server{PacketConn: pc, Handler: r}
	r.tcp = &mdns.Server{Listener: l, Handler: r}
	go r.udp.ActivateAndServe()
	go r.tcp.ActivateAndServe()
	return nil
}

func (r *Responder) Shutdown(ctx context.Context) {
	if r.udp != nil {
		r.udp.ShutdownContext(ctx)
	}
	if r.tcp != nil {
		r.tcp.ShutdownContext(ctx)
	}
}

func (r *Responder) ServeDNS(w mdns.ResponseWriter, req *mdns.Msg) {
	m := r.Answer(req)
	if _, udp := w.RemoteAddr().(*net.UDPAddr); udp {
		// A reply larger than the client takes is cut and marked
		// truncated: the client retries over TCP.
		size := mdns.MinMsgSize
		if opt := req.IsEdns0(); opt != nil {
			size = int(opt.UDPSize())
		}
		m.Truncate(size)
	}
	if err := w.WriteMsg(m); err != nil {
		slog.Debug("dns write", "error", err)
	}
}

// Answer builds the response to a query.
func (r *Responder) Answer(req *mdns.Msg) *mdns.Msg {
	m := new(mdns.Msg)
	m.SetReply(req)
	m.Authoritative = true
	if len(req.Question) != 1 || req.Opcode != mdns.OpcodeQuery {
		m.Rcode = mdns.RcodeNotImplemented
		return m
	}
	q := req.Question[0]
	zones, err := route53.Zones(r.Store)
	if err != nil {
		m.Rcode = mdns.RcodeServerFailure
		return m
	}
	zone, ok := zoneFor(zones, q.Name)
	if !ok {
		m.Authoritative = false
		m.Rcode = mdns.RcodeRefused
		return m
	}
	view, err := r.view(zone)
	if err != nil {
		m.Rcode = mdns.RcodeServerFailure
		return m
	}
	name := strings.ToLower(q.Name)
	seen := map[string]bool{}
	for range maxChain {
		if seen[name] {
			break
		}
		seen[name] = true
		sets, exists := view.lookup(name)
		if !exists {
			if len(m.Answer) == 0 {
				m.Rcode = mdns.RcodeNameError
			}
			m.Ns = append(m.Ns, view.soa()...)
			return m
		}
		if cname, ok := sets["CNAME"]; ok && q.Qtype != mdns.TypeCNAME {
			rrs := view.rrs(name, cname, q.Qtype, maxChain)
			m.Answer = append(m.Answer, rrs...)
			if len(rrs) == 0 {
				break
			}
			target := strings.ToLower(rrs[0].(*mdns.CNAME).Target)
			z, ok := zoneFor(zones, target)
			if !ok {
				return m // outside every zone: the client resolves it
			}
			if z.ID != zone.ID {
				zone = z
				if view, err = r.view(zone); err != nil {
					m.Rcode = mdns.RcodeServerFailure
					return m
				}
			}
			name = target
			continue
		}
		var rrs []mdns.RR
		for _, typ := range typesFor(q.Qtype) {
			if rs, ok := sets[typ]; ok {
				rrs = append(rrs, view.rrs(name, rs, q.Qtype, maxChain)...)
			}
		}
		if len(rrs) == 0 {
			m.Ns = append(m.Ns, view.soa()...)
		}
		m.Answer = append(m.Answer, rrs...)
		return m
	}
	return m
}

func typesFor(qtype uint16) []string {
	if qtype == mdns.TypeANY {
		return []string{"A", "AAAA", "CAA", "MX", "NS", "SOA", "SRV", "TXT"}
	}
	return []string{mdns.TypeToString[qtype]}
}

// zoneFor returns the most specific zone holding name.
func zoneFor(zones []route53.Zone, name string) (route53.Zone, bool) {
	name = strings.ToLower(mdns.Fqdn(name))
	var best route53.Zone
	found := false
	for _, z := range zones {
		if (name == z.Name || strings.HasSuffix(name, "."+z.Name)) && (!found || len(z.Name) > len(best.Name)) {
			best, found = z, true
		}
	}
	return best, found
}

// view is one zone's record sets by name and type.
type view struct {
	zone  route53.Zone
	names map[string]map[string][]route53.RecordSet
	all   map[string]bool // every name, and the names between them and the apex
}

func (r *Responder) view(zone route53.Zone) (*view, error) {
	recs, err := route53.Records(r.Store, zone.ID)
	if err != nil {
		return nil, err
	}
	v := &view{zone: zone, names: map[string]map[string][]route53.RecordSet{}, all: map[string]bool{}}
	for _, rs := range recs {
		if v.names[rs.Name] == nil {
			v.names[rs.Name] = map[string][]route53.RecordSet{}
		}
		v.names[rs.Name][rs.Type] = append(v.names[rs.Name][rs.Type], rs)
		// Empty non-terminals exist (NOERROR, no data).
		for n := rs.Name; n != zone.Name && n != "."; n = n[strings.Index(n, ".")+1:] {
			v.all[n] = true
		}
	}
	return v, nil
}

// lookup finds a name's sets, falling back to the closest wildcard.
func (v *view) lookup(name string) (map[string][]route53.RecordSet, bool) {
	if sets, ok := v.names[name]; ok {
		return sets, true
	}
	if v.all[name] || name == v.zone.Name {
		return map[string][]route53.RecordSet{}, true
	}
	for n := name; n != v.zone.Name && strings.Contains(n, "."); {
		n = n[strings.Index(n, ".")+1:]
		if sets, ok := v.names["*."+n]; ok {
			return sets, true
		}
		if v.all[n] {
			break // an existing name blocks wildcards above it
		}
	}
	return nil, false
}

// soa is the zone's SOA, for the authority section of negative answers.
func (v *view) soa() []mdns.RR {
	return v.rrs(v.zone.Name, v.names[v.zone.Name]["SOA"], mdns.TypeSOA, 0)
}

// maxChain bounds the CNAMEs, and the aliases, followed for one answer:
// they may form a loop.
const maxChain = 8

// rrs turns sets into answers for owner; aliases, up to a chain of
// aliases, resolve to their target's records of the queried type.
func (v *view) rrs(owner string, sets []route53.RecordSet, qtype uint16, aliases int) []mdns.RR {
	var out []mdns.RR
	for _, rs := range sets {
		if a := rs.AliasTarget; a != nil {
			target, ok := v.names[a.DNSName]
			if !ok || aliases == 0 {
				continue
			}
			for _, rr := range v.rrs(a.DNSName, target[rs.Type], qtype, aliases-1) {
				rr.Header().Name = owner
				rr.Header().Ttl = 60
				out = append(out, rr)
			}
			continue
		}
		ttl := int64(300)
		if rs.TTL != nil {
			ttl = *rs.TTL
		}
		for _, val := range rs.Values() {
			rr, err := mdns.NewRR(fmt.Sprintf("%s %d IN %s %s", owner, ttl, rs.Type, val))
			if err != nil || rr == nil {
				slog.Debug("dns record", "name", owner, "type", rs.Type, "value", val, "error", err)
				continue
			}
			out = append(out, rr)
		}
	}
	return out
}
