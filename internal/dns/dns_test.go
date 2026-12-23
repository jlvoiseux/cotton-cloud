package dns

import (
	"context"
	"fmt"
	"strings"
	"testing"

	mdns "github.com/miekg/dns"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/route53"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func record(t *testing.T, st *store.Store, zone string, rs route53.RecordSet) {
	t.Helper()
	ttl := int64(60)
	if rs.TTL == nil && rs.AliasTarget == nil {
		rs.TTL = &ttl
	}
	if _, err := st.Create(route53.KindRecordSet, zone+"|"+rs.Name+"|"+rs.Type+"|", zone, rs, nil); err != nil {
		t.Fatal(err)
	}
}

func values(v ...string) []route53.Value {
	var out []route53.Value
	for _, s := range v {
		out = append(out, route53.Value{Value: s})
	}
	return out
}

func setup(t *testing.T) *Responder {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	for id, name := range map[string]string{"Z1": "cottoncloud.internal.", "Z2": "dev.cottoncloud.internal."} {
		if _, err := st.Create(route53.KindZone, id, "", route53.ZoneSpec{Name: name}, nil); err != nil {
			t.Fatal(err)
		}
	}
	record(t, st, "Z1", route53.RecordSet{Name: "cottoncloud.internal.", Type: "SOA", ResourceRecords: values("ns-1.cotton.internal. hostmaster.cotton.internal. 1 7200 900 1209600 86400")})
	record(t, st, "Z1", route53.RecordSet{Name: "horde.cottoncloud.internal.", Type: "A", ResourceRecords: values("10.20.0.5", "10.20.0.6")})
	record(t, st, "Z1", route53.RecordSet{Name: "www.cottoncloud.internal.", Type: "CNAME", ResourceRecords: values("horde.cottoncloud.internal.")})
	record(t, st, "Z1", route53.RecordSet{Name: "ext.cottoncloud.internal.", Type: "CNAME", ResourceRecords: values("example.com.")})
	record(t, st, "Z1", route53.RecordSet{Name: "*.games.cottoncloud.internal.", Type: "A", ResourceRecords: values("10.20.0.9")})
	record(t, st, "Z1", route53.RecordSet{Name: "a.b.cottoncloud.internal.", Type: "TXT", ResourceRecords: values(`"hi there"`)})
	record(t, st, "Z1", route53.RecordSet{Name: "lb.cottoncloud.internal.", Type: "A", AliasTarget: &route53.AliasTarget{DNSName: "horde.cottoncloud.internal."}})
	record(t, st, "Z1", route53.RecordSet{Name: "loop1.cottoncloud.internal.", Type: "A", AliasTarget: &route53.AliasTarget{DNSName: "loop2.cottoncloud.internal."}})
	record(t, st, "Z1", route53.RecordSet{Name: "loop2.cottoncloud.internal.", Type: "A", AliasTarget: &route53.AliasTarget{DNSName: "loop1.cottoncloud.internal."}})
	record(t, st, "Z1", route53.RecordSet{Name: "devapi.cottoncloud.internal.", Type: "CNAME", ResourceRecords: values("api.dev.cottoncloud.internal.")})
	record(t, st, "Z2", route53.RecordSet{Name: "api.dev.cottoncloud.internal.", Type: "A", ResourceRecords: values("10.10.0.7")})
	return &Responder{Store: st, Addr: "127.0.0.1:0"}
}

func ask(r *Responder, name string, qtype uint16) *mdns.Msg {
	q := new(mdns.Msg)
	q.SetQuestion(name, qtype)
	return r.Answer(q)
}

func TestAnswers(t *testing.T) {
	r := setup(t)
	cases := []struct {
		name    string
		qtype   uint16
		rcode   int
		answers int
	}{
		{"horde.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 2},
		{"HORDE.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 2},
		{"horde.cottoncloud.internal.", mdns.TypeAAAA, mdns.RcodeSuccess, 0}, // no data
		{"www.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 3},      // CNAME + 2 A
		{"ext.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 1},      // CNAME out of the zone
		{"x.games.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 1},  // wildcard
		{"b.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 0},        // empty non-terminal
		{"missing.cottoncloud.internal.", mdns.TypeA, mdns.RcodeNameError, 0},
		{"lb.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 2},    // alias
		{"loop1.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 0}, // aliases of each other
		{"api.dev.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 1},
		{"devapi.cottoncloud.internal.", mdns.TypeA, mdns.RcodeSuccess, 2},      // CNAME into another zone
		{"horde.dev.cottoncloud.internal.", mdns.TypeA, mdns.RcodeNameError, 0}, // the child zone is authoritative
		{"example.com.", mdns.TypeA, mdns.RcodeRefused, 0},
		{"a.b.cottoncloud.internal.", mdns.TypeTXT, mdns.RcodeSuccess, 1},
	}
	for _, c := range cases {
		m := ask(r, c.name, c.qtype)
		if m.Rcode != c.rcode || len(m.Answer) != c.answers {
			t.Errorf("%s %s: rcode %s, %d answers %v; want %s, %d", c.name, mdns.TypeToString[c.qtype],
				mdns.RcodeToString[m.Rcode], len(m.Answer), m.Answer, mdns.RcodeToString[c.rcode], c.answers)
		}
	}
	if m := ask(r, "x.games.cottoncloud.internal.", mdns.TypeA); m.Answer[0].Header().Name != "x.games.cottoncloud.internal." {
		t.Errorf("wildcard owner = %s", m.Answer[0].Header().Name)
	}
	if m := ask(r, "missing.cottoncloud.internal.", mdns.TypeA); len(m.Ns) != 1 || m.Ns[0].Header().Rrtype != mdns.TypeSOA {
		t.Errorf("NXDOMAIN without SOA: %v", m.Ns)
	}
}

func TestServe(t *testing.T) {
	r := setup(t)
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(context.Background())
	for _, net := range []string{"udp", "tcp"} {
		c := &mdns.Client{Net: net}
		q := new(mdns.Msg)
		q.SetQuestion("horde.cottoncloud.internal.", mdns.TypeA)
		m, _, err := c.Exchange(q, r.Addr)
		if err != nil || len(m.Answer) != 2 {
			t.Errorf("%s: %v %v", net, m, err)
		}
	}
}

// A UDP reply too large for the client is truncated; over TCP it is whole.
func TestTruncate(t *testing.T) {
	r := setup(t)
	var many []string
	for i := range 100 {
		many = append(many, fmt.Sprintf("10.30.0.%d", i+1))
	}
	record(t, r.Store, "Z1", route53.RecordSet{Name: "big.cottoncloud.internal.", Type: "A", ResourceRecords: values(many...)})
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(context.Background())
	for _, net := range []string{"udp", "tcp"} {
		c := &mdns.Client{Net: net}
		q := new(mdns.Msg)
		q.SetQuestion("big.cottoncloud.internal.", mdns.TypeA)
		m, _, err := c.Exchange(q, r.Addr)
		if err != nil {
			t.Fatalf("%s: %v", net, err)
		}
		if wantTC := net == "udp"; m.Truncated != wantTC || (!wantTC && len(m.Answer) != 100) {
			t.Errorf("%s: truncated %v, %d answers", net, m.Truncated, len(m.Answer))
		}
	}
}

func TestSyncCoreDNS(t *testing.T) {
	ctx := context.Background()
	kube := fake.NewClientset(
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "coredns", Namespace: "kube-system"},
			Data: map[string]string{"NodeHosts": "172.18.0.2 k3d-dev-server-0\n192.168.65.254 host.k3d.internal\n"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "coredns", Namespace: "kube-system"}},
	)
	changed, err := SyncCoreDNS(ctx, kube, []string{"dev.cottoncloud.internal.", "cottoncloud.internal."}, 5300, "s3.cotton.internal")
	if err != nil || !changed {
		t.Fatalf("first sync: %v %v", changed, err)
	}
	cm, _ := kube.CoreV1().ConfigMaps("kube-system").Get(ctx, "coredns-custom", metav1.GetOptions{})
	got := cm.Data["cotton-route53.server"]
	if !strings.Contains(got, "cottoncloud.internal. dev.cottoncloud.internal. {") || !strings.Contains(got, "forward . 192.168.65.254:5300") {
		t.Errorf("server block = %s", got)
	}
	if !strings.Contains(got, "s3.cotton.internal {") || !strings.Contains(got, `rewrite name regex (.+)\.s3\.cotton\.internal\.?$ s3.cotton.internal answer auto`) {
		t.Errorf("no bucket names in %s", got)
	}
	d, _ := kube.AppsV1().Deployments("kube-system").Get(ctx, "coredns", metav1.GetOptions{})
	if d.Spec.Template.Annotations["cotton.cloud/coredns-custom"] == "" {
		t.Error("coredns not restarted")
	}
	if changed, _ := SyncCoreDNS(ctx, kube, []string{"cottoncloud.internal.", "dev.cottoncloud.internal."}, 5300, "s3.cotton.internal"); changed {
		t.Error("unchanged zones rewrote the config")
	}
	// CoreDNS not restarted with the config it has: done on the next pass.
	d.Spec.Template.Annotations = nil
	kube.AppsV1().Deployments("kube-system").Update(ctx, d, metav1.UpdateOptions{})
	if changed, err := SyncCoreDNS(ctx, kube, []string{"cottoncloud.internal.", "dev.cottoncloud.internal."}, 5300, "s3.cotton.internal"); !changed || err != nil {
		t.Errorf("a missed restart: %v %v", changed, err)
	}
	// The server node restarted: k3s wrote its hosts anew, without the Mac.
	hosts, _ := kube.CoreV1().ConfigMaps("kube-system").Get(ctx, "coredns", metav1.GetOptions{})
	hosts.Data["NodeHosts"] = "172.18.0.2 k3d-dev-server-0\n"
	kube.CoreV1().ConfigMaps("kube-system").Update(ctx, hosts, metav1.UpdateOptions{})
	if changed, err := SyncCoreDNS(ctx, kube, nil, 5300, "s3.cotton.internal"); !changed || err != nil {
		t.Errorf("removing every zone: %v %v", changed, err)
	}
	cm, _ = kube.CoreV1().ConfigMaps("kube-system").Get(ctx, "coredns-custom", metav1.GetOptions{})
	if got := cm.Data["cotton-route53.server"]; strings.Contains(got, "192.168.65.254:5300") || !strings.Contains(got, "192.168.65.254 host.k3d.internal") {
		t.Errorf("without zones: %s", got)
	}
}
