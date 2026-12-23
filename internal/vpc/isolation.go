package vpc

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
)

// Isolation keeps VPCs apart by address. Docker Engine drops what goes from
// one network to another, but OrbStack routes it, so a pod could open
// connections to any VPC's databases. Every cluster node therefore drops
// new connections to the networks of the VPCs it is not attached to, for
// its pods and for itself. A peering attaches a node to the accepter's
// network, which opens the way there.
//
// Nodes are the place for it: they are what runs workloads, they have
// iptables, and the rules go with them, where rules in Docker's VM would
// outlive Cotton Cloud. A privileged pod can remove them.
type Isolation struct {
	Instance string
	Docker   runtime.Docker

	// mu orders the passes of the VPC and peering reconcilers on a node, so
	// the last rules written follow the last look at its networks.
	mu sync.Mutex
}

const isolationChain = "COTTON-VPC"

// isolate refreshes the rules of the given containers, cluster nodes all.
// The rules do not survive a node's restart: the resync brings them back.
func (i *Isolation) isolate(ctx context.Context, nodes []string) error {
	if i == nil || len(nodes) == 0 {
		return nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	networks, err := i.Docker.ListNetworks(ctx, map[string]string{
		runtime.LabelManaged: "true", runtime.LabelInstance: i.Instance, runtime.LabelKind: model.KindVPC})
	if err != nil {
		return err
	}
	subnets := map[string][]string{}
	for _, n := range networks {
		if subnets[n], err = i.Docker.NetworkSubnets(ctx, n); err != nil {
			return err
		}
	}
	// Every node is isolated, even if another fails.
	var errs []error
	for _, node := range nodes {
		info, err := i.Docker.InspectContainer(ctx, node)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if info == nil || !info.Running {
			continue
		}
		var closed []string
		for _, n := range networks {
			if _, attached := info.Networks[n]; !attached {
				closed = append(closed, subnets[n]...)
			}
		}
		code, out, err := i.Docker.Exec(ctx, node, []string{"sh", "-c", isolationScript(closed)})
		if err == nil && code != 0 {
			err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(out))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("isolate %s: %w", node, err))
		}
	}
	return errors.Join(errs...)
}

// isolationScript replaces the chain's rules at once, so there is no moment
// without them, and makes sure forwarded (pods') and local packets pass it.
func isolationScript(closed []string) string {
	rules := `*mangle\n:` + isolationChain + ` - [0:0]\n`
	for _, s := range closed {
		// VPC networks have no IPv6.
		if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is4() {
			rules += "-A " + isolationChain + " -d " + p.String() + ` -m conntrack --ctstate NEW -j DROP\n`
		}
	}
	return "printf '" + rules + `COMMIT\n' | ` + iptables + "-restore --noflush || exit 4; " +
		"for c in FORWARD OUTPUT; do " + iptables + " -t mangle -C $c -j " + isolationChain + " 2>/dev/null || " +
		iptables + " -t mangle -I $c -j " + isolationChain + " || exit 4; done"
}
