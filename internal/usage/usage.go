// Package usage measures what the platform costs the Mac: the Docker VM's
// memory and disk, volumes, buckets, images, and the memory caps of nodes
// and databases. Each measure is a budget line with a target; the console's
// Usage page shows them, and Prometheus alerts on lines over their target.
package usage

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/jlvoiseux/cotton-cloud/internal/metrics"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// KindBudget holds a budget line's target, keyed by the line's name. A
// line without a record has its default target.
const KindBudget = "budget-line"

// BudgetSpec is a target in bytes.
type BudgetSpec struct {
	Target int64 `json:"target"`
}

// Line is one budget line.
type Line struct {
	Name        string
	Description string
	Used        int64
	Target      int64
	Known       bool // false until first measured
}

// Over reports whether the line is over its target.
func (l Line) Over() bool { return l.Known && l.Target > 0 && l.Used > l.Target }

// Lines in display order, with their default targets.
var lines = []struct {
	Name, Description string
	Default           int64
}{
	{"vm-memory", "memory used by every container in the Docker VM", 36 * model.GiB},
	{"vm-disk", "used space on the Docker VM's disk", 300 * model.GiB},
	{"node-memory", "memory caps of all cluster nodes (control planes included)", 24 * model.GiB},
	{"db-memory", "memory caps of all databases", 4 * model.GiB},
	{"volumes", "Docker volumes: cluster storage (gp3, gp3-retain), databases, monitoring", 200 * model.GiB},
	{"buckets", "objects in S3 buckets", 70 * model.GiB},
	{"images", "images: Docker's own, the ECR registry's and the public registry caches", 40 * model.GiB},
	{"st1", "the Mac folders behind the st1 volume class", 60 * model.GiB},
}

// lineNames lists the budget lines.
func lineNames() []string {
	var out []string
	for _, l := range lines {
		out = append(out, l.Name)
	}
	return out
}

// SetTarget records a line's target.
func SetTarget(st *store.Store, line string, target int64) error {
	known := false
	for _, l := range lines {
		known = known || l.Name == line
	}
	if !known {
		return fmt.Errorf("unknown budget line %q (lines: %s)", line, strings.Join(lineNames(), ", "))
	}
	if _, err := st.Get(KindBudget, line); err == nil {
		return st.UpdateSpec(KindBudget, line, BudgetSpec{Target: target})
	}
	_, err := st.Create(KindBudget, line, "", BudgetSpec{Target: target}, nil)
	return err
}

// VMState is the Docker VM as last measured.
type VMState struct {
	MemBytes  int64
	CPUs      int
	DiskBytes int64 // size of the disk Docker's data lives on
	DiskUsed  int64
	DiskKnown bool
}

// Report is the latest measures.
type Report struct {
	Time    time.Time
	VM      VMState
	Lines   []Line
	Volumes map[string]int64
	Buckets map[string]int64
	// Containers are the instance's containers, from docker stats.
	Containers []runtime.ContainerStats
	// Warnings are problems with the VM's size.
	Warnings []string
}

// Sampler measures on each Sample, which the app calls periodically.
type Sampler struct {
	Instance string
	Store    *store.Store
	Docker   runtime.Docker
	// Buckets lists the S3 buckets and their sizes; nil skips them.
	Buckets func(ctx context.Context) (map[string]int64, error)
	// DiskContainer is a running container whose data sits on the VM's
	// disk, where df measures it ("" skips the disk).
	DiskContainer func() string
	// ST1Size measures the Mac folders behind st1 volumes.
	ST1Size func() int64
	// MinMemory and MinDisk are what the VM should have.
	MinMemory, MinDisk int64

	mu     sync.Mutex
	report Report
}

var (
	gaugeUsed = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "cotton_budget_used_bytes", Help: "Use of each budget line."}, []string{"line"})
	gaugeTarget = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "cotton_budget_target_bytes", Help: "Target of each budget line."}, []string{"line"})
	gaugeVolume = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "cotton_volume_bytes", Help: "Size of each Docker volume."}, []string{"volume"})
	gaugeBucket = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "cotton_bucket_bytes", Help: "Size of each S3 bucket's objects."}, []string{"bucket"})
	gaugeVM = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "cotton_vm_bytes", Help: "The Docker VM: memory, disk_size, disk_used."}, []string{"what"})
)

func init() {
	metrics.Registry.MustRegister(gaugeUsed, gaugeTarget, gaugeVolume, gaugeBucket, gaugeVM)
}

// Report returns the latest measures, with current targets.
func (s *Sampler) Report() Report {
	s.mu.Lock()
	r := s.report
	r.Lines = append([]Line(nil), s.report.Lines...)
	r.Containers = append([]runtime.ContainerStats(nil), s.report.Containers...)
	s.mu.Unlock()
	if r.Lines == nil {
		for _, l := range lines {
			r.Lines = append(r.Lines, Line{Name: l.Name, Description: l.Description})
		}
	}
	for i := range r.Lines {
		r.Lines[i].Target = s.target(r.Lines[i].Name)
	}
	return r
}

func (s *Sampler) target(line string) int64 {
	if o, err := s.Store.Get(KindBudget, line); err == nil {
		var b BudgetSpec
		o.DecodeSpec(&b)
		return b.Target
	}
	for _, l := range lines {
		if l.Name == line {
			return l.Default
		}
	}
	return 0
}

// Sample measures everything once.
func (s *Sampler) Sample(ctx context.Context) {
	r := Report{Time: time.Now(), Volumes: map[string]int64{}, Buckets: map[string]int64{}}
	used := map[string]int64{}
	known := map[string]bool{}

	if vm, err := s.Docker.VM(ctx); err == nil {
		r.VM.MemBytes, r.VM.CPUs = vm.MemBytes, vm.CPUs
		if s.MinMemory > 0 && vm.MemBytes < s.MinMemory*95/100 {
			r.Warnings = append(r.Warnings, fmt.Sprintf("the Docker VM has %s of memory; the platform's budget needs %s: raise it in Docker's settings",
				model.FormatBytes(vm.MemBytes), model.FormatBytes(s.MinMemory)))
		}
	}
	if s.DiskContainer != nil {
		if ctr := s.DiskContainer(); ctr != "" {
			if size, usedDisk, err := diskOf(ctx, s.Docker, ctr); err == nil {
				r.VM.DiskBytes, r.VM.DiskUsed, r.VM.DiskKnown = size, usedDisk, true
				used["vm-disk"], known["vm-disk"] = usedDisk, true
				if s.MinDisk > 0 && size < s.MinDisk*95/100 {
					r.Warnings = append(r.Warnings, fmt.Sprintf("the Docker VM's disk is %s; the platform's budget needs %s: raise it in Docker's settings",
						model.FormatBytes(size), model.FormatBytes(s.MinDisk)))
				}
			}
		}
	}
	if stats, err := s.Docker.Stats(ctx, []string{s.Instance + "-", "k3d-" + s.Instance + "-"}); err == nil {
		var mem int64
		for _, c := range stats {
			mem += int64(c.MemBytes)
		}
		used["vm-memory"], known["vm-memory"] = mem, true
		r.Containers = stats
		used["node-memory"], known["node-memory"] = s.serverCaps(stats, r.VM.MemBytes), true
	}
	if du, err := s.Docker.DiskUsage(ctx); err == nil {
		var vols, images int64
		for name, size := range du.Volumes {
			if !strings.HasPrefix(name, s.Instance+"-") {
				continue
			}
			r.Volumes[name] = size
			switch {
			case name == s.Instance+"-s3-data":
				// counted as buckets
			case name == s.Instance+"-ecr-data" || strings.HasPrefix(name, s.Instance+"-mirror-"):
				images += size
			default:
				vols += size
			}
		}
		used["volumes"], known["volumes"] = vols, true
		used["images"], known["images"] = du.ImagesBytes+images, true
	}
	if s.Buckets != nil {
		if b, err := s.Buckets(ctx); err == nil {
			var total int64
			for name, size := range b {
				r.Buckets[name] = size
				total += size
			}
			used["buckets"], known["buckets"] = total, true
		} else {
			slog.Debug("measure buckets", "error", err)
		}
	}
	if s.ST1Size != nil {
		used["st1"], known["st1"] = s.ST1Size(), true
	}
	nodes, dbs := s.caps()
	used["node-memory"] += nodes
	used["db-memory"], known["db-memory"] = dbs, true

	for _, l := range lines {
		line := Line{Name: l.Name, Description: l.Description, Used: used[l.Name], Known: known[l.Name], Target: s.target(l.Name)}
		r.Lines = append(r.Lines, line)
		if line.Known {
			gaugeUsed.WithLabelValues(l.Name).Set(float64(line.Used))
		}
		gaugeTarget.WithLabelValues(l.Name).Set(float64(line.Target))
	}
	gaugeVolume.Reset()
	for v, size := range r.Volumes {
		gaugeVolume.WithLabelValues(v).Set(float64(size))
	}
	gaugeBucket.Reset()
	for b, size := range r.Buckets {
		gaugeBucket.WithLabelValues(b).Set(float64(size))
	}
	gaugeVM.WithLabelValues("memory").Set(float64(r.VM.MemBytes))
	if r.VM.DiskKnown {
		gaugeVM.WithLabelValues("disk_size").Set(float64(r.VM.DiskBytes))
		gaugeVM.WithLabelValues("disk_used").Set(float64(r.VM.DiskUsed))
	}
	s.mu.Lock()
	s.report = r
	s.mu.Unlock()
}

// serverCaps sums the memory caps of the running control planes, as Docker
// applies them: a cluster keeps the cap it was created with. One without a
// cap reports the VM's memory, and is left out.
func (s *Sampler) serverCaps(stats []runtime.ContainerStats, vm int64) int64 {
	servers := map[string]bool{}
	clusters, _ := s.Store.List(model.KindEKSCluster)
	for _, c := range clusters {
		servers[model.K3dServerName(s.Instance, c.ID)] = true
	}
	var sum int64
	for _, c := range stats {
		if servers[c.Name] && c.Running && (vm == 0 || int64(c.MemLimit) < vm) {
			sum += int64(c.MemLimit)
		}
	}
	return sum
}

// caps sums the memory caps of running node group nodes and databases.
func (s *Sampler) caps() (nodes, dbs int64) {
	groups, _ := s.Store.List(model.KindEKSNodegroup)
	for _, g := range groups {
		if g.Phase == store.PhaseStopped {
			continue
		}
		var st model.EKSNodegroupStatus
		g.DecodeStatus(&st)
		nodes += st.MemoryBytes * int64(len(st.Nodes))
	}
	for _, kind := range []string{model.KindDBInstance, model.KindDBCluster, model.KindCacheReplicationGroup} {
		objs, _ := s.Store.List(kind)
		for _, o := range objs {
			if o.Phase == store.PhaseStopped {
				continue
			}
			var st model.DBStatus
			o.DecodeStatus(&st)
			dbs += st.MemoryBytes
		}
	}
	return nodes, dbs
}

// diskOf runs df in a container on the VM's disk: the size and use of the
// file system its data sits on.
func diskOf(ctx context.Context, docker runtime.Docker, ctr string) (int64, int64, error) {
	code, out, err := docker.Exec(ctx, ctr, []string{"df", "-Pk", "/data"})
	if err != nil || code != 0 {
		return 0, 0, fmt.Errorf("df in %s: %v %s", ctr, err, out)
	}
	return parseDF(out)
}

// parseDF reads df -Pk's second line: size and used in 1K blocks.
func parseDF(out string) (int64, int64, error) {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 || f[0] == "Filesystem" {
			continue
		}
		size, err1 := strconv.ParseInt(f[1], 10, 64)
		used, err2 := strconv.ParseInt(f[2], 10, 64)
		if err1 == nil && err2 == nil {
			return size << 10, used << 10, nil
		}
	}
	return 0, 0, fmt.Errorf("unexpected df output %q", out)
}

// SortedSizes lists a size map, largest first.
func SortedSizes(m map[string]int64) []struct {
	Name string
	Size int64
} {
	var out []struct {
		Name string
		Size int64
	}
	for n, s := range m {
		out = append(out, struct {
			Name string
			Size int64
		}{n, s})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Size > out[j].Size || out[i].Size == out[j].Size && out[i].Name < out[j].Name
	})
	return out
}
