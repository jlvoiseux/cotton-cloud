package autoscaler

import (
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func TestListenersAppliedAndPrune(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	l := &Listeners{Instance: "cc", Store: st}
	defer l.Shutdown()
	if _, known := l.Applied("dev"); known {
		t.Fatal("unserved cluster known")
	}
	port, err := l.Ensure("dev")
	if err != nil {
		t.Fatal(err)
	}
	if applied, known := l.Applied("dev"); !known || applied != 0 {
		t.Fatalf("before deploying: %d, %v", applied, known)
	}
	if err := l.SetApplied("dev", port); err != nil {
		t.Fatal(err)
	}

	// A restart: the deployment is still known.
	l.Shutdown()
	l = &Listeners{Instance: "cc", Store: st}
	defer l.Shutdown()
	if applied, known := l.Applied("dev"); !known || applied != port {
		t.Fatalf("after a restart: %d, %v; want %d", applied, known, port)
	}
	if again, err := l.Ensure("dev"); err != nil || again != port {
		t.Errorf("port after a restart = %d, %v; want %d", again, err, port)
	}

	// The cluster is deleted, possibly while Cotton Cloud was down.
	st.Create(KindEndpoint, "gone", "", endpointSpec{Port: 1}, nil)
	l.Prune(func(c string) bool { return c == "dev" })
	if _, known := l.Applied("gone"); known {
		t.Error("endpoint of a deleted cluster kept")
	}
	if _, known := l.Applied("dev"); !known {
		t.Error("live cluster forgotten")
	}
	l.Prune(func(string) bool { return false })
	if _, known := l.Applied("dev"); known || len(l.servers) != 0 {
		t.Error("deleted cluster still served")
	}
}
