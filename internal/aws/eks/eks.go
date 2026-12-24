// Package eks serves the EKS API (REST-JSON): clusters here, node groups and
// add-ons in their own files. Clusters are realized by the reconciler in
// internal/eks; this package only records desired state and reports it.
package eks

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

var codes = aws.ErrorCodes{
	NotFound: "ResourceNotFoundException", NotFoundStatus: http.StatusNotFound,
	AlreadyExists:    "ResourceInUseException",
	InvalidParameter: "InvalidParameterException",
}

type service struct {
	id    aws.Identity
	store *store.Store
	// mu serializes checking host ports (API ports, node ports) and
	// claiming them: Tofu creates node groups in parallel.
	mu sync.Mutex
}

func New(id aws.Identity, st *store.Store) *aws.RestService {
	s := &service{id: id, store: st}
	// Clusters of an older Cotton Cloud report a group that has no record.
	clusters, _ := st.List(model.KindEKSCluster)
	for _, o := range clusters {
		var spec model.EKSClusterSpec
		if o.DecodeSpec(&spec); !o.Deleting {
			if err := aws.EnsureClusterSecurityGroup(st, o.ID, spec); err != nil {
				slog.Warn("cluster security group", "cluster", o.ID, "error", err)
			}
		}
	}
	mux := http.NewServeMux()
	route := func(pattern string, status int, fn func(r *http.Request) (any, error)) {
		mux.Handle(pattern, aws.RestHandler(codes, status, fn))
	}
	route("POST /clusters", http.StatusOK, s.createCluster)
	route("GET /clusters", http.StatusOK, s.listClusters)
	route("GET /clusters/{name}", http.StatusOK, s.describeCluster)
	route("DELETE /clusters/{name}", http.StatusOK, s.deleteCluster)
	route("POST /clusters/{name}/update-config", http.StatusOK, s.updateClusterConfig)
	route("GET /clusters/{name}/updates/{id}", http.StatusOK, s.describeUpdate)
	route("GET /tags/{arn...}", http.StatusOK, s.listTags)
	route("POST /tags/{arn...}", http.StatusOK, s.tagResource)
	route("DELETE /tags/{arn...}", http.StatusOK, s.untagResource)
	s.nodegroupRoutes(route)
	s.addonRoutes(route)
	s.identityRoutes(route)
	mux.Handle("/", aws.RestNotImplemented("eks"))
	return &aws.RestService{Name: "eks", Handler: mux}
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return &apierr.InvalidParameterError{Field: "body", Message: err.Error()}
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

func invalid(msg string) error {
	return &aws.Error{Code: "InvalidParameterException", Message: msg, Status: http.StatusBadRequest}
}

func notFound(what string) error {
	return &aws.Error{Code: "ResourceNotFoundException", Message: "No " + what + " found.", Status: http.StatusNotFound}
}

func inUse(msg string) error {
	return &aws.Error{Code: "ResourceInUseException", Message: msg, Status: http.StatusConflict}
}

// --- clusters ---

type vpcConfig struct {
	SubnetIDs             []string `json:"subnetIds"`
	SecurityGroupIDs      []string `json:"securityGroupIds"`
	EndpointPublicAccess  *bool    `json:"endpointPublicAccess,omitempty"`
	EndpointPrivateAccess *bool    `json:"endpointPrivateAccess,omitempty"`
	PublicAccessCIDRs     []string `json:"publicAccessCidrs,omitempty"`
}

type logSetup struct {
	Types   []string `json:"types"`
	Enabled bool     `json:"enabled"`
}

type createClusterRequest struct {
	Name                    string    `json:"name"`
	Version                 string    `json:"version"`
	RoleARN                 string    `json:"roleArn"`
	ResourcesVpcConfig      vpcConfig `json:"resourcesVpcConfig"`
	KubernetesNetworkConfig *struct {
		ServiceIPv4CIDR string `json:"serviceIpv4Cidr"`
		IPFamily        string `json:"ipFamily"`
		ElasticLB       *struct {
			Enabled bool `json:"enabled"`
		} `json:"elasticLoadBalancing"`
	} `json:"kubernetesNetworkConfig"`
	Logging *struct {
		ClusterLogging []logSetup `json:"clusterLogging"`
	} `json:"logging"`
	Tags         map[string]string `json:"tags"`
	AccessConfig *struct {
		AuthenticationMode string `json:"authenticationMode"`
		BootstrapAdmin     *bool  `json:"bootstrapClusterCreatorAdminPermissions"`
	} `json:"accessConfig"`
	UpgradePolicy *struct {
		SupportType string `json:"supportType"`
	} `json:"upgradePolicy"`
	// Features Cotton Cloud does not have: any of these set is refused.
	EncryptionConfig    json.RawMessage `json:"encryptionConfig"`
	OutpostConfig       json.RawMessage `json:"outpostConfig"`
	RemoteNetworkConfig json.RawMessage `json:"remoteNetworkConfig"`
	ComputeConfig       *struct {
		Enabled *bool `json:"enabled"`
	} `json:"computeConfig"`
}

func (s *service) createCluster(r *http.Request) (any, error) {
	var req createClusterRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	switch {
	case present(req.EncryptionConfig):
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with encryptionConfig"}
	case present(req.OutpostConfig):
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with outpostConfig"}
	case present(req.RemoteNetworkConfig):
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with remoteNetworkConfig"}
	case req.ComputeConfig != nil && req.ComputeConfig.Enabled != nil && *req.ComputeConfig.Enabled:
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with EKS Auto Mode"}
	case req.KubernetesNetworkConfig != nil && req.KubernetesNetworkConfig.IPFamily == "ipv6":
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with IPv6"}
	case req.KubernetesNetworkConfig != nil && req.KubernetesNetworkConfig.ElasticLB != nil && req.KubernetesNetworkConfig.ElasticLB.Enabled:
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with elasticLoadBalancing"}
	case req.KubernetesNetworkConfig != nil && req.KubernetesNetworkConfig.ServiceIPv4CIDR != "" && req.KubernetesNetworkConfig.ServiceIPv4CIDR != serviceCIDR:
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with a serviceIpv4Cidr other than " + serviceCIDR}
	}
	if req.Name == "" || req.RoleARN == "" {
		return nil, invalid("name and roleArn are required")
	}
	if !validName(req.Name) {
		return nil, invalid("Cotton Cloud needs a cluster name of lowercase letters, digits and hyphens: " + req.Name)
	}
	version := req.Version
	if version == "" {
		version = model.DefaultEKSVersion
	}
	if _, err := model.K3sImage(version); err != nil {
		return nil, invalid(err.Error())
	}
	vpcID, err := s.vpcOfSubnets(req.ResourcesVpcConfig.SubnetIDs)
	if err != nil {
		return nil, err
	}
	if err := aws.CheckSecurityGroups(s.store, vpcID, req.ResourcesVpcConfig.SecurityGroupIDs); err != nil {
		return nil, invalid(err.Error())
	}

	spec := model.EKSClusterSpec{
		ARN:                    s.id.ARN("eks", "cluster/"+req.Name),
		Version:                version,
		RoleARN:                req.RoleARN,
		VPCID:                  vpcID,
		SubnetIDs:              req.ResourcesVpcConfig.SubnetIDs,
		SecurityGroupIDs:       nonNil(req.ResourcesVpcConfig.SecurityGroupIDs),
		ClusterSecurityGroupID: aws.NewID("sg"),
		EndpointPublicAccess:   boolOr(req.ResourcesVpcConfig.EndpointPublicAccess, true),
		EndpointPrivateAccess:  boolOr(req.ResourcesVpcConfig.EndpointPrivateAccess, false),
		PublicAccessCIDRs:      req.ResourcesVpcConfig.PublicAccessCIDRs,
		AuthenticationMode:     "CONFIG_MAP",
		BootstrapAdmin:         true,
		UpgradeSupportType:     "EXTENDED",
		OIDCIssuer:             fmt.Sprintf("https://oidc.eks.%s.amazonaws.com/id/%s", s.id.Region, randomHex(16)),
		CreatedAt:              float64(time.Now().Unix()),
	}
	if len(spec.PublicAccessCIDRs) == 0 {
		spec.PublicAccessCIDRs = []string{"0.0.0.0/0"}
	}
	if a := req.AccessConfig; a != nil {
		if a.AuthenticationMode != "" {
			spec.AuthenticationMode = a.AuthenticationMode
		}
		spec.BootstrapAdmin = boolOr(a.BootstrapAdmin, true)
	}
	if u := req.UpgradePolicy; u != nil && u.SupportType != "" {
		spec.UpgradeSupportType = u.SupportType
	}
	if l := req.Logging; l != nil {
		spec.LoggingTypes = enabledLogTypes(nil, l.ClusterLogging)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.clusterOptions(&spec, req.Tags); err != nil {
		return nil, err
	}
	if _, err := s.store.Create(model.KindEKSCluster, req.Name, "", spec, req.Tags); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, inUse("cluster " + req.Name + " exists already")
		}
		return nil, err
	}
	if err := aws.EnsureClusterSecurityGroup(s.store, req.Name, spec); err != nil {
		return nil, err
	}
	o, _ := s.store.Get(model.KindEKSCluster, req.Name)
	return map[string]any{"cluster": s.cluster(o)}, nil
}

// clusterOptions reads Cotton Cloud's cluster tags and allocates the API
// port.
func (s *service) clusterOptions(spec *model.EKSClusterSpec, tags map[string]string) error {
	if v, ok := tags[model.TagDisable]; ok {
		for _, c := range strings.Split(v, ",") {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if !model.DisableableComponents[c] {
				return invalid(fmt.Sprintf("tag %s: %q cannot be disabled (only metrics-server, network-policy)", model.TagDisable, c))
			}
			spec.Disable = append(spec.Disable, c)
		}
	}
	if v, ok := tags[model.TagSingleNode]; ok {
		spec.SingleNode = v == "true"
	}
	others, err := s.store.List(model.KindEKSCluster)
	if err != nil {
		return err
	}
	used := map[int]string{}
	for _, o := range others {
		var c model.EKSClusterSpec
		o.DecodeSpec(&c)
		used[c.APIPort] = o.ID
	}
	if v, ok := tags[model.TagAPIPort]; ok {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1024 || p > 65535 {
			return invalid(fmt.Sprintf("tag %s: want a port, got %q", model.TagAPIPort, v))
		}
		if other, taken := used[p]; taken {
			return invalid(fmt.Sprintf("tag %s: port %d is cluster %s's", model.TagAPIPort, p, other))
		}
		spec.APIPort = p
		return nil
	}
	for p := model.APIPortFirst; p <= model.APIPortLast; p++ {
		if _, taken := used[p]; !taken && portFree(p) {
			spec.APIPort = p
			return nil
		}
	}
	return invalid(fmt.Sprintf("no free API port in %d-%d", model.APIPortFirst, model.APIPortLast))
}

// portFree reports whether nothing listens on a port of the Mac's
// loopback.
func portFree(p int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// vpcOfSubnets checks the subnets exist, share a VPC and span two zones, as
// EKS requires, and returns the VPC.
func (s *service) vpcOfSubnets(ids []string) (string, error) {
	if len(ids) < 2 {
		return "", invalid("a cluster needs subnets in 2 availability zones or more")
	}
	vpcID := ""
	zones := map[string]bool{}
	for _, id := range ids {
		o, err := s.store.Get(model.KindSubnet, id)
		if err != nil {
			return "", invalid("no subnet " + id)
		}
		var sub model.SubnetSpec
		o.DecodeSpec(&sub)
		if vpcID != "" && sub.VPCID != vpcID {
			return "", invalid("a cluster's subnets must share one VPC")
		}
		vpcID = sub.VPCID
		zones[sub.AvailabilityZone] = true
	}
	if len(zones) < 2 {
		return "", invalid("a cluster needs subnets in 2 availability zones or more")
	}
	return vpcID, nil
}

func enabledLogTypes(current []string, setups []logSetup) []string {
	set := map[string]bool{}
	for _, t := range current {
		set[t] = true
	}
	for _, l := range setups {
		for _, t := range l.Types {
			set[t] = l.Enabled
		}
	}
	var out []string
	for t, on := range set {
		if on {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// serviceCIDR is k3s's service range, the only one served.
const serviceCIDR = "10.43.0.0/16"

// validName reports whether a cluster or node group name is a lowercase
// DNS label: it names containers and Kubernetes nodes.
func validName(name string) bool {
	if name == "" || len(name) > 63 || name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// resourceStatus maps the store phase to the status of a cluster, node
// group or add-on. failed is what a failed reconcile shows as.
func resourceStatus(o *store.Object, failed string) string {
	switch {
	case o.Deleting:
		return "DELETING"
	case o.ObservedGeneration > 0 && o.ObservedGeneration != o.Generation:
		return "UPDATING"
	case o.Phase == store.PhaseActive, o.Phase == store.PhaseStopped:
		// EKS has no stopped state: a stopped environment is Cotton
		// Cloud's, and Tofu must see nothing to change.
		return "ACTIVE"
	case o.Phase == store.PhaseFailed:
		return failed
	case o.ObservedGeneration > 0:
		return "UPDATING"
	default:
		return "CREATING"
	}
}

// updateStatus reports an update done once the reconciler has converged
// on the latest spec.
func updateStatus(o *store.Object) string {
	if o.Phase == store.PhaseFailed && o.ObservedGeneration == o.Generation {
		return "Failed"
	}
	if (o.Phase == store.PhaseActive || o.Phase == store.PhaseStopped) && o.ObservedGeneration == o.Generation {
		return "Successful"
	}
	return "InProgress"
}

func (s *service) cluster(o *store.Object) map[string]any {
	var spec model.EKSClusterSpec
	o.DecodeSpec(&spec)
	var status model.EKSClusterStatus
	o.DecodeStatus(&status)

	allTypes := []string{"api", "audit", "authenticator", "controllerManager", "scheduler"}
	var enabled, disabled []string
	for _, t := range allTypes {
		if slices.Contains(spec.LoggingTypes, t) {
			enabled = append(enabled, t)
		} else {
			disabled = append(disabled, t)
		}
	}
	logging := []map[string]any{}
	if len(enabled) > 0 {
		logging = append(logging, map[string]any{"types": enabled, "enabled": true})
	}
	if len(disabled) > 0 {
		logging = append(logging, map[string]any{"types": disabled, "enabled": false})
	}
	// Converged once, broken now (a node container gone): AWS would show
	// the cluster as active while it repairs.
	eksStatus := resourceStatus(o, "ACTIVE")
	c := map[string]any{
		"name":      o.ID,
		"arn":       spec.ARN,
		"createdAt": spec.CreatedAt,
		"version":   spec.Version,
		"roleArn":   spec.RoleARN,
		"resourcesVpcConfig": map[string]any{
			"subnetIds":              spec.SubnetIDs,
			"securityGroupIds":       spec.SecurityGroupIDs,
			"clusterSecurityGroupId": spec.ClusterSecurityGroupID,
			"vpcId":                  spec.VPCID,
			"endpointPublicAccess":   spec.EndpointPublicAccess,
			"endpointPrivateAccess":  spec.EndpointPrivateAccess,
			"publicAccessCidrs":      spec.PublicAccessCIDRs,
		},
		"kubernetesNetworkConfig": map[string]any{
			"serviceIpv4Cidr":      serviceCIDR,
			"ipFamily":             "ipv4",
			"elasticLoadBalancing": map[string]any{"enabled": false},
		},
		"logging":         map[string]any{"clusterLogging": logging},
		"identity":        map[string]any{"oidc": map[string]any{"issuer": spec.OIDCIssuer}},
		"status":          eksStatus,
		"platformVersion": "eks.1",
		"tags":            nonNilMap(o.Tags),
		"accessConfig": map[string]any{
			"authenticationMode":                      spec.AuthenticationMode,
			"bootstrapClusterCreatorAdminPermissions": spec.BootstrapAdmin,
		},
		"upgradePolicy": map[string]any{"supportType": spec.UpgradeSupportType},
		"health":        map[string]any{"issues": []any{}},
	}
	if status.Endpoint != "" {
		c["endpoint"] = status.Endpoint
		c["certificateAuthority"] = map[string]any{"data": status.CAData}
	}
	return c
}

func (s *service) getCluster(name string) (*store.Object, error) {
	o, err := s.store.Get(model.KindEKSCluster, name)
	if err != nil {
		return nil, notFound("cluster found for name: " + name)
	}
	return o, nil
}

func (s *service) describeCluster(r *http.Request) (any, error) {
	o, err := s.getCluster(r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"cluster": s.cluster(o)}, nil
}

func (s *service) listClusters(r *http.Request) (any, error) {
	objs, err := s.store.List(model.KindEKSCluster)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, o := range objs {
		names = append(names, o.ID)
	}
	return map[string]any{"clusters": names}, nil
}

func (s *service) deleteCluster(r *http.Request) (any, error) {
	name := r.PathValue("name")
	o, err := s.getCluster(name)
	if err != nil {
		return nil, err
	}
	nodegroups, err := s.store.ListChildren(model.KindEKSNodegroup, name)
	if err != nil {
		return nil, err
	}
	if len(nodegroups) > 0 {
		return nil, inUse("Cluster has nodegroups attached")
	}
	// Add-ons go with their cluster, as on EKS.
	addons, err := s.store.ListChildren(model.KindEKSAddon, name)
	if err != nil {
		return nil, err
	}
	for _, a := range addons {
		if err := s.store.MarkDeleting(a.Kind, a.ID); err != nil {
			return nil, err
		}
	}
	// Pod identity associations and access entries go too.
	for _, kind := range []string{model.KindEKSPodIdentity, model.KindEKSAccessEntry} {
		records, err := s.store.ListChildren(kind, name)
		if err != nil {
			return nil, err
		}
		for _, rec := range records {
			s.store.Remove(rec.Kind, rec.ID)
		}
	}
	if err := s.store.MarkDeleting(model.KindEKSCluster, name); err != nil {
		return nil, err
	}
	o = s.store.Refresh(o)
	return map[string]any{"cluster": s.cluster(o)}, nil
}

// update-config changes the control plane logging, a record, and reports
// it done at once.
func (s *service) updateClusterConfig(r *http.Request) (any, error) {
	name := r.PathValue("name")
	o, err := s.getCluster(name)
	if err != nil {
		return nil, err
	}
	var req struct {
		Logging *struct {
			ClusterLogging []logSetup `json:"clusterLogging"`
		} `json:"logging"`
		ResourcesVpcConfig json.RawMessage `json:"resourcesVpcConfig"`
		AccessConfig       json.RawMessage `json:"accessConfig"`
		UpgradePolicy      json.RawMessage `json:"upgradePolicy"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Logging == nil || present(req.ResourcesVpcConfig) || present(req.AccessConfig) || present(req.UpgradePolicy) {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "UpdateClusterConfig other than logging"}
	}
	var spec model.EKSClusterSpec
	o.DecodeSpec(&spec)
	spec.LoggingTypes = enabledLogTypes(spec.LoggingTypes, req.Logging.ClusterLogging)
	if err := s.store.UpdateSpec(model.KindEKSCluster, name, spec); err != nil {
		return nil, err
	}
	return map[string]any{"update": doneUpdate("LoggingUpdate")}, nil
}

// Updates that are records complete at once; their ids are not kept.
func doneUpdate(updateType string) map[string]any {
	return map[string]any{
		"id":        uuid(),
		"status":    "Successful",
		"type":      updateType,
		"params":    []any{},
		"createdAt": float64(time.Now().Unix()),
		"errors":    []any{},
	}
}

func (s *service) describeUpdate(r *http.Request) (any, error) {
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	u := doneUpdate("")
	u["id"] = r.PathValue("id")
	// Node group and add-on updates take effect through the reconciler;
	// report them in progress until it has converged. Cluster updates are
	// records only.
	q := r.URL.Query()
	if ng := q.Get("nodegroupName"); ng != "" {
		o, err := s.store.Get(model.KindEKSNodegroup, model.NodegroupID(cluster, ng))
		if err != nil {
			return nil, notFound("node group found for name: " + ng)
		}
		u["status"] = updateStatus(o)
	} else if addon := q.Get("addonName"); addon != "" {
		o, err := s.store.Get(model.KindEKSAddon, cluster+"/"+addon)
		if err != nil {
			return nil, notFound("addon found for name: " + addon)
		}
		u["status"] = updateStatus(o)
	}
	return map[string]any{"update": u}, nil
}

// --- tags ---

// objectOfARN finds the object behind an EKS ARN.
func (s *service) objectOfARN(arn string) (*store.Object, error) {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 {
		return nil, invalid("invalid ARN " + arn)
	}
	res := strings.Split(parts[5], "/")
	switch {
	case res[0] == "cluster" && len(res) == 2:
		return s.store.Get(model.KindEKSCluster, res[1])
	case res[0] == "nodegroup" && len(res) >= 3:
		return s.store.Get(model.KindEKSNodegroup, res[1]+"/"+res[2])
	case res[0] == "addon" && len(res) >= 3:
		return s.store.Get(model.KindEKSAddon, res[1]+"/"+res[2])
	case res[0] == "podidentityassociation" && len(res) == 3:
		return s.store.Get(model.KindEKSPodIdentity, res[1]+"/"+res[2])
	case res[0] == "access-entry" && len(res) >= 3:
		entries, _ := s.store.ListChildren(model.KindEKSAccessEntry, res[1])
		for _, o := range entries {
			var spec model.EKSAccessEntrySpec
			o.DecodeSpec(&spec)
			if spec.ARN == arn {
				return o, nil
			}
		}
		return nil, notFound("access entry " + arn)
	}
	return nil, &apierr.NotImplementedError{Service: "eks", Operation: "tags on " + arn}
}

func (s *service) listTags(r *http.Request) (any, error) {
	o, err := s.objectOfARN(r.PathValue("arn"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"tags": nonNilMap(o.Tags)}, nil
}

func (s *service) tagResource(r *http.Request) (any, error) {
	o, err := s.objectOfARN(r.PathValue("arn"))
	if err != nil {
		return nil, err
	}
	var req struct {
		Tags map[string]string `json:"tags"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	for k, v := range req.Tags {
		if old, ok := o.Tags[k]; strings.HasPrefix(k, cottonTagPrefix) && (!ok || old != v) {
			return nil, cottonTagChange(k)
		}
		o.Tags[k] = v
	}
	return map[string]any{}, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

func (s *service) untagResource(r *http.Request) (any, error) {
	o, err := s.objectOfARN(r.PathValue("arn"))
	if err != nil {
		return nil, err
	}
	for _, k := range r.URL.Query()["tagKeys"] {
		if _, ok := o.Tags[k]; ok && strings.HasPrefix(k, cottonTagPrefix) {
			return nil, cottonTagChange(k)
		}
		delete(o.Tags, k)
	}
	return map[string]any{}, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

// cottonTagPrefix marks the tags that configure Cotton Cloud.
const cottonTagPrefix = "cotton.cloud/"

// cottonTagChange refuses a change to a Cotton Cloud tag: they are read
// when the resource is created.
func cottonTagChange(key string) error {
	return invalid("tag " + key + " configures Cotton Cloud and is read only at create: recreate the resource to change it")
}

// --- helpers ---

// present reports whether an optional JSON field has a value: null and an
// empty list do not.
func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null" && string(raw) != "[]"
}

func boolOr(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
