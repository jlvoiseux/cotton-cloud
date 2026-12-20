package main

import (
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
)

// resolver prints the shell commands that point macOS at the responder:
// one /etc/resolver file for homeDomain, which covers every zone under it,
// and one per other hosted zone. Writing them needs sudo, so zones under
// homeDomain need it once only. "cotton resolver remove" prints the
// commands that delete them all.
func resolver(args []string) error {
	remove := len(args) > 0 && args[0] == "remove"
	if remove {
		args = args[1:]
	}
	cfg, err := app.ParseFlags("resolver", args)
	if err != nil {
		return err
	}
	if remove {
		script, err := resolverRemoveScript(cfg.Instance)
		if err != nil {
			return err
		}
		fmt.Print(script)
		return nil
	}
	var info app.DNSInfo
	if err := call(cfg, http.MethodGet, "/_cotton/dns", nil, &info); err != nil {
		return err
	}
	script, err := resolverScript(cfg.Instance, info)
	if err != nil {
		return err
	}
	fmt.Print(script)
	return nil
}

// zoneName and instanceName are what a zone and an instance may be called
// in the script, which runs as root: nothing a shell could read as anything
// but a file name or a word.
var (
	zoneName     = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	instanceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
)

// homeDomain is Cotton Cloud's own domain: a zone under it (dev.cottoncloud.internal)
// resolves on the Mac with no new /etc/resolver file.
const homeDomain = "cottoncloud.internal"

// underHome reports a zone that homeDomain's resolver file covers.
func underHome(zone string) bool {
	return zone == homeDomain || strings.HasSuffix(zone, "."+homeDomain)
}

// resolverMarker is the first line of every file the script writes, so a
// later run removes the files of zones that are gone, and only those.
func resolverMarker(instance string) string { return "# cotton-cloud:" + instance }

// privateZone reports whether macOS may send a zone's queries to Cotton
// Cloud: only names under a top-level domain that is not delegated on the
// Internet (corp.internal, dev.test, corp.lan) or under home.arpa, so a
// zone named com or github.com cannot take over real names. .local
// (multicast DNS) and .localhost are refused too.
func privateZone(zone string) error {
	labels := strings.Split(zone, ".")
	tld := labels[len(labels)-1]
	switch {
	case tld == "local" || tld == "localhost":
		return fmt.Errorf("refusing zone %q: .%s names are not for DNS servers", zone, tld)
	case zone == "home.arpa" || strings.HasSuffix(zone, ".home.arpa"):
		return nil
	}
	if _, icann := publicsuffix.PublicSuffix(tld); icann {
		return fmt.Errorf("refusing zone %q: .%s is a real top-level domain, and the Mac would ask Cotton Cloud for every name in the zone; use a private one such as .internal", zone, tld)
	}
	return nil
}

func resolverScript(instance string, info app.DNSInfo) (string, error) {
	if !instanceName.MatchString(instance) {
		return "", fmt.Errorf("refusing instance name %q", instance)
	}
	host, port, err := net.SplitHostPort(info.Address)
	if err != nil || net.ParseIP(host) == nil {
		return "", fmt.Errorf("unexpected DNS address %q", info.Address)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", fmt.Errorf("unexpected DNS address %q", info.Address)
	}
	zones := []string{homeDomain}
	var skipped []string
	for _, z := range info.Zones {
		if !zoneName.MatchString(z) || strings.Contains(z, "..") {
			return "", fmt.Errorf("refusing zone name %q: only a-z, 0-9, dots and dashes", z)
		}
		if underHome(z) {
			continue
		}
		if err := privateZone(z); err != nil {
			skipped = append(skipped, "# Skipped: "+err.Error()+"\n")
			continue
		}
		zones = append(zones, z)
	}
	marker := resolverMarker(instance)
	s := fmt.Sprintf("# Point macOS at Cotton Cloud's DNS (%s) for %s and the Route 53 zones.\n# Run with: cotton resolver | sudo sh   (undo: cotton resolver remove | sudo sh)\n", info.Address, homeDomain)
	s += strings.Join(skipped, "")
	s += "mkdir -p /etc/resolver\n"
	s += removeLoop(marker, zones)
	for _, z := range zones {
		s += fmt.Sprintf("printf '%s\\nnameserver %s\\nport %s\\n' > '/etc/resolver/%s'\n", marker, host, port, z)
	}
	return s, nil
}

func resolverRemoveScript(instance string) (string, error) {
	if !instanceName.MatchString(instance) {
		return "", fmt.Errorf("refusing instance name %q", instance)
	}
	return "# Remove the /etc/resolver files Cotton Cloud wrote for this instance.\n# Run with: cotton resolver remove | sudo sh\n" +
		removeLoop(resolverMarker(instance), nil), nil
}

// removeLoop deletes the resolver files that start with marker, except
// those of keep.
func removeLoop(marker string, keep []string) string {
	s := "for f in /etc/resolver/*; do\n" +
		"  [ -f \"$f\" ] && [ \"$(head -n 1 \"$f\")\" = '" + marker + "' ] || continue\n"
	if len(keep) > 0 {
		s += "  case \"${f##*/}\" in '" + strings.Join(keep, "'|'") + "') continue ;; esac\n"
	}
	return s + "  rm -f \"$f\"\ndone\n"
}
