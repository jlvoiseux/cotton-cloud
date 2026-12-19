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
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

var codes = aws.ErrorCodes{
	NotFound: "ResourceNotFoundException", NotFoundStatus: http.StatusNotFound,
	AlreadyExists:    "ResourceInUseException",
	InvalidParameter: "InvalidParameterException",
}

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.RestService {
	s := &service{id: id, store: st}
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
	BootstrapSelfManagedAddons *bool `json:"bootstrapSelfManagedAddons"`
	UpgradePolicy              *struct {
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
	case len(req.EncryptionConfig) > 0 && string(req.EncryptionConfig) != "null" && string(req.EncryptionConfig) != "[]":
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with encryptionConfig"}
	case len(req.OutpostConfig) > 0 && string(req.OutpostConfig) != "null":
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with outpostConfig"}
	case len(req.RemoteNetworkConfig) > 0 && string(req.RemoteNetworkConfig) != "null":
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with remoteNetworkConfig"}
	case req.ComputeConfig != nil && req.ComputeConfig.Enabled != nil && *req.ComputeConfig.Enabled:
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with EKS Auto Mode"}
	case req.KubernetesNetworkConfig != nil && req.KubernetesNetworkConfig.IPFamily == "ipv6":
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with IPv6"}
	}
	if req.Name == "" || req.RoleARN == "" {
		return nil, invalid("name and roleArn are required")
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
		BootstrapAddons:        boolOr(req.BootstrapSelfManagedAddons, true),
		UpgradeSupportType:     "EXTENDED",
		OIDCIssuer:             fmt.Sprintf("https://oidc.eks.%s.amazonaws.com/id/%s", s.id.Region, randomHex(16)),
		CreatedAt:              float64(time.Now().Unix()),
	}
	if len(spec.PublicAccessCIDRs) == 0 {
		spec.PublicAccessCIDRs = []string{"0.0.0.0/0"}
	}
	if n := req.KubernetesNetworkConfig; n != nil {
		if n.ElasticLB != nil && n.ElasticLB.Enabled {
			return nil, &apierr.NotImplementedError{Service: "eks", Operation: "CreateCluster with elasticLoadBalancing"}
		}
		spec.ServiceIPv4CIDR = n.ServiceIPv4CIDR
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
	if err := s.clusterOptions(&spec, req.Tags); err != nil {
		return nil, err
	}
	if _, err := s.store.Create(model.KindEKSCluster, req.Name, "", spec, req.Tags); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, inUse("Cluster already exists with name: " + req.Name)
		}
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
		return "", invalid("Subnets specified must be in at least two different AZs")
	}
	vpcID := ""
	zones := map[string]bool{}
	for _, id := range ids {
		o, err := s.store.Get(model.KindSubnet, id)
		if err != nil {
			return "", invalid("The subnet ID '" + id + "' does not exist")
		}
		var sub model.SubnetSpec
		o.DecodeSpec(&sub)
		if vpcID != "" && sub.VPCID != vpcID {
			return "", invalid("Subnets must all belong to the same VPC")
		}
		vpcID = sub.VPCID
		zones[sub.AvailabilityZone] = true
	}
	if len(zones) < 2 {
		return "", invalid("Subnets specified must be in at least two different AZs")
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

// eksStatus maps the store phase to the EKS cluster status.
func eksStatus(o *store.Object) string {
	switch {
	case o.Deleting:
		return "DELETING"
	case o.Phase == store.PhaseActive, o.Phase == store.PhaseStopped:
		// EKS has no stopped state: a stopped environment is Cotton
		// Cloud's, and Tofu must see nothing to change.
		return "ACTIVE"
	case o.Phase == store.PhaseFailed:
		// Converged once, broken now (a node container gone): AWS would
		// show the cluster as active while it repairs.
		return "ACTIVE"
	case o.ObservedGeneration > 0:
		return "UPDATING"
	default:
		return "CREATING"
	}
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
	serviceCIDR := spec.ServiceIPv4CIDR
	if serviceCIDR == "" {
		serviceCIDR = "10.43.0.0/16" // k3s's default
	}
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
		"status":          eksStatus(o),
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
	o, _ = s.store.Get(model.KindEKSCluster, name)
	return map[string]any{"cluster": s.cluster(o)}, nil
}

// update-config applies changes that are records only (logging, endpoint
// access) and reports them done at once.
func (s *service) updateClusterConfig(r *http.Request) (any, error) {
	name := r.PathValue("name")
	o, err := s.getCluster(name)
	if err != nil {
		return nil, err
	}
	var req struct {
		ResourcesVpcConfig *vpcConfig `json:"resourcesVpcConfig"`
		Logging            *struct {
			ClusterLogging []logSetup `json:"clusterLogging"`
		} `json:"logging"`
		AccessConfig *struct {
			AuthenticationMode string `json:"authenticationMode"`
		} `json:"accessConfig"`
		UpgradePolicy *struct {
			SupportType string `json:"supportType"`
		} `json:"upgradePolicy"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	var spec model.EKSClusterSpec
	o.DecodeSpec(&spec)
	updateType := ""
	switch {
	case req.Logging != nil:
		spec.LoggingTypes = enabledLogTypes(spec.LoggingTypes, req.Logging.ClusterLogging)
		updateType = "LoggingUpdate"
	case req.ResourcesVpcConfig != nil:
		v := req.ResourcesVpcConfig
		if len(v.SubnetIDs) > 0 || len(v.SecurityGroupIDs) > 0 {
			return nil, &apierr.NotImplementedError{Service: "eks", Operation: "UpdateClusterConfig of subnets or security groups"}
		}
		spec.EndpointPublicAccess = boolOr(v.EndpointPublicAccess, spec.EndpointPublicAccess)
		spec.EndpointPrivateAccess = boolOr(v.EndpointPrivateAccess, spec.EndpointPrivateAccess)
		if len(v.PublicAccessCIDRs) > 0 {
			spec.PublicAccessCIDRs = v.PublicAccessCIDRs
		}
		updateType = "EndpointAccessUpdate"
	case req.AccessConfig != nil:
		spec.AuthenticationMode = req.AccessConfig.AuthenticationMode
		updateType = "AccessConfigUpdate"
	case req.UpgradePolicy != nil:
		spec.UpgradeSupportType = req.UpgradePolicy.SupportType
		updateType = "UpgradePolicyUpdate"
	default:
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "UpdateClusterConfig"}
	}
	if err := s.store.UpdateSpec(model.KindEKSCluster, name, spec); err != nil {
		return nil, err
	}
	return map[string]any{"update": doneUpdate(updateType)}, nil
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
	// Node group updates take effect through the reconciler; report them in
	// progress until it has converged. Cluster updates are records only.
	if ng := r.URL.Query().Get("nodegroupName"); ng != "" {
		o, err := s.store.Get(model.KindEKSNodegroup, model.NodegroupID(cluster, ng))
		if err != nil {
			return nil, notFound("node group found for name: " + ng)
		}
		u["status"] = nodegroupUpdateStatus(o)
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
		delete(o.Tags, k)
	}
	return map[string]any{}, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

// --- helpers ---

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
