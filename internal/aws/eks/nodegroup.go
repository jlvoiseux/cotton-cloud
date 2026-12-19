package eks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func (s *service) nodegroupRoutes(route func(string, int, func(*http.Request) (any, error))) {
	route("POST /clusters/{name}/node-groups", http.StatusOK, s.createNodegroup)
	route("GET /clusters/{name}/node-groups", http.StatusOK, s.listNodegroups)
	route("GET /clusters/{name}/node-groups/{ng}", http.StatusOK, s.describeNodegroup)
	route("DELETE /clusters/{name}/node-groups/{ng}", http.StatusOK, s.deleteNodegroup)
	route("POST /clusters/{name}/node-groups/{ng}/update-config", http.StatusOK, s.updateNodegroupConfig)
}

type scalingConfig struct {
	MinSize     *int `json:"minSize"`
	MaxSize     *int `json:"maxSize"`
	DesiredSize *int `json:"desiredSize"`
}

type nodegroupUpdateConfig struct {
	MaxUnavailable           *int            `json:"maxUnavailable"`
	MaxUnavailablePercentage *int            `json:"maxUnavailablePercentage"`
	UpdateStrategy           json.RawMessage `json:"updateStrategy"`
}

type createNodegroupRequest struct {
	NodegroupName string                 `json:"nodegroupName"`
	ScalingConfig *scalingConfig         `json:"scalingConfig"`
	DiskSize      *int                   `json:"diskSize"`
	Subnets       []string               `json:"subnets"`
	InstanceTypes []string               `json:"instanceTypes"`
	AMIType       string                 `json:"amiType"`
	NodeRole      string                 `json:"nodeRole"`
	Labels        map[string]string      `json:"labels"`
	Taints        []model.Taint          `json:"taints"`
	Tags          map[string]string      `json:"tags"`
	UpdateConfig  *nodegroupUpdateConfig `json:"updateConfig"`
	CapacityType  string                 `json:"capacityType"`
	Version       string                 `json:"version"`
	// Features Cotton Cloud does not have.
	RemoteAccess   json.RawMessage `json:"remoteAccess"`
	LaunchTemplate json.RawMessage `json:"launchTemplate"`
	ReleaseVersion string          `json:"releaseVersion"`
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func (s *service) createNodegroup(r *http.Request) (any, error) {
	clusterName := r.PathValue("name")
	cluster, err := s.getCluster(clusterName)
	if err != nil {
		return nil, err
	}
	var req createNodegroupRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	switch {
	case present(req.RemoteAccess):
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateNodegroup with remoteAccess"}
	case present(req.LaunchTemplate):
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateNodegroup with a launch template"}
	case req.ReleaseVersion != "":
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateNodegroup with releaseVersion"}
	}
	if cluster.Deleting {
		return nil, inUse("Cluster " + clusterName + " is being deleted")
	}
	if req.NodegroupName == "" || req.NodeRole == "" || len(req.Subnets) == 0 {
		return nil, invalid("nodegroupName, nodeRole and subnets are required")
	}
	var cspec model.EKSClusterSpec
	cluster.DecodeSpec(&cspec)
	for _, id := range req.Subnets {
		o, err := s.store.Get(model.KindSubnet, id)
		if err != nil {
			return nil, invalid("The subnet ID '" + id + "' does not exist")
		}
		var sub model.SubnetSpec
		o.DecodeSpec(&sub)
		if sub.VPCID != cspec.VPCID {
			return nil, invalid("Subnet " + id + " is not in the cluster's VPC " + cspec.VPCID)
		}
	}
	version := req.Version
	if version == "" {
		version = cspec.Version
	}
	if version != cspec.Version {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "a node group version other than the cluster's"}
	}

	spec := model.EKSNodegroupSpec{
		ARN:            s.id.ARN("eks", fmt.Sprintf("nodegroup/%s/%s/%s", clusterName, req.NodegroupName, uuid())),
		Cluster:        clusterName,
		Name:           req.NodegroupName,
		Version:        version,
		NodeRole:       req.NodeRole,
		SubnetIDs:      req.Subnets,
		InstanceTypes:  req.InstanceTypes,
		AMIType:        req.AMIType,
		CapacityType:   req.CapacityType,
		DiskSize:       20,
		MinSize:        1,
		MaxSize:        2,
		DesiredSize:    2,
		MaxUnavailable: 1,
		Labels:         req.Labels,
		Taints:         req.Taints,
		CreatedAt:      float64(time.Now().Unix()),
	}
	if len(spec.InstanceTypes) == 0 {
		spec.InstanceTypes = []string{"t3.medium"}
	}
	if spec.AMIType == "" {
		spec.AMIType = model.DefaultAMIType
	}
	if _, err := model.NodeArch(spec.AMIType); err != nil {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: err.Error()}
	}
	for _, t := range spec.InstanceTypes {
		if _, err := model.InstanceType(t); err != nil {
			return nil, invalid(err.Error())
		}
	}
	if _, err := model.Scaled(model.Resources{}, 0, req.Tags, 0); err != nil {
		return nil, invalid(err.Error())
	}
	if spec.CapacityType == "" {
		spec.CapacityType = "ON_DEMAND"
	}
	if req.DiskSize != nil {
		spec.DiskSize = *req.DiskSize
	}
	if err := applyScaling(&spec, req.ScalingConfig); err != nil {
		return nil, err
	}
	if err := applyUpdateConfig(&spec, req.UpdateConfig); err != nil {
		return nil, err
	}
	for _, t := range spec.Taints {
		if _, ok := model.KubeEffects[t.Effect]; !ok || t.Key == "" {
			return nil, invalid(fmt.Sprintf("invalid taint %+v", t))
		}
	}
	if spec.UDP, err = parseNodePorts(req.Tags); err != nil {
		return nil, err
	}
	if spec.Ports, err = model.ParsePorts(req.Tags[model.TagPorts]); err != nil {
		return nil, invalid(err.Error())
	}
	id := model.NodegroupID(clusterName, req.NodegroupName)
	if err := s.checkHostPorts(id, spec); err != nil {
		return nil, err
	}
	if _, err := s.store.Create(model.KindEKSNodegroup, id, clusterName, spec, req.Tags); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, inUse("NodeGroup already exists with name " + req.NodegroupName + " and cluster name " + clusterName)
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindEKSNodegroup, id)
	return map[string]any{"nodegroup": nodegroup(o)}, nil
}

func applyScaling(spec *model.EKSNodegroupSpec, sc *scalingConfig) error {
	if sc != nil {
		if sc.MinSize != nil {
			spec.MinSize = *sc.MinSize
		}
		if sc.MaxSize != nil {
			spec.MaxSize = *sc.MaxSize
		}
		if sc.DesiredSize != nil {
			spec.Resize(*sc.DesiredSize)
		}
	}
	if spec.MinSize < 0 || spec.MaxSize < 1 || spec.MinSize > spec.MaxSize ||
		spec.DesiredSize < spec.MinSize || spec.DesiredSize > spec.MaxSize {
		return invalid(fmt.Sprintf("invalid scaling config: minSize %d, maxSize %d, desiredSize %d (need 0 <= min <= desired <= max, max >= 1)",
			spec.MinSize, spec.MaxSize, spec.DesiredSize))
	}
	return nil
}

func applyUpdateConfig(spec *model.EKSNodegroupSpec, uc *nodegroupUpdateConfig) error {
	if uc == nil {
		return nil
	}
	if uc.MaxUnavailablePercentage != nil || present(uc.UpdateStrategy) {
		return &apierr.NotImplementedError{Service: "eks", Operation: "node group updateConfig other than maxUnavailable"}
	}
	if uc.MaxUnavailable != nil {
		spec.MaxUnavailable = *uc.MaxUnavailable
	}
	return nil
}

// parseNodePorts reads the UDP range from the node group's tags.
func parseNodePorts(tags map[string]string) (*model.NodePorts, error) {
	rng, ok := tags[model.TagUDPPorts]
	if !ok {
		if _, ok := tags[model.TagUDPHostPort]; ok {
			return nil, invalid(model.TagUDPHostPort + " needs " + model.TagUDPPorts)
		}
		return nil, nil
	}
	bad := invalid(fmt.Sprintf("tag %s: want a port range like 7000-7099, got %q", model.TagUDPPorts, rng))
	lo, hi, ok := strings.Cut(rng, "-")
	if !ok {
		return nil, bad
	}
	start, err1 := strconv.Atoi(lo)
	end, err2 := strconv.Atoi(hi)
	if err1 != nil || err2 != nil || start < 1 || end > 65535 || end < start {
		return nil, bad
	}
	p := &model.NodePorts{Start: start, Count: end - start + 1, HostStart: start}
	if p.Count > model.MaxNodePorts {
		return nil, invalid(fmt.Sprintf("tag %s: at most %d ports", model.TagUDPPorts, model.MaxNodePorts))
	}
	if h, ok := tags[model.TagUDPHostPort]; ok {
		if p.HostStart, err1 = strconv.Atoi(h); err1 != nil || p.HostStart < 1 {
			return nil, invalid(fmt.Sprintf("tag %s: want a port, got %q", model.TagUDPHostPort, h))
		}
	}
	return p, nil
}

// checkHostPorts refuses a node group whose nodes, up to maxSize of them,
// could publish a host port another node group publishes, or that
// publishes the same port twice.
func (s *service) checkHostPorts(id string, spec model.EKSNodegroupSpec) error {
	if spec.UDP != nil {
		if _, last := spec.UDP.HostRange(spec.MaxSize); last > 65535 {
			return invalid(fmt.Sprintf("UDP host ports %d-%d for %d nodes go past 65535", spec.UDP.HostStart, last, spec.MaxSize))
		}
		for _, p := range spec.Ports {
			if f, l := spec.UDP.HostRange(spec.MaxSize); p.Protocol == "udp" && p.Host >= f && p.Host <= l {
				return invalid(fmt.Sprintf("tag %s: %s is in the group's own UDP host ports %d-%d", model.TagPorts, p, f, l))
			}
		}
	}
	others, err := s.store.List(model.KindEKSNodegroup)
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID == id {
			continue
		}
		var other model.EKSNodegroupSpec
		o.DecodeSpec(&other)
		if err := portsOverlap(spec, other); err != nil {
			return invalid(fmt.Sprintf("%v (node group %s)", err, o.ID))
		}
	}
	return nil
}

// portsOverlap reports a host port both groups would publish.
func portsOverlap(a, b model.EKSNodegroupSpec) error {
	if a.UDP != nil && b.UDP != nil {
		first, last := a.UDP.HostRange(a.MaxSize)
		f, l := b.UDP.HostRange(b.MaxSize)
		if first <= l && f <= last {
			return fmt.Errorf("UDP host ports %d-%d (for up to %d nodes) overlap %d-%d; set the %s tag",
				first, last, a.MaxSize, f, l, model.TagUDPHostPort)
		}
	}
	inUDP := func(g model.EKSNodegroupSpec, p model.FixedPort) bool {
		if g.UDP == nil || p.Protocol != "udp" {
			return false
		}
		f, l := g.UDP.HostRange(g.MaxSize)
		return p.Host >= f && p.Host <= l
	}
	for _, p := range a.Ports {
		if inUDP(b, p) {
			return fmt.Errorf("tag %s: %s is in the UDP host ports of another group", model.TagPorts, p)
		}
		for _, q := range b.Ports {
			if p.Host == q.Host && p.Protocol == q.Protocol {
				return fmt.Errorf("tag %s: host port %d/%s is already published", model.TagPorts, p.Host, p.Protocol)
			}
		}
	}
	for _, q := range b.Ports {
		if inUDP(a, q) {
			return fmt.Errorf("UDP host ports overlap port %s of another group", q)
		}
	}
	return nil
}

func nodegroupStatus(o *store.Object) string {
	switch {
	case o.Deleting:
		return "DELETING"
	case o.ObservedGeneration > 0 && o.ObservedGeneration != o.Generation:
		return "UPDATING"
	case o.Phase == store.PhaseActive, o.Phase == store.PhaseStopped:
		return "ACTIVE"
	case o.Phase == store.PhaseFailed:
		return "DEGRADED"
	case o.ObservedGeneration > 0:
		return "UPDATING"
	default:
		return "CREATING"
	}
}

func nodegroup(o *store.Object) map[string]any {
	var spec model.EKSNodegroupSpec
	o.DecodeSpec(&spec)
	taints := []map[string]any{}
	for _, t := range spec.Taints {
		taints = append(taints, map[string]any{"key": t.Key, "value": t.Value, "effect": t.Effect})
	}
	labels := spec.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	return map[string]any{
		"nodegroupName":  spec.Name,
		"nodegroupArn":   spec.ARN,
		"clusterName":    spec.Cluster,
		"version":        spec.Version,
		"releaseVersion": releaseVersion(spec.Version),
		"createdAt":      spec.CreatedAt,
		"modifiedAt":     float64(o.UpdatedAt.Unix()),
		"status":         nodegroupStatus(o),
		"capacityType":   spec.CapacityType,
		"scalingConfig": map[string]any{
			"minSize": spec.MinSize, "maxSize": spec.MaxSize, "desiredSize": spec.DesiredSize,
		},
		"instanceTypes": spec.InstanceTypes,
		"subnets":       spec.SubnetIDs,
		"amiType":       spec.AMIType,
		"nodeRole":      spec.NodeRole,
		"labels":        labels,
		"taints":        taints,
		"diskSize":      spec.DiskSize,
		"resources": map[string]any{
			"autoScalingGroups": []map[string]any{{"name": "eks-" + spec.Name + "-" + strings.ToLower(randomHex(4))}},
		},
		"health":       map[string]any{"issues": []any{}},
		"updateConfig": map[string]any{"maxUnavailable": spec.MaxUnavailable},
		"tags":         nonNilMap(o.Tags),
	}
}

// releaseVersion names the k3s release behind a version, standing in for
// an AMI release.
func releaseVersion(version string) string {
	img, err := model.K3sImage(version)
	if err != nil {
		return ""
	}
	_, tag, _ := strings.Cut(img, ":")
	return strings.TrimPrefix(tag, "v")
}

func (s *service) getNodegroup(r *http.Request) (*store.Object, error) {
	cluster, name := r.PathValue("name"), r.PathValue("ng")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	o, err := s.store.Get(model.KindEKSNodegroup, model.NodegroupID(cluster, name))
	if err != nil {
		return nil, notFound("node group found for name: " + name)
	}
	return o, nil
}

func (s *service) describeNodegroup(r *http.Request) (any, error) {
	o, err := s.getNodegroup(r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"nodegroup": nodegroup(o)}, nil
}

func (s *service) listNodegroups(r *http.Request) (any, error) {
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	objs, err := s.store.ListChildren(model.KindEKSNodegroup, cluster)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, o := range objs {
		var spec model.EKSNodegroupSpec
		o.DecodeSpec(&spec)
		names = append(names, spec.Name)
	}
	return map[string]any{"nodegroups": names}, nil
}

func (s *service) deleteNodegroup(r *http.Request) (any, error) {
	o, err := s.getNodegroup(r)
	if err != nil {
		return nil, err
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	o = s.store.Refresh(o)
	return map[string]any{"nodegroup": nodegroup(o)}, nil
}

// update-config changes the scaling and update configs, labels and taints.
// The update is reported in progress until the reconciler has converged
// (see describeUpdate): it relabels and retaints the existing nodes.
func (s *service) updateNodegroupConfig(r *http.Request) (any, error) {
	o, err := s.getNodegroup(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		Labels *struct {
			AddOrUpdate map[string]string `json:"addOrUpdateLabels"`
			Remove      []string          `json:"removeLabels"`
		} `json:"labels"`
		Taints *struct {
			AddOrUpdate []model.Taint `json:"addOrUpdateTaints"`
			Remove      []model.Taint `json:"removeTaints"`
		} `json:"taints"`
		ScalingConfig *scalingConfig         `json:"scalingConfig"`
		UpdateConfig  *nodegroupUpdateConfig `json:"updateConfig"`
		NodeRepair    json.RawMessage        `json:"nodeRepairConfig"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if present(req.NodeRepair) {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "UpdateNodegroupConfig with nodeRepairConfig"}
	}
	// Read, change and write in one go: the cluster autoscaler resizes
	// the same spec.
	err = store.MutateSpec(s.store, o.Kind, o.ID, func(o *store.Object, spec *model.EKSNodegroupSpec) error {
		if o.Deleting {
			return inUse("Node group is being deleted")
		}
		if err := applyScaling(spec, req.ScalingConfig); err != nil {
			return err
		}
		if err := applyUpdateConfig(spec, req.UpdateConfig); err != nil {
			return err
		}
		if l := req.Labels; l != nil {
			if spec.Labels == nil {
				spec.Labels = map[string]string{}
			}
			for k, v := range l.AddOrUpdate {
				spec.Labels[k] = v
			}
			for _, k := range l.Remove {
				delete(spec.Labels, k)
			}
		}
		if t := req.Taints; t != nil {
			var kept []model.Taint
			for _, old := range spec.Taints {
				drop := false
				for _, r := range append(append([]model.Taint{}, t.Remove...), t.AddOrUpdate...) {
					if r.Key == old.Key && (r.Effect == "" || r.Effect == old.Effect) {
						drop = true
					}
				}
				if !drop {
					kept = append(kept, old)
				}
			}
			for _, n := range t.AddOrUpdate {
				if _, ok := model.KubeEffects[n.Effect]; !ok || n.Key == "" {
					return invalid(fmt.Sprintf("invalid taint %+v", n))
				}
				kept = append(kept, n)
			}
			spec.Taints = kept
		}
		return s.checkHostPorts(o.ID, *spec)
	})
	if err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	u := doneUpdate("ConfigUpdate")
	u["status"] = nodegroupUpdateStatus(o)
	return map[string]any{"update": u}, nil
}

// nodegroupUpdateStatus reports an update done once the reconciler has
// converged on the latest spec.
func nodegroupUpdateStatus(o *store.Object) string {
	if o.Phase == store.PhaseFailed && o.ObservedGeneration == o.Generation {
		return "Failed"
	}
	if o.Phase == store.PhaseActive && o.ObservedGeneration == o.Generation {
		return "Successful"
	}
	return "InProgress"
}

func uuid() string {
	h := strings.ToLower(randomHex(16))
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
