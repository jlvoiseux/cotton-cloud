package headlamp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func addCluster(st *store.Store, name, phase string, status model.EKSClusterStatus) {
	st.Create(model.KindEKSCluster, name, "", model.EKSClusterSpec{}, nil)
	st.UpdateStatus(model.KindEKSCluster, name, store.StatusUpdate{Phase: phase, Status: status})
}

func TestKubeconfigHasEveryActiveCluster(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	addCluster(st, "tools", store.PhaseActive, model.EKSClusterStatus{CAData: "Q0EtdG9vbHM="})
	addCluster(st, "dev", store.PhaseActive, model.EKSClusterStatus{CAData: "Q0EtZGV2"})
	addCluster(st, "stopped", store.PhaseStopped, model.EKSClusterStatus{CAData: "eA=="})
	addCluster(st, "creating", store.PhasePending, model.EKSClusterStatus{})

	clusters, err := Clusters(st, "cotton")
	if err != nil {
		t.Fatal(err)
	}
	if len(clusters) != 2 || clusters[0].Name != "dev" || clusters[1].Name != "tools" {
		t.Fatalf("clusters = %+v", clusters)
	}
	if want := "https://k3d-cotton-dev-server-0:6443"; clusters[0].Server != want {
		t.Errorf("server = %q, want %q", clusters[0].Server, want)
	}

	// client-go reads it as Headlamp does.
	cfg, err := clientcmd.Load([]byte(Kubeconfig(clusters)))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Contexts) != 2 || cfg.Contexts["dev"].Cluster != "dev" {
		t.Errorf("contexts = %v", cfg.Contexts)
	}
	if got := string(cfg.Clusters["tools"].CertificateAuthorityData); got != "CA-tools" {
		t.Errorf("CA = %q", got)
	}
	if tok := cfg.AuthInfos[cfg.Contexts["dev"].AuthInfo].Token; !strings.HasPrefix(tok, "k8s-aws-v1.") {
		t.Errorf("token = %q", tok)
	}

	// No cluster: still a valid kubeconfig, which Headlamp starts with.
	if _, err := clientcmd.Load([]byte(Kubeconfig(nil))); err != nil {
		t.Errorf("empty kubeconfig: %v", err)
	}
}

func TestSyncRewritesOnChange(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	h := &Headlamp{Instance: "t", Dir: t.TempDir()}
	path := filepath.Join(h.Dir, "kubeconfig")
	if err := h.Sync(st); err != nil {
		t.Fatal(err)
	}
	addCluster(st, "dev", store.PhaseActive, model.EKSClusterStatus{CAData: "eA=="})
	if err := h.Sync(st); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "k3d-t-dev-server-0") {
		t.Errorf("cluster not added:\n%s", b)
	}
	st.MarkDeleting(model.KindEKSCluster, "dev")
	h.Sync(st)
	b, _ = os.ReadFile(path)
	if strings.Contains(string(b), "k3d-t-dev-server-0") {
		t.Errorf("deleted cluster kept:\n%s", b)
	}
}

func TestClusterURL(t *testing.T) {
	if got := ClusterURL("http://127.0.0.1:4573/", "dev"); got != "http://127.0.0.1:4573/c/dev/" {
		t.Errorf("ClusterURL = %q", got)
	}
}

func TestProxy(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("headlamp " + r.URL.Path))
	}))
	defer backend.Close()
	up := false
	h := Proxy(func() (string, bool) { return backend.URL, up })

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("not up: %d", rec.Code)
	}
	up = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if rec.Code != 200 || rec.Body.String() != "headlamp /config" {
		t.Errorf("up: %d %q", rec.Code, rec.Body.String())
	}
}
