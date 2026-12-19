package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"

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
	fmt.Print(resolverScript(info))
	return nil
}

func resolverScript(info app.DNSInfo) string {
	host, port, _ := net.SplitHostPort(info.Address)
	if len(info.Zones) == 0 {
		return "# No hosted zones yet: create one (aws_route53_zone) and run this again.\n"
	}
	s := fmt.Sprintf("# Point macOS at Cotton Cloud's DNS (%s) for the Route 53 zones.\n# Run with: cotton resolver | sudo sh\nmkdir -p /etc/resolver\n", info.Address)
	for _, z := range info.Zones {
		s += fmt.Sprintf("printf 'nameserver %s\\nport %s\\n' > /etc/resolver/%s\n", host, port, z)
	}
	return s
}
