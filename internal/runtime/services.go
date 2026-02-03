package runtime

import (
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

// StartService resolves the task definition, builds images if needed,
// starts containers, and registers them with target groups.
func (rm *RuntimeManager) StartService(r *core.Resource, s core.ResourceStore) error {
	if !rm.docker {
		return nil
	}

	serviceName, _ := r.Spec["Name"].(string)
	taskDefRef, _ := r.Spec["TaskDefinitionRef"].(string)
	desiredCount := getInt(r.Spec["DesiredCount"], 1)

	// Resolve task definition
	taskDef, err := s.Get(taskDefRef)
	if err != nil {
		return fmt.Errorf("resolve task definition: %w", err)
	}

	containerDefs, _ := taskDef.Spec["ContainerDefinitions"].([]map[string]any)
	if len(containerDefs) == 0 {
		return nil
	}

	// Resolve network from subnets
	network := rm.resolveNetwork(r, s)

	// Get the AWS port for env injection
	awsPort := rm.Config.AWSPort

	runningCount := 0
	for replica := 0; replica < desiredCount; replica++ {
		for _, cdef := range containerDefs {
			containerName, _ := cdef["name"].(string)
			image, _ := cdef["image"].(string)

			// Resolve image via registry
			localImage := rm.Registry.ResolveImage(image)

			// Check if image exists, if not try to build
			if !rm.Registry.ImageExists(localImage) {
				if err := rm.buildImageForService(localImage, image, s); err != nil {
					slog.Warn("failed to build image", "image", localImage, "error", err)
					continue
				}
			}

			// Build environment
			env := map[string]string{
				"AWS_ENDPOINT_URL":      fmt.Sprintf("http://host.docker.internal:%d", awsPort),
				"AWS_ACCESS_KEY_ID":     "test",
				"AWS_SECRET_ACCESS_KEY": "test",
				"AWS_DEFAULT_REGION":    rm.Config.Region,
				"AWS_REGION":            rm.Config.Region,
			}
			if envList, ok := cdef["environment"].([]any); ok {
				for _, e := range envList {
					if em, ok := e.(map[string]any); ok {
						name, _ := em["name"].(string)
						value, _ := em["value"].(string)
						if name != "" {
							env[name] = value
						}
					}
				}
			}

			// Port mappings
			portMappings := make(map[int]int)
			if portList, ok := cdef["portMappings"].([]any); ok {
				for _, p := range portList {
					if pm, ok := p.(map[string]any); ok {
						containerPort := getInt(pm["containerPort"], 0)
						if containerPort > 0 {
							portName := fmt.Sprintf("%s-%s-%d-%d", serviceName, containerName, replica, containerPort)
							hostPort, err := rm.Containers.AllocateHostPort(portName)
							if err != nil {
								slog.Warn("failed to allocate host port", "error", err)
								continue
							}
							portMappings[containerPort] = hostPort
						}
					}
				}
			}

			// Labels
			labels := map[string]string{
				"cotton.service": serviceName,
			}
			if clusterRef, ok := r.Spec["ClusterRef"].(string); ok {
				if cluster, err := s.Get(clusterRef); err == nil {
					clusterName, _ := cluster.Spec["Name"].(string)
					labels["cotton.cluster"] = clusterName
				}
			}

			name := fmt.Sprintf("cotton-%s-%d", serviceName, replica)
			if containerName != "" && len(containerDefs) > 1 {
				name = fmt.Sprintf("cotton-%s-%s-%d", serviceName, containerName, replica)
			}

			id, err := rm.Containers.CreateContainer(name, localImage, network, portMappings, env, labels)
			if err != nil {
				slog.Warn("failed to create container", "name", name, "error", err)
				continue
			}

			if err := rm.Containers.StartContainer(id); err != nil {
				slog.Warn("failed to start container", "name", name, "error", err)
				continue
			}

			runningCount++

			// Register with target group
			rm.registerWithTargetGroup(r, s, id, portMappings)
		}
	}

	r.Outputs["RunningCount"] = runningCount

	// Update cluster running count
	rm.updateClusterCount(r, s)

	return nil
}

// StopService stops and removes all containers for the service.
func (rm *RuntimeManager) StopService(r *core.Resource, s core.ResourceStore) error {
	if !rm.docker {
		return nil
	}

	serviceName, _ := r.Spec["Name"].(string)

	// Find containers with cotton.service label
	containers := rm.findServiceContainers(serviceName)

	for _, id := range containers {
		// Release allocated ports
		if info, err := rm.Containers.InspectContainer(id); err == nil {
			for _, hostPort := range info.Ports {
				rm.Containers.ReleaseHostPort(hostPort)
			}
		}

		if err := rm.Containers.StopContainer(id, 5); err != nil {
			slog.Warn("failed to stop container", "id", id, "error", err)
		}
		if err := rm.Containers.RemoveContainer(id); err != nil {
			slog.Warn("failed to remove container", "id", id, "error", err)
		}
	}

	r.Outputs["RunningCount"] = 0

	// Deregister from target group
	if tgRef, ok := r.Spec["TargetGroupRef"].(string); ok && tgRef != "" {
		if tg, err := s.Get(tgRef); err == nil {
			tg.Outputs["Targets"] = []map[string]any{}
		}
	}

	// Update cluster running count
	rm.updateClusterCount(r, s)

	return nil
}

// ReconcileService matches running containers to desired count.
func (rm *RuntimeManager) ReconcileService(r *core.Resource, s core.ResourceStore) error {
	if !rm.docker {
		return nil
	}

	serviceName, _ := r.Spec["Name"].(string)
	desiredCount := getInt(r.Spec["DesiredCount"], 1)

	running := rm.findServiceContainers(serviceName)
	currentCount := len(running)

	if currentCount < desiredCount {
		// Scale up - restart service
		return rm.StartService(r, s)
	} else if currentCount > desiredCount {
		// Scale down - remove excess containers
		for i := desiredCount; i < currentCount; i++ {
			id := running[i]
			if info, err := rm.Containers.InspectContainer(id); err == nil {
				for _, hostPort := range info.Ports {
					rm.Containers.ReleaseHostPort(hostPort)
				}
			}
			rm.Containers.StopContainer(id, 5)
			rm.Containers.RemoveContainer(id)
		}
		r.Outputs["RunningCount"] = desiredCount
		rm.updateClusterCount(r, s)
	}

	return nil
}

func (rm *RuntimeManager) resolveNetwork(r *core.Resource, s core.ResourceStore) string {
	if subnetRefs, ok := r.Spec["SubnetRefs"].([]string); ok && len(subnetRefs) > 0 {
		if subnet, err := s.Get(subnetRefs[0]); err == nil {
			if networkRef, ok := subnet.Spec["NetworkRef"].(string); ok {
				if network, err := s.Get(networkRef); err == nil {
					return fmt.Sprintf("cotton-%s", network.ID)
				}
			}
		}
	}
	return ""
}

func (rm *RuntimeManager) buildImageForService(localImage, originalImage string, s core.ResourceStore) error {
	// Find matching build-project. Retry because the build-project resource may
	// not exist yet due to Terraform's parallel resource creation.
	for attempt := 0; attempt < 15; attempt++ {
		buildProjects := s.List("build-project")
		for _, bp := range buildProjects {
			if envVars, ok := bp.Spec["EnvironmentVariables"].(map[string]any); ok {
				if repoURL, ok := envVars["REPO_URL"].(string); ok {
					if strings.Contains(originalImage, repoURL) || rm.Registry.ResolveImage(repoURL) == localImage {
						return rm.Builder.BuildImage(bp, localImage)
					}
				}
			}
		}
		if attempt < 14 {
			time.Sleep(2 * time.Second)
		}
	}

	slog.Info("no build-project found, attempting docker pull", "image", localImage)
	cmd := exec.Command("docker", "pull", localImage)
	if rm.Config.DockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+rm.Config.DockerHost)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker pull %s: %s: %w", localImage, string(output), err)
	}
	return nil
}

func (rm *RuntimeManager) registerWithTargetGroup(r *core.Resource, s core.ResourceStore, containerID string, portMappings map[int]int) {
	tgRef, ok := r.Spec["TargetGroupRef"].(string)
	if !ok || tgRef == "" {
		return
	}

	tg, err := s.Get(tgRef)
	if err != nil {
		return
	}

	info, err := rm.Containers.InspectContainer(containerID)
	if err != nil {
		return
	}

	containerPort := getInt(r.Spec["ContainerPort"], 0)
	if containerPort == 0 {
		// Use first port mapping
		for cp := range portMappings {
			containerPort = cp
			break
		}
	}

	hostPort := portMappings[containerPort]
	endpoint := fmt.Sprintf("localhost:%d", hostPort)

	targets, _ := tg.Outputs["Targets"].([]map[string]any)
	targets = append(targets, map[string]any{
		"IP":            info.NetworkIP,
		"Port":          containerPort,
		"HostPort":      hostPort,
		"Endpoint":      endpoint,
		"ContainerID":   containerID,
	})
	tg.Outputs["Targets"] = targets
}

func (rm *RuntimeManager) findServiceContainers(serviceName string) []string {
	cmd := exec.Command("docker", "ps", "-a", "-q",
		"--filter", fmt.Sprintf("label=cotton.service=%s", serviceName))
	if rm.Config.DockerHost != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+rm.Config.DockerHost)
	}
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	lines := strings.TrimSpace(string(output))
	if lines == "" {
		return nil
	}
	return strings.Split(lines, "\n")
}

func (rm *RuntimeManager) updateClusterCount(r *core.Resource, s core.ResourceStore) {
	clusterRef, ok := r.Spec["ClusterRef"].(string)
	if !ok {
		return
	}
	cluster, err := s.Get(clusterRef)
	if err != nil {
		return
	}

	total := 0
	services := s.List("container-service")
	for _, svc := range services {
		if svc.Spec["ClusterRef"] == clusterRef {
			if rc, ok := svc.Outputs["RunningCount"].(int); ok {
				total += rc
			}
		}
	}
	cluster.Outputs["RunningTasksCount"] = total
}

// StartStatusLoop starts a background goroutine that collects container logs
// and updates running counts every 5 seconds.
func (rm *RuntimeManager) StartStatusLoop(store core.ResourceStore) {
	if !rm.docker {
		return
	}
	rm.stopLoop = make(chan struct{})
	rm.loopDone = make(chan struct{})
	rm.logSince = make(map[string]time.Time)
	go rm.runStatusLoop(store)
}

// StopStatusLoop signals the background loop to stop and waits for it to exit.
func (rm *RuntimeManager) StopStatusLoop() {
	if rm.stopLoop == nil {
		return
	}
	close(rm.stopLoop)
	<-rm.loopDone
}

func (rm *RuntimeManager) runStatusLoop(store core.ResourceStore) {
	defer close(rm.loopDone)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-rm.stopLoop:
			return
		case <-ticker.C:
			rm.collectLogsAndUpdateStatus(store)
		}
	}
}

func (rm *RuntimeManager) collectLogsAndUpdateStatus(store core.ResourceStore) {
	services := store.List("container-service")
	for _, r := range services {
		serviceName, _ := r.Spec["Name"].(string)
		if serviceName == "" {
			continue
		}

		containers := rm.findServiceContainers(serviceName)
		runningCount := 0

		for _, id := range containers {
			// Collect logs
			since := rm.logSince[id]
			sinceStr := ""
			if !since.IsZero() {
				sinceStr = since.Format(time.RFC3339)
			}
			logs, err := rm.Containers.ContainerLogs(id, sinceStr)
			if err == nil && logs != "" {
				for _, line := range strings.Split(strings.TrimRight(logs, "\n"), "\n") {
					if line != "" {
						slog.Info(fmt.Sprintf("[cotton-%s] %s", serviceName, line))
					}
				}
			}
			rm.logSince[id] = time.Now()

			// Check container state
			info, err := rm.Containers.InspectContainer(id)
			if err == nil && info.State == "running" {
				runningCount++
			}
		}

		oldCount, _ := r.Outputs["RunningCount"].(int)
		r.Outputs["RunningCount"] = runningCount
		if runningCount != oldCount {
			rm.updateClusterCount(r, store)
		}
	}

	// Refresh LB proxy targets from target group outputs
	rm.refreshLBTargets(store)
}

// refreshLBTargets reads target endpoints from each target group and pushes
// them to the corresponding LB proxy so that containers registered after
// ConfigureListener is called still become reachable.
func (rm *RuntimeManager) refreshLBTargets(store core.ResourceStore) {
	listeners := store.List("listener")
	for _, l := range listeners {
		defaultActions, _ := l.Spec["DefaultActions"].([]map[string]any)
		for _, action := range defaultActions {
			actionType, _ := action["Type"].(string)
			if actionType != "forward" {
				continue
			}
			tgRef, _ := action["TargetGroupRef"].(string)
			if tgRef == "" {
				continue
			}
			tg, err := store.Get(tgRef)
			if err != nil {
				continue
			}

			targets, _ := tg.Outputs["Targets"].([]map[string]any)
			var endpoints []string
			for _, t := range targets {
				if ep, ok := t["Endpoint"].(string); ok {
					endpoints = append(endpoints, ep)
				}
			}

			lbRef, _ := l.Spec["LoadBalancerRef"].(string)
			if lbRef != "" {
				rm.LB.UpdateTargets(lbRef, endpoints)
			}
		}
	}
}

func getInt(val any, def int) int {
	switch v := val.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return def
}
