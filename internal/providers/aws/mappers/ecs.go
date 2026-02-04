package mappers

import (
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type ECSMapper struct {
	mu               sync.RWMutex
	deletedServices  map[string]map[string]any // ARN → formatted service response
	deletedClusters  map[string]map[string]any // ARN → formatted cluster response
	deletedTaskDefs  map[string]map[string]any // ARN → formatted task definition response
}

func NewECSMapper() *ECSMapper {
	return &ECSMapper{
		deletedServices: make(map[string]map[string]any),
		deletedClusters: make(map[string]map[string]any),
		deletedTaskDefs: make(map[string]map[string]any),
	}
}

func (m *ECSMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateCluster":
		return m.createCluster(params, store, id)
	case "DescribeClusters":
		return m.describeClusters(params, store, id)
	case "DeleteCluster":
		return m.deleteCluster(params, store, id)
	case "RegisterTaskDefinition":
		return m.registerTaskDefinition(params, store, id)
	case "DescribeTaskDefinition":
		return m.describeTaskDefinition(params, store, id)
	case "DeregisterTaskDefinition":
		return m.deregisterTaskDefinition(params, store, id)
	case "ListTaskDefinitions":
		return m.listTaskDefinitions(params, store, id)
	case "CreateService":
		return m.createService(params, store, id)
	case "DescribeServices":
		return m.describeServices(params, store, id)
	case "UpdateService":
		return m.updateService(params, store, id)
	case "DeleteService":
		return m.deleteService(params, store, id)
	default:
		return nil, fmt.Errorf("ECS action not implemented: %s", action)
	}
}

// --- Cluster ---

func (m *ECSMapper) createCluster(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["clusterName"].(string)
	if name == "" {
		name = "default"
	}

	r, err := store.Create("container-cluster", name, map[string]any{
		"Name": name,
	})
	if err != nil {
		return nil, err
	}

	arn := id.ECSARN("cluster/" + name)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", arn)

	if tags, ok := params["tags"].([]any); ok && len(tags) > 0 {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{
		"cluster": m.formatCluster(r, arn, store),
	}, nil
}

func (m *ECSMapper) describeClusters(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	clusters, _ := params["clusters"].([]any)
	var result []map[string]any
	var failures []map[string]any

	for _, ref := range clusters {
		name, _ := ref.(string)
		if name == "" {
			continue
		}

		r, arn := m.resolveCluster(name, store, id)
		if r == nil {
			// Check deleted clusters cache
			m.mu.RLock()
			cached, ok := m.deletedClusters[name]
			m.mu.RUnlock()
			if ok {
				result = append(result, cached)
				continue
			}
			failures = append(failures, map[string]any{
				"arn":    name,
				"reason": "MISSING",
			})
			continue
		}
		result = append(result, m.formatCluster(r, arn, store))
	}

	return map[string]any{
		"clusters": result,
		"failures": failures,
	}, nil
}

func (m *ECSMapper) deleteCluster(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	clusterRef, _ := params["cluster"].(string)
	r, arn := m.resolveCluster(clusterRef, store, id)
	if r == nil {
		return nil, &core.NotFoundError{URN: clusterRef}
	}

	r.Status["State"] = "INACTIVE"
	clusterResp := m.formatCluster(r, arn, nil)
	m.mu.Lock()
	m.deletedClusters[arn] = clusterResp
	m.mu.Unlock()

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return map[string]any{
		"cluster": clusterResp,
	}, nil
}

func (m *ECSMapper) resolveCluster(ref string, store *core.Store, id *awsutil.AWSIdentity) (*core.Resource, string) {
	if strings.HasPrefix(ref, "arn:") {
		r, err := store.GetByProviderARN("aws", ref)
		if err == nil {
			return r, ref
		}
		return nil, ""
	}
	r, err := store.GetByName("container-cluster", ref)
	if err == nil {
		return r, r.ProviderARN["aws"]
	}
	return nil, ""
}

func (m *ECSMapper) formatCluster(r *core.Resource, arn string, store *core.Store) map[string]any {
	runningTasks := 0
	if v, ok := r.Outputs["RunningTasksCount"].(int); ok {
		runningTasks = v
	}
	pendingTasks := 0
	if v, ok := r.Outputs["PendingTasksCount"].(int); ok {
		pendingTasks = v
	}

	result := map[string]any{
		"clusterArn":                        arn,
		"clusterName":                       r.Spec["Name"],
		"status":                            r.Status["State"],
		"registeredContainerInstancesCount": 0,
		"runningTasksCount":                 runningTasks,
		"pendingTasksCount":                 pendingTasks,
		"activeServicesCount":               0,
	}

	if store != nil {
		tags, _ := store.GetTags(r.URN)
		if len(tags) > 0 {
			result["tags"] = awsutil.FormatECSTags(tags)
		}
	}

	return result
}

// --- Task Definition ---

func (m *ECSMapper) registerTaskDefinition(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	family, _ := params["family"].(string)
	if family == "" {
		return nil, &core.InvalidParameterError{Field: "family", Message: "family is required"}
	}

	cpu, _ := params["cpu"].(string)
	memory, _ := params["memory"].(string)
	networkMode, _ := params["networkMode"].(string)
	if networkMode == "" {
		networkMode = "awsvpc"
	}

	var requiresCompat []string
	if rc, ok := params["requiresCompatibilities"].([]any); ok {
		for _, v := range rc {
			if s, ok := v.(string); ok {
				requiresCompat = append(requiresCompat, s)
			}
		}
	}

	rawDefs, _ := params["containerDefinitions"].([]any)
	var containerDefs []map[string]any
	for _, d := range rawDefs {
		if m, ok := d.(map[string]any); ok {
			containerDefs = append(containerDefs, m)
		}
	}
	if containerDefs == nil {
		containerDefs = []map[string]any{}
	}

	spec := map[string]any{
		"Family":               family,
		"CPU":                  cpu,
		"Memory":               memory,
		"NetworkMode":          networkMode,
		"ContainerDefinitions": containerDefs,
	}

	if len(requiresCompat) > 0 {
		spec["RequiresCompatibilities"] = requiresCompat
	}

	// Resolve execution role
	if execRole, ok := params["executionRoleArn"].(string); ok && execRole != "" {
		roleR, err := store.GetByProviderARN("aws", execRole)
		if err != nil {
			return nil, &core.InvalidParameterError{Field: "executionRoleArn", Message: "role not found: " + execRole}
		}
		spec["ExecutionRoleRef"] = roleR.URN
	}

	// Resolve task role
	if taskRole, ok := params["taskRoleArn"].(string); ok && taskRole != "" {
		roleR, err := store.GetByProviderARN("aws", taskRole)
		if err != nil {
			return nil, &core.InvalidParameterError{Field: "taskRoleArn", Message: "role not found: " + taskRole}
		}
		spec["TaskRoleRef"] = roleR.URN
	}

	// Use family:revision as name to avoid name collisions for same-family task defs
	// Pre-peek the next revision
	counterKey := fmt.Sprintf("taskdef:%s", family)
	nextRev := store.GetCounter(counterKey) + 1
	name := fmt.Sprintf("%s:%d", family, nextRev)

	r, err := store.Create("task-definition", name, spec)
	if err != nil {
		return nil, err
	}

	revision := 0
	if v, ok := r.Outputs["Revision"].(int); ok {
		revision = v
	}

	arn := id.ECSARN(fmt.Sprintf("task-definition/%s:%d", family, revision))
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", arn)

	r.ProviderMeta["revision"] = revision

	if tags, ok := params["tags"].([]any); ok && len(tags) > 0 {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{
		"taskDefinition": m.formatTaskDefinition(r, arn, id, store),
	}, nil
}

func (m *ECSMapper) describeTaskDefinition(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	tdRef, _ := params["taskDefinition"].(string)
	if tdRef == "" {
		return nil, &core.InvalidParameterError{Field: "taskDefinition", Message: "taskDefinition is required"}
	}

	r, arn := m.resolveTaskDefinition(tdRef, store, id)
	if r == nil {
		// Check deleted task definitions cache
		// Try building the ARN from the ref to look up in cache
		cacheKey := tdRef
		if !strings.HasPrefix(cacheKey, "arn:") {
			if strings.Contains(cacheKey, ":") {
				cacheKey = id.ECSARN("task-definition/" + cacheKey)
			}
		}
		m.mu.RLock()
		cached, ok := m.deletedTaskDefs[cacheKey]
		m.mu.RUnlock()
		if ok {
			return map[string]any{
				"taskDefinition": cached,
			}, nil
		}
		return nil, &core.NotFoundError{URN: tdRef}
	}

	return map[string]any{
		"taskDefinition": m.formatTaskDefinition(r, arn, id, store),
	}, nil
}

func (m *ECSMapper) deregisterTaskDefinition(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	tdRef, _ := params["taskDefinition"].(string)
	r, arn := m.resolveTaskDefinition(tdRef, store, id)
	if r == nil {
		return nil, &core.NotFoundError{URN: tdRef}
	}

	resp := m.formatTaskDefinition(r, arn, id, store)
	resp["status"] = "INACTIVE"

	// Cache for subsequent DescribeTaskDefinition polling
	m.mu.Lock()
	m.deletedTaskDefs[arn] = resp
	m.mu.Unlock()

	// Clear role refs so they don't block role deletion, then delete from store
	delete(r.Spec, "ExecutionRoleRef")
	delete(r.Spec, "TaskRoleRef")

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return map[string]any{
		"taskDefinition": resp,
	}, nil
}

func (m *ECSMapper) listTaskDefinitions(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	familyPrefix, _ := params["familyPrefix"].(string)

	var arns []string
	for _, r := range store.List("task-definition") {
		if r.Status["State"] == "INACTIVE" {
			continue
		}
		family, _ := r.Spec["Family"].(string)
		if familyPrefix != "" && !strings.HasPrefix(family, familyPrefix) {
			continue
		}
		arn := r.ProviderARN["aws"]
		if arn != "" {
			arns = append(arns, arn)
		}
	}

	return map[string]any{
		"taskDefinitionArns": arns,
	}, nil
}

func (m *ECSMapper) resolveTaskDefinition(ref string, store *core.Store, id *awsutil.AWSIdentity) (*core.Resource, string) {
	// Try full ARN
	if strings.HasPrefix(ref, "arn:") {
		r, err := store.GetByProviderARN("aws", ref)
		if err == nil {
			return r, ref
		}
		return nil, ""
	}

	// Try family:revision format
	if strings.Contains(ref, ":") {
		arn := id.ECSARN("task-definition/" + ref)
		r, err := store.GetByProviderARN("aws", arn)
		if err == nil {
			return r, arn
		}
		return nil, ""
	}

	// Just family name - find latest active revision
	var latest *core.Resource
	var latestRev int
	for _, r := range store.List("task-definition") {
		family, _ := r.Spec["Family"].(string)
		if family != ref {
			continue
		}
		if r.Status["State"] == "INACTIVE" {
			continue
		}
		rev := 0
		if v, ok := r.ProviderMeta["revision"].(int); ok {
			rev = v
		}
		if latest == nil || rev > latestRev {
			latest = r
			latestRev = rev
		}
	}
	if latest != nil {
		return latest, latest.ProviderARN["aws"]
	}
	return nil, ""
}

func (m *ECSMapper) formatTaskDefinition(r *core.Resource, arn string, id *awsutil.AWSIdentity, store *core.Store) map[string]any {
	revision := 0
	if v, ok := r.Outputs["Revision"].(int); ok {
		revision = v
	}

	result := map[string]any{
		"taskDefinitionArn":    arn,
		"family":               r.Spec["Family"],
		"revision":             revision,
		"status":               r.Status["State"],
		"cpu":                  r.Spec["CPU"],
		"memory":               r.Spec["Memory"],
		"networkMode":          r.Spec["NetworkMode"],
		"containerDefinitions": r.Spec["ContainerDefinitions"],
	}

	if rc, ok := r.Spec["RequiresCompatibilities"]; ok {
		result["requiresCompatibilities"] = rc
	}
	if v, ok := r.Spec["ExecutionRoleRef"].(string); ok {
		if execR, err := store.Get(v); err == nil {
			result["executionRoleArn"] = execR.ProviderARN["aws"]
		}
	}
	if v, ok := r.Spec["TaskRoleRef"].(string); ok {
		if taskR, err := store.Get(v); err == nil {
			result["taskRoleArn"] = taskR.ProviderARN["aws"]
		}
	}

	return result
}

// --- Service ---

func (m *ECSMapper) createService(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	serviceName, _ := params["serviceName"].(string)
	if serviceName == "" {
		return nil, &core.InvalidParameterError{Field: "serviceName", Message: "serviceName is required"}
	}

	clusterRef, _ := params["cluster"].(string)
	if clusterRef == "" {
		clusterRef = "default"
	}
	clusterR, clusterARN := m.resolveCluster(clusterRef, store, id)
	if clusterR == nil {
		return nil, &core.NotFoundError{URN: clusterRef}
	}

	taskDef, _ := params["taskDefinition"].(string)
	taskDefR, taskDefARN := m.resolveTaskDefinition(taskDef, store, id)
	if taskDefR == nil {
		return nil, &core.InvalidParameterError{Field: "taskDefinition", Message: "task definition not found: " + taskDef}
	}

	desiredCount := 1
	if v, ok := params["desiredCount"].(float64); ok {
		desiredCount = int(v)
	}

	launchType, _ := params["launchType"].(string)
	if launchType == "" {
		launchType = "FARGATE"
	}

	healthCheckGrace := 0
	if v, ok := params["healthCheckGracePeriodSeconds"].(float64); ok {
		healthCheckGrace = int(v)
	}

	spec := map[string]any{
		"Name":                   serviceName,
		"ClusterRef":             clusterR.URN,
		"TaskDefinitionRef":      taskDefR.URN,
		"DesiredCount":           desiredCount,
		"LaunchType":             launchType,
		"HealthCheckGracePeriod": healthCheckGrace,
	}

	// Parse network configuration
	if netCfg, ok := params["networkConfiguration"].(map[string]any); ok {
		if awsvpc, ok := netCfg["awsvpcConfiguration"].(map[string]any); ok {
			if subnets, ok := awsvpc["subnets"].([]any); ok {
				var subnetURNs []string
				for _, s := range subnets {
					subnetID, _ := s.(string)
					subR, err := store.GetByProviderID("aws", subnetID)
					if err == nil {
						subnetURNs = append(subnetURNs, subR.URN)
					}
				}
				if len(subnetURNs) > 0 {
					spec["SubnetRefs"] = subnetURNs
				}
			}
			if sgs, ok := awsvpc["securityGroups"].([]any); ok {
				var sgURNs []string
				for _, s := range sgs {
					sgID, _ := s.(string)
					sgR, err := store.GetByProviderID("aws", sgID)
					if err == nil {
						sgURNs = append(sgURNs, sgR.URN)
					}
				}
				if len(sgURNs) > 0 {
					spec["SecurityGroupRefs"] = sgURNs
				}
			}
		}
	}

	// Parse load balancers
	if lbs, ok := params["loadBalancers"].([]any); ok && len(lbs) > 0 {
		if lb, ok := lbs[0].(map[string]any); ok {
			if tgARN, ok := lb["targetGroupArn"].(string); ok {
				tgR, err := store.GetByProviderARN("aws", tgARN)
				if err == nil {
					spec["TargetGroupRef"] = tgR.URN
				}
			}
			if cn, ok := lb["containerName"].(string); ok {
				spec["ContainerName"] = cn
			}
			if cp, ok := lb["containerPort"].(float64); ok {
				spec["ContainerPort"] = int(cp)
			}
		}
	}

	r, err := store.Create("container-service", serviceName, spec)
	if err != nil {
		return nil, err
	}

	svcARN := id.ECSARN(fmt.Sprintf("service/%s/%s", clusterR.Spec["Name"], serviceName))
	store.SetProviderARN(r.URN, "aws", svcARN)
	store.SetProviderID(r.URN, "aws", svcARN)

	// Store deployment controller type in provider meta
	deployControllerType := "ECS"
	if dc, ok := params["deploymentController"].(map[string]any); ok {
		if t, ok := dc["type"].(string); ok {
			deployControllerType = t
		}
	}
	r.ProviderMeta["deploymentController"] = map[string]any{"type": deployControllerType}
	r.ProviderMeta["schedulingStrategy"] = "REPLICA"

	if tags, ok := params["tags"].([]any); ok && len(tags) > 0 {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{
		"service": m.formatService(r, svcARN, clusterARN, taskDefARN, id, store),
	}, nil
}

func (m *ECSMapper) describeServices(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	clusterRef, _ := params["cluster"].(string)
	if clusterRef == "" {
		clusterRef = "default"
	}

	services, _ := params["services"].([]any)
	var result []map[string]any
	var failures []map[string]any

	for _, ref := range services {
		name, _ := ref.(string)
		if name == "" {
			continue
		}

		r, svcARN := m.resolveService(name, clusterRef, store, id)
		if r == nil {
			// Check deleted services cache — provider polls multiple times
			m.mu.RLock()
			cached, ok := m.deletedServices[name]
			m.mu.RUnlock()
			if ok {
				result = append(result, cached)
				continue
			}
			failures = append(failures, map[string]any{
				"arn":    name,
				"reason": "MISSING",
			})
			continue
		}

		clusterURN, _ := r.Spec["ClusterRef"].(string)
		clusterR, _ := store.Get(clusterURN)
		clusterARN := ""
		if clusterR != nil {
			clusterARN = clusterR.ProviderARN["aws"]
		}

		taskDefURN, _ := r.Spec["TaskDefinitionRef"].(string)
		taskDefR, _ := store.Get(taskDefURN)
		taskDefARN := ""
		if taskDefR != nil {
			taskDefARN = taskDefR.ProviderARN["aws"]
		}

		result = append(result, m.formatService(r, svcARN, clusterARN, taskDefARN, id, store))
	}

	return map[string]any{
		"services": result,
		"failures": failures,
	}, nil
}

func (m *ECSMapper) updateService(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	clusterRef, _ := params["cluster"].(string)
	if clusterRef == "" {
		clusterRef = "default"
	}

	svcRef, _ := params["service"].(string)
	r, svcARN := m.resolveService(svcRef, clusterRef, store, id)
	if r == nil {
		return nil, &core.NotFoundError{URN: svcRef}
	}

	updates := map[string]any{}

	if td, ok := params["taskDefinition"].(string); ok {
		tdR, _ := m.resolveTaskDefinition(td, store, id)
		if tdR != nil {
			updates["TaskDefinitionRef"] = tdR.URN
		}
	}

	if dc, ok := params["desiredCount"].(float64); ok {
		updates["DesiredCount"] = int(dc)
	}

	if hcg, ok := params["healthCheckGracePeriodSeconds"].(float64); ok {
		updates["HealthCheckGracePeriod"] = int(hcg)
	}

	if len(updates) > 0 {
		store.Update(r.URN, updates)
	}

	clusterURN, _ := r.Spec["ClusterRef"].(string)
	clusterR, _ := store.Get(clusterURN)
	clusterARN := ""
	if clusterR != nil {
		clusterARN = clusterR.ProviderARN["aws"]
	}

	taskDefURN, _ := r.Spec["TaskDefinitionRef"].(string)
	taskDefR, _ := store.Get(taskDefURN)
	taskDefARN := ""
	if taskDefR != nil {
		taskDefARN = taskDefR.ProviderARN["aws"]
	}

	return map[string]any{
		"service": m.formatService(r, svcARN, clusterARN, taskDefARN, id, store),
	}, nil
}

func (m *ECSMapper) deleteService(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	clusterRef, _ := params["cluster"].(string)
	if clusterRef == "" {
		clusterRef = "default"
	}

	svcRef, _ := params["service"].(string)
	r, svcARN := m.resolveService(svcRef, clusterRef, store, id)
	if r == nil {
		return nil, &core.NotFoundError{URN: svcRef}
	}

	clusterURN, _ := r.Spec["ClusterRef"].(string)
	clusterR, _ := store.Get(clusterURN)
	clusterARN := ""
	if clusterR != nil {
		clusterARN = clusterR.ProviderARN["aws"]
	}

	taskDefURN, _ := r.Spec["TaskDefinitionRef"].(string)
	taskDefR, _ := store.Get(taskDefURN)
	taskDefARN := ""
	if taskDefR != nil {
		taskDefARN = taskDefR.ProviderARN["aws"]
	}

	// Build response before deleting
	r.Status["State"] = "INACTIVE"
	svc := m.formatService(r, svcARN, clusterARN, taskDefARN, id, store)

	// Cache for subsequent DescribeServices polling
	m.mu.Lock()
	m.deletedServices[svcARN] = svc
	m.mu.Unlock()

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return map[string]any{
		"service": svc,
	}, nil
}

func (m *ECSMapper) resolveService(ref, clusterRef string, store *core.Store, id *awsutil.AWSIdentity) (*core.Resource, string) {
	if strings.HasPrefix(ref, "arn:") {
		r, err := store.GetByProviderARN("aws", ref)
		if err == nil {
			return r, ref
		}
		return nil, ""
	}

	clusterR, _ := m.resolveCluster(clusterRef, store, id)
	if clusterR == nil {
		return nil, ""
	}

	for _, r := range store.List("container-service") {
		if r.Spec["ClusterRef"] == clusterR.URN && r.Spec["Name"] == ref {
			return r, r.ProviderARN["aws"]
		}
	}
	return nil, ""
}

func (m *ECSMapper) formatService(r *core.Resource, svcARN, clusterARN, taskDefARN string, id *awsutil.AWSIdentity, store *core.Store) map[string]any {
	desiredCount := 1
	if v, ok := r.Spec["DesiredCount"].(int); ok {
		desiredCount = v
	}

	runningCount := 0
	if v, ok := r.Outputs["RunningCount"].(int); ok {
		runningCount = v
	}

	launchType, _ := r.Spec["LaunchType"].(string)
	healthCheckGrace := 0
	if v, ok := r.Spec["HealthCheckGracePeriod"].(int); ok {
		healthCheckGrace = v
	}

	deployControllerType := "ECS"
	if dc, ok := r.ProviderMeta["deploymentController"].(map[string]any); ok {
		if t, ok := dc["type"].(string); ok {
			deployControllerType = t
		}
	}

	schedulingStrategy := "REPLICA"
	if ss, ok := r.ProviderMeta["schedulingStrategy"].(string); ok {
		schedulingStrategy = ss
	}

	now := time.Now().UTC().Format(time.RFC3339)

	deployment := map[string]any{
		"id":             fmt.Sprintf("ecs-svc/%s", ecsDeployID()),
		"status":         "PRIMARY",
		"taskDefinition": taskDefARN,
		"desiredCount":   desiredCount,
		"runningCount":   runningCount,
		"pendingCount":   0,
		"launchType":     launchType,
		"createdAt":      now,
		"updatedAt":      now,
	}

	result := map[string]any{
		"serviceArn":                    svcARN,
		"serviceName":                   r.Spec["Name"],
		"clusterArn":                    clusterARN,
		"taskDefinition":                taskDefARN,
		"desiredCount":                  desiredCount,
		"runningCount":                  runningCount,
		"pendingCount":                  0,
		"status":                        r.Status["State"],
		"launchType":                    launchType,
		"deploymentController":          map[string]any{"type": deployControllerType},
		"schedulingStrategy":            schedulingStrategy,
		"deployments":                   []any{deployment},
		"healthCheckGracePeriodSeconds": healthCheckGrace,
		"createdAt":                     r.CreatedAt.UTC().Format(time.RFC3339),
	}

	// Network configuration
	if subRefs, ok := r.Spec["SubnetRefs"].([]string); ok && len(subRefs) > 0 {
		var subnets []string
		for _, ref := range subRefs {
			if subR, err := store.Get(ref); err == nil {
				subnets = append(subnets, subR.ProviderID["aws"])
			}
		}
		var sgs []string
		if sgRefs, ok := r.Spec["SecurityGroupRefs"].([]string); ok {
			for _, ref := range sgRefs {
				if sgR, err := store.Get(ref); err == nil {
					sgs = append(sgs, sgR.ProviderID["aws"])
				}
			}
		}
		result["networkConfiguration"] = map[string]any{
			"awsvpcConfiguration": map[string]any{
				"subnets":        subnets,
				"securityGroups": sgs,
				"assignPublicIp": "DISABLED",
			},
		}
	}

	// Load balancers
	if tgRef, ok := r.Spec["TargetGroupRef"].(string); ok && tgRef != "" {
		if tgR, err := store.Get(tgRef); err == nil {
			lb := map[string]any{
				"targetGroupArn": tgR.ProviderARN["aws"],
			}
			if cn, ok := r.Spec["ContainerName"].(string); ok {
				lb["containerName"] = cn
			}
			if cp, ok := r.Spec["ContainerPort"].(int); ok {
				lb["containerPort"] = cp
			}
			result["loadBalancers"] = []any{lb}
		}
	}

	tags, _ := store.GetTags(r.URN)
	if len(tags) > 0 {
		result["tags"] = awsutil.FormatECSTags(tags)
	}

	return result
}

func ecsDeployID() string {
	b := make([]byte, 10)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}
