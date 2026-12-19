package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/server"
)

// apiClient bounds calls to the internal API, which all answer at once.
var apiClient = &http.Client{Timeout: 30 * time.Second}

// call sends a request to a running instance's internal API at path, and
// decodes the JSON answer into out, unless out is nil.
func call(cfg app.Config, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequest(method, "http://"+cfg.Listen+path, body)
	if err != nil {
		return err
	}
	if err := authorize(cfg, req); err != nil {
		return err
	}
	resp, err := apiClient.Do(req)
	if err != nil {
		return fmt.Errorf("is cotton serve running on %s? %w", cfg.Listen, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// authorize adds the operator token that cotton serve keeps in the data
// directory, which the internal API's operator endpoints require.
func authorize(cfg app.Config, req *http.Request) error {
	token, err := server.ReadToken(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("operator token (is cotton serve running with -data-dir %s?): %w", cfg.DataDir, err)
	}
	req.Header.Set(server.TokenHeader, token)
	return nil
}

// fetchEndpoints asks a running instance where its services are.
func fetchEndpoints(cfg app.Config) (*app.Endpoints, error) {
	var e app.Endpoints
	if err := call(cfg, http.MethodGet, "/_cotton/endpoints", nil, &e); err != nil {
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
	for _, group := range []map[string]app.Endpoint{e.Services, e.Databases} {
		for _, n := range slices.Sorted(maps.Keys(group)) {
			s := group[n]
			fmt.Fprintf(w, "%s\t%s\t%s\t%v\n", n, s.Host, s.Network, s.Ready)
		}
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
	// localhost, not 127.0.0.1: the S3 Control client prefixes the host
	// with the account ID, and 123456789012.localhost resolves to the
	// loopback where 123456789012.127.0.0.1 resolves nowhere.
	api, err := url.Parse(e.API.Host)
	if err != nil {
		return err
	}
	fmt.Printf("export AWS_ENDPOINT_URL=http://localhost:%s\n", api.Port())
	if s3, ok := e.Services["s3"]; ok && s3.Host != "" {
		fmt.Printf("export AWS_ENDPOINT_URL_S3=%s\n", s3.Host)
	}
	fmt.Printf("export AWS_REGION=%s\n", cfg.Region)
	fmt.Println("export AWS_ACCESS_KEY_ID=cotton")
	fmt.Println("export AWS_SECRET_ACCESS_KEY=cotton")
	fmt.Println("export AWS_EC2_METADATA_DISABLED=true")
	return nil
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
	if err := call(cfg, http.MethodPost, "/_cotton/environments/"+url.PathEscape(env)+"/"+cmd, nil, nil); err != nil {
		return err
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
	var envs []environments.Environment
	if err := call(cfg, http.MethodGet, "/_cotton/environments", nil, &envs); err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ENV\tSTATE\tBRING-UP\tCLUSTERS\tDATABASES")
	for _, e := range envs {
		state := "running"
		if e.Stopped {
			state = "stopped"
		}
		bringUp := "-"
		if e.BringUp > 0 {
			bringUp = e.BringUp.Round(time.Second).String()
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Name, state, bringUp, strings.Join(e.Clusters, ","), strings.Join(e.Databases, ","))
	}
	return w.Flush()
}

func showUsage(args []string) error {
	cfg, err := app.ParseFlags("usage", args)
	if err != nil {
		return err
	}
	var rep app.UsageReport
	if err := call(cfg, http.MethodGet, "/_cotton/usage", nil, &rep); err != nil {
		return err
	}
	for _, warning := range rep.Warnings {
		fmt.Println("warning:", warning)
	}
	fmt.Printf("Docker VM: %s memory, %d CPUs", model.FormatBytes(rep.VM.MemBytes), rep.VM.CPUs)
	if rep.VM.DiskKnown {
		fmt.Printf(", disk %s used of %s", model.FormatBytes(rep.VM.DiskUsed), model.FormatBytes(rep.VM.DiskBytes))
	}
	fmt.Println()
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "LINE\tUSED\tTARGET\t")
	for _, l := range rep.Lines {
		used, flag := "?", ""
		if l.Known {
			used = model.FormatBytes(l.Used)
		}
		if l.Over() {
			flag = "OVER"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", l.Name, used, model.FormatBytes(l.Target), flag)
	}
	w.Flush()
	if len(rep.Orphans) > 0 {
		fmt.Println("\norphaned storage (delete it from the console's Usage page):")
		w = tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		for _, o := range rep.Orphans {
			size := "?"
			if o.Size >= 0 {
				size = model.FormatBytes(o.Size)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", o.Kind, o.Name, size)
		}
		w.Flush()
	}
	return nil
}

func setBudget(args []string) error {
	if len(args) < 2 || args[0] == "" || args[0][0] == '-' {
		return fmt.Errorf("usage: cotton budget LINE SIZE [flags]")
	}
	cfg, err := app.ParseFlags("budget", args[2:])
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"target": args[1]})
	if err := call(cfg, http.MethodPut, "/_cotton/budget/"+url.PathEscape(args[0]), bytes.NewReader(body), nil); err != nil {
		return err
	}
	fmt.Printf("%s: target %s\n", args[0], args[1])
	return nil
}
