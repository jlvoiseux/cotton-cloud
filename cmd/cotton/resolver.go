package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/app"
)

// resolver prints the shell commands that point macOS at the responder for
// every hosted zone: one /etc/resolver file per zone, which needs sudo.
func resolver(args []string) error {
	cfg, err := app.ParseFlags("resolver", args)
	if err != nil {
		return err
	}
	resp, err := http.Get("http://" + cfg.Listen + "/_cotton/dns")
	if err != nil {
		return fmt.Errorf("is cotton serve running on %s? %w", cfg.Listen, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s: %s", resp.Status, b)
	}
	var info app.DNSInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return err
	}
	script, err := resolverScript(info)
	if err != nil {
		return err
	}
	fmt.Print(script)
	return nil
}

// zoneName is what a zone may be called in the script, which runs as root:
// nothing a shell could read as anything but a file name.
var zoneName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

func resolverScript(info app.DNSInfo) (string, error) {
	host, port, err := net.SplitHostPort(info.Address)
	if err != nil || net.ParseIP(host) == nil {
		return "", fmt.Errorf("unexpected DNS address %q", info.Address)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", fmt.Errorf("unexpected DNS address %q", info.Address)
	}
	if len(info.Zones) == 0 {
		return "# No hosted zones yet: create one (aws_route53_zone) and run this again.\n", nil
	}
	s := fmt.Sprintf("# Point macOS at Cotton Cloud's DNS (%s) for the Route 53 zones.\n# Run with: cotton resolver | sudo sh\nmkdir -p /etc/resolver\n", info.Address)
	for _, z := range info.Zones {
		if !zoneName.MatchString(z) || strings.Contains(z, "..") {
			return "", fmt.Errorf("refusing zone name %q: only a-z, 0-9, dots and dashes", z)
		}
		s += fmt.Sprintf("printf 'nameserver %s\\nport %s\\n' > '/etc/resolver/%s'\n", host, port, z)
	}
	return s, nil
}
