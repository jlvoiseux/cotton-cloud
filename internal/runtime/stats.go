package runtime

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"github.com/docker/docker/api/types/container"
)

// ContainerStats is one container's resource use, for the console's Usage
// page.
type ContainerStats struct {
	Name       string
	Image      string
	Running    bool
	CPUPercent float64 // of one CPU: 200 is two full CPUs
	MemBytes   uint64  // without the page cache, as docker stats shows it
	MemLimit   uint64
}

// Stats samples every container whose name starts with one of prefixes.
func (d *dockerClient) Stats(ctx context.Context, prefixes []string) ([]ContainerStats, error) {
	list, err := d.c.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, err
	}
	var (
		out []ContainerStats
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	for _, c := range list {
		if len(c.Names) == 0 {
			continue
		}
		name := strings.TrimPrefix(c.Names[0], "/")
		if !hasAnyPrefix(name, prefixes) {
			continue
		}
		s := ContainerStats{Name: name, Image: c.Image, Running: c.State == "running"}
		if !s.Running {
			mu.Lock()
			out = append(out, s)
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(id string, s ContainerStats) {
			defer wg.Done()
			// stream=false waits for a second sample, so CPU use is a rate.
			resp, err := d.c.ContainerStats(ctx, id, false)
			if err == nil {
				var v container.StatsResponse
				if json.NewDecoder(resp.Body).Decode(&v) == nil {
					s.CPUPercent, s.MemBytes, s.MemLimit = cpuPercent(&v), memUsed(&v), v.MemoryStats.Limit
				}
				resp.Body.Close()
			}
			mu.Lock()
			out = append(out, s)
			mu.Unlock()
		}(c.ID, s)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// cpuPercent is the docker CLI's formula.
func cpuPercent(v *container.StatsResponse) float64 {
	cpu := float64(v.CPUStats.CPUUsage.TotalUsage) - float64(v.PreCPUStats.CPUUsage.TotalUsage)
	system := float64(v.CPUStats.SystemUsage) - float64(v.PreCPUStats.SystemUsage)
	cpus := float64(v.CPUStats.OnlineCPUs)
	if cpus == 0 {
		cpus = float64(len(v.CPUStats.CPUUsage.PercpuUsage))
	}
	if cpu <= 0 || system <= 0 {
		return 0
	}
	return cpu / system * cpus * 100
}

// memUsed is the docker CLI's formula for cgroup v2: usage minus inactive
// file pages.
func memUsed(v *container.StatsResponse) uint64 {
	used := v.MemoryStats.Usage
	if inactive, ok := v.MemoryStats.Stats["inactive_file"]; ok && inactive < used {
		used -= inactive
	}
	return used
}
