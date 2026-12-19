package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/app"
	"github.com/jlvoiseux/cotton_cloud/internal/environments"
)

// fetchEndpoints asks a running instance where its services are.
func fetchEndpoints(cfg app.Config) (*app.Endpoints, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+cfg.Listen+"/_cotton/endpoints", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("is cotton serve running on %s? %w", cfg.Listen, err)
	}
	defer resp.Body.Close()
	var e app.Endpoints
	if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
		return nil, err
	}
	return &e, nil
}

func endpoints(args []string) error {
	cfg, err := app.ParseFlags("endpoints", args)
	if err != nil {
		return err
	}
	e, err := fetchEndpoints(cfg)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SERVICE\tFROM THE MAC\tFROM VPC NETWORKS\tREADY")
	fmt.Fprintf(w, "api\t%s\t%s\t%v\n", e.API.Host, e.API.Network, e.API.Ready)
	if e.Console != "" {
		fmt.Fprintf(w, "console\t%s\t-\t%v\n", e.Console, true)
	}
	names := make([]string, 0, len(e.Services))
	for n := range e.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s := e.Services[n]
		fmt.Fprintf(w, "%s\t%s\t%s\t%v\n", n, s.Host, s.Network, s.Ready)
	}
	return w.Flush()
}

// env prints the environment that points the AWS CLI, the SDKs, the AWS
// provider and the S3 backend at this instance: eval "$(cotton env)".
func env(args []string) error {
	cfg, err := app.ParseFlags("env", args)
	if err != nil {
		return err
	}
	e, err := fetchEndpoints(cfg)
	if err != nil {
		return err
	}
	// localhost, not 127.0.0.1: S3 Control prefixes the host with the
	// account ID, and 123456789012.localhost resolves where an IP cannot.
	fmt.Printf("export AWS_ENDPOINT_URL=http://localhost:%s\n", portOfURL(e.API.Host))
	if s3, ok := e.Services["s3"]; ok && s3.Host != "" {
		fmt.Printf("export AWS_ENDPOINT_URL_S3=%s\n", s3.Host)
	}
	fmt.Printf("export AWS_REGION=%s\n", cfg.Region)
	fmt.Println("export AWS_ACCESS_KEY_ID=cotton")
	fmt.Println("export AWS_SECRET_ACCESS_KEY=cotton")
	fmt.Println("export AWS_EC2_METADATA_DISABLED=true")
	return nil
}

func portOfURL(u string) string {
	for i := len(u) - 1; i >= 0; i-- {
		if u[i] == ':' {
			return u[i+1:]
		}
	}
	return u
}

// setEnvironment stops or starts an environment: cotton stop dev.
func setEnvironment(cmd string, args []string) error {
	if len(args) == 0 || args[0] == "" || args[0][0] == '-' {
		return fmt.Errorf("usage: cotton %s ENV [flags]", cmd)
	}
	env := args[0]
	cfg, err := app.ParseFlags(cmd, args[1:])
	if err != nil {
		return err
	}
	resp, err := http.Post("http://"+cfg.Listen+"/_cotton/environments/"+url.PathEscape(env)+"/"+cmd, "", nil)
	if err != nil {
		return fmt.Errorf("is cotton serve running on %s? %w", cfg.Listen, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s: %s", resp.Status, b)
	}
	verb := map[string]string{"stop": "stopping", "start": "starting"}[cmd]
	fmt.Printf("%s %s: see cotton envs, or the console\n", verb, env)
	return nil
}

func listEnvironments(args []string) error {
	cfg, err := app.ParseFlags("envs", args)
	if err != nil {
		return err
	}
	resp, err := http.Get("http://" + cfg.Listen + "/_cotton/environments")
	if err != nil {
		return fmt.Errorf("is cotton serve running on %s? %w", cfg.Listen, err)
	}
	defer resp.Body.Close()
	var envs []environments.Environment
	if err := json.NewDecoder(resp.Body).Decode(&envs); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ENV\tSTATE\tCLUSTERS\tDATABASES")
	for _, e := range envs {
		state := "running"
		if e.Stopped {
			state = "stopped"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Name, state, strings.Join(e.Clusters, ","), strings.Join(e.Databases, ","))
	}
	return w.Flush()
}
