// Package elasticache serves ElastiCache (query protocol): subnet groups,
// and replication groups for Redis OSS and Valkey, realized by
// internal/databases as one Valkey container per group. Member clusters
// are derived from the group: every member is served by that container.
package elasticache

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/databases"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.QueryService {
	s := &service{id: id, store: st}
	return &aws.QueryService{
		Name:      "elasticache",
		Namespace: "http://elasticache.amazonaws.com/doc/2015-02-02/",
		Codes: aws.ErrorCodes{
			NotFound: "ReplicationGroupNotFoundFault", NotFoundStatus: http.StatusNotFound,
			AlreadyExists:    "ReplicationGroupAlreadyExists",
			InvalidParameter: "InvalidParameterValue",
		},
		Actions: map[string]aws.Action{
			"CreateCacheSubnetGroup":    s.createSubnetGroup,
			"DescribeCacheSubnetGroups": s.describeSubnetGroups,
			"ModifyCacheSubnetGroup":    s.modifySubnetGroup,
			"DeleteCacheSubnetGroup":    s.deleteSubnetGroup,
			"CreateReplicationGroup":    s.createReplicationGroup,
			"DescribeReplicationGroups": s.describeReplicationGroups,
			"ModifyReplicationGroup":    s.modifyReplicationGroup,
			"DeleteReplicationGroup":    s.deleteReplicationGroup,
			"DescribeCacheClusters":     s.describeCacheClusters,
			"ListTagsForResource":       s.listTags,
			"AddTagsToResource":         s.addTags,
			"RemoveTagsFromResource":    s.removeTags,
		},
	}
}

func fault(code string, status int, format string, args ...any) error {
	return &aws.Error{Code: code, Message: fmt.Sprintf(format, args...), Status: status}
}

func invalid(format string, args ...any) error {
	return fault("InvalidParameterValue", http.StatusBadRequest, format, args...)
}

func notImplemented(op string) error {
	return &apierr.NotImplementedError{Service: "elasticache", Operation: op}
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

type xmlTag struct {
	Key   string
	Value string
}

func tagList(m map[string]string) []xmlTag {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []xmlTag{}
	for _, k := range keys {
		out = append(out, xmlTag{k, m[k]})
	}
	return out
}

// --- subnet groups ---

type xmlSubnet struct {
	SubnetIdentifier       string
	SubnetAvailabilityZone struct{ Name string }
	SupportedNetworkTypes  []string `xml:"SupportedNetworkTypes>member"`
}

type xmlSubnetGroup struct {
	CacheSubnetGroupName        string
	CacheSubnetGroupDescription string
	VpcId                       string
	Subnets                     []xmlSubnet `xml:"Subnets>Subnet"`
	ARN                         string
	SupportedNetworkTypes       []string `xml:"SupportedNetworkTypes>member"`
}

func (s *service) subnetGroup(o *store.Object) xmlSubnetGroup {
	var spec model.SubnetGroupSpec
	o.DecodeSpec(&spec)
	g := xmlSubnetGroup{
		CacheSubnetGroupName:        o.ID,
		CacheSubnetGroupDescription: spec.Description,
		VpcId:                       spec.VPCID,
		ARN:                         spec.ARN,
		SupportedNetworkTypes:       []string{"ipv4"},
	}
	for _, id := range spec.SubnetIDs {
		sub := xmlSubnet{SubnetIdentifier: id, SupportedNetworkTypes: []string{"ipv4"}}
		if so, err := s.store.Get(model.KindSubnet, id); err == nil {
			var ss model.SubnetSpec
			so.DecodeSpec(&ss)
			sub.SubnetAvailabilityZone.Name = ss.AvailabilityZone
		}
		g.Subnets = append(g.Subnets, sub)
	}
	return g
}

func (s *service) subnetGroupSpec(p aws.Params, name string) (model.SubnetGroupSpec, error) {
	spec := model.SubnetGroupSpec{
		ARN:         s.id.ARN("elasticache", "subnetgroup:"+name),
		Description: p.String("CacheSubnetGroupDescription"),
		SubnetIDs:   p.Strings("SubnetIds"),
	}
	if len(spec.SubnetIDs) == 0 {
		return spec, invalid("SubnetIds is required")
	}
	for _, id := range spec.SubnetIDs {
		o, err := s.store.Get(model.KindSubnet, id)
		if err != nil {
			return spec, fault("InvalidSubnet", http.StatusBadRequest, "The subnet ID %s does not exist", id)
		}
		var sub model.SubnetSpec
		o.DecodeSpec(&sub)
		if spec.VPCID != "" && sub.VPCID != spec.VPCID {
			return spec, fault("InvalidSubnet", http.StatusBadRequest, "Subnets must all be in the same VPC.")
		}
		spec.VPCID = sub.VPCID
	}
	return spec, nil
}

func subnetGroupNotFound(name string) error {
	return fault("CacheSubnetGroupNotFoundFault", http.StatusBadRequest, "Cache subnet group %s not found.", name)
}

type subnetGroupResult struct {
	XMLName          xml.Name       `xml:"Result"`
	CacheSubnetGroup xmlSubnetGroup `xml:"CacheSubnetGroup"`
}

func (s *service) createSubnetGroup(ctx context.Context, p aws.Params) (any, error) {
	name, err := p.Required("CacheSubnetGroupName")
	if err != nil {
		return nil, err
	}
	name = strings.ToLower(name)
	spec, err := s.subnetGroupSpec(p, name)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Create(model.KindCacheSubnetGroup, name, "", spec, p.Tags("Tags")); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, fault("CacheSubnetGroupAlreadyExists", http.StatusBadRequest, "Cache subnet group %s already exists.", name)
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindCacheSubnetGroup, name)
	return subnetGroupResult{CacheSubnetGroup: s.subnetGroup(o)}, nil
}

type subnetGroupsResult struct {
	XMLName           xml.Name         `xml:"Result"`
	CacheSubnetGroups []xmlSubnetGroup `xml:"CacheSubnetGroups>CacheSubnetGroup"`
}

func (s *service) describeSubnetGroups(ctx context.Context, p aws.Params) (any, error) {
	var objs []*store.Object
	if name := p.String("CacheSubnetGroupName"); name != "" {
		o, err := s.store.Get(model.KindCacheSubnetGroup, strings.ToLower(name))
		if err != nil {
			return nil, subnetGroupNotFound(name)
		}
		objs = []*store.Object{o}
	} else {
		all, err := s.store.List(model.KindCacheSubnetGroup)
		if err != nil {
			return nil, err
		}
		objs = all
	}
	out := subnetGroupsResult{CacheSubnetGroups: []xmlSubnetGroup{}}
	for _, o := range objs {
		out.CacheSubnetGroups = append(out.CacheSubnetGroups, s.subnetGroup(o))
	}
	return out, nil
}

func (s *service) modifySubnetGroup(ctx context.Context, p aws.Params) (any, error) {
	name := strings.ToLower(p.String("CacheSubnetGroupName"))
	o, err := s.store.Get(model.KindCacheSubnetGroup, name)
	if err != nil {
		return nil, subnetGroupNotFound(name)
	}
	var spec model.SubnetGroupSpec
	o.DecodeSpec(&spec)
	if p.Has("SubnetIds") {
		next, err := s.subnetGroupSpec(p, name)
		if err != nil {
			return nil, err
		}
		if next.VPCID != spec.VPCID {
			return nil, notImplemented("ModifyCacheSubnetGroup to another VPC")
		}
		spec.SubnetIDs = next.SubnetIDs
	}
	if p.Has("CacheSubnetGroupDescription") {
		spec.Description = p.String("CacheSubnetGroupDescription")
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return subnetGroupResult{CacheSubnetGroup: s.subnetGroup(o)}, nil
}

func (s *service) deleteSubnetGroup(ctx context.Context, p aws.Params) (any, error) {
	name := strings.ToLower(p.String("CacheSubnetGroupName"))
	o, err := s.store.Get(model.KindCacheSubnetGroup, name)
	if err != nil {
		return nil, subnetGroupNotFound(name)
	}
	users, err := s.store.ListChildren(model.KindCacheReplicationGroup, o.ID)
	if err != nil {
		return nil, err
	}
	if len(users) > 0 {
		return nil, fault("CacheSubnetGroupInUse", http.StatusBadRequest, "Cache subnet group %s is currently in use by a cache cluster.", name)
	}
	return nil, s.store.Remove(o.Kind, o.ID)
}

// --- replication groups ---

func cacheStatus(o *store.Object) string {
	switch {
	case o.Deleting:
		return "deleting"
	case o.Phase == store.PhaseStopped:
		// ElastiCache cannot stop: report what Tofu expects.
		return "available"
	case o.ObservedGeneration == 0 && o.Phase != store.PhaseActive:
		return "creating"
	case o.Phase == store.PhaseFailed:
		return "create-failed"
	case o.Phase != store.PhaseActive || o.ObservedGeneration != o.Generation:
		return "modifying"
	default:
		return "available"
	}
}

func enabled(b bool) string {
	if b {
		return "enabled"
	}
	return "disabled"
}

// memberIDs are the cache clusters of a group: <group>-001 onwards.
func memberIDs(group string, n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s-%03d", group, i+1)
	}
	return ids
}

type xmlEndpoint struct {
	Address string
	Port    int
}

type xmlNodeGroupMember struct {
	CacheClusterId            string
	CacheNodeId               string
	ReadEndpoint              *xmlEndpoint
	PreferredAvailabilityZone string
	CurrentRole               string
}

type xmlNodeGroup struct {
	NodeGroupId      string
	Status           string
	PrimaryEndpoint  *xmlEndpoint
	ReaderEndpoint   *xmlEndpoint
	NodeGroupMembers []xmlNodeGroupMember `xml:"NodeGroupMembers>NodeGroupMember"`
}

type xmlReplicationGroup struct {
	ReplicationGroupId         string
	Description                string
	Status                     string
	PendingModifiedValues      struct{}
	MemberClusters             []string       `xml:"MemberClusters>ClusterId"`
	NodeGroups                 []xmlNodeGroup `xml:"NodeGroups>NodeGroup"`
	AutomaticFailover          string
	MultiAZ                    string
	SnapshotRetentionLimit     int
	SnapshotWindow             string
	ClusterEnabled             bool
	CacheNodeType              string
	AuthTokenEnabled           bool
	TransitEncryptionEnabled   bool
	AtRestEncryptionEnabled    bool
	ARN                        string
	LogDeliveryConfigurations  []struct{} `xml:"LogDeliveryConfigurations>LogDeliveryConfiguration"`
	ReplicationGroupCreateTime string
	DataTiering                string
	AutoMinorVersionUpgrade    bool
	NetworkType                string
	IpDiscovery                string
	ClusterMode                string
	Engine                     string
}

func (s *service) replicationGroup(o *store.Object) xmlReplicationGroup {
	var spec model.CacheReplicationGroupSpec
	o.DecodeSpec(&spec)
	var status model.DBStatus
	o.DecodeStatus(&status)
	members := memberIDs(o.ID, spec.NumCacheClusters)
	x := xmlReplicationGroup{
		ReplicationGroupId:         o.ID,
		Description:                spec.Description,
		Status:                     cacheStatus(o),
		MemberClusters:             members,
		AutomaticFailover:          enabled(spec.AutomaticFailover),
		MultiAZ:                    enabled(spec.MultiAZ),
		SnapshotRetentionLimit:     spec.SnapshotRetention,
		SnapshotWindow:             spec.SnapshotWindow,
		CacheNodeType:              spec.NodeType,
		AuthTokenEnabled:           spec.AuthToken != "",
		TransitEncryptionEnabled:   spec.TransitEncryption,
		AtRestEncryptionEnabled:    spec.AtRestEncryption,
		ARN:                        spec.ARN,
		LogDeliveryConfigurations:  []struct{}{},
		ReplicationGroupCreateTime: spec.CreatedAt,
		DataTiering:                "disabled",
		AutoMinorVersionUpgrade:    spec.AutoMinorVersionUpgrade,
		NetworkType:                "ipv4",
		IpDiscovery:                "ipv4",
		ClusterMode:                "disabled",
		Engine:                     spec.Engine,
	}
	ng := xmlNodeGroup{NodeGroupId: "0001", Status: x.Status}
	if status.Address != "" {
		ep := &xmlEndpoint{status.Address, spec.Port}
		ng.PrimaryEndpoint, ng.ReaderEndpoint = ep, ep
		for i, m := range members {
			role := "replica"
			if i == 0 {
				role = "primary"
			}
			ng.NodeGroupMembers = append(ng.NodeGroupMembers, xmlNodeGroupMember{
				CacheClusterId: m, CacheNodeId: "0001", ReadEndpoint: ep,
				PreferredAvailabilityZone: s.zone(spec, i), CurrentRole: role,
			})
		}
	}
	x.NodeGroups = []xmlNodeGroup{ng}
	return x
}

func (s *service) zone(spec model.CacheReplicationGroupSpec, i int) string {
	if i < len(spec.PreferredAZs) {
		return spec.PreferredAZs[i]
	}
	return s.id.Region + string(rune('a'+i%3))
}

func (s *service) getGroup(id string) (*store.Object, error) {
	o, err := s.store.Get(model.KindCacheReplicationGroup, strings.ToLower(id))
	if err != nil {
		return nil, fault("ReplicationGroupNotFoundFault", http.StatusNotFound, "Replication group %s not found.", id)
	}
	return o, nil
}

type replicationGroupResult struct {
	XMLName          xml.Name            `xml:"Result"`
	ReplicationGroup xmlReplicationGroup `xml:"ReplicationGroup"`
}

func (s *service) createReplicationGroup(ctx context.Context, p aws.Params) (any, error) {
	for _, n := range []string{"NumNodeGroups", "NodeGroupConfiguration", "GlobalReplicationGroupId", "SnapshotArns",
		"SnapshotName", "UserGroupIds", "LogDeliveryConfigurations", "DataTieringEnabled", "ServerlessCacheSnapshotName"} {
		if p.Has(n) && p.String(n) != "false" && !(n == "NumNodeGroups" && p.String(n) == "1") {
			return nil, notImplemented("CreateReplicationGroup with " + n)
		}
	}
	if p.String("ClusterMode") == "enabled" || p.String("ClusterMode") == "compatible" {
		return nil, notImplemented("CreateReplicationGroup with cluster mode")
	}
	id, err := p.Required("ReplicationGroupId")
	if err != nil {
		return nil, err
	}
	id = strings.ToLower(id)
	if !identifier.MatchString(id) || len(id) > 40 {
		return nil, invalid("Invalid replication group identifier: %s", id)
	}
	spec := model.CacheReplicationGroupSpec{
		ARN:                     s.id.ARN("elasticache", "replicationgroup:"+id),
		Description:             p.String("ReplicationGroupDescription"),
		Engine:                  strings.ToLower(p.String("Engine")),
		EngineVersion:           p.String("EngineVersion"),
		NodeType:                p.String("CacheNodeType"),
		NumCacheClusters:        p.Int("NumCacheClusters", 1),
		Port:                    p.Int("Port", 6379),
		SecurityGroupIDs:        p.Strings("SecurityGroupIds"),
		AutomaticFailover:       p.Bool("AutomaticFailoverEnabled", false),
		MultiAZ:                 p.Bool("MultiAZEnabled", false),
		AtRestEncryption:        p.Bool("AtRestEncryptionEnabled", false),
		TransitEncryption:       p.Bool("TransitEncryptionEnabled", false),
		AuthToken:               p.String("AuthToken"),
		SnapshotRetention:       p.Int("SnapshotRetentionLimit", 0),
		SnapshotWindow:          p.String("SnapshotWindow"),
		MaintenanceWindow:       p.String("PreferredMaintenanceWindow"),
		ParameterGroup:          p.String("CacheParameterGroupName"),
		AutoMinorVersionUpgrade: p.Bool("AutoMinorVersionUpgrade", true),
		PreferredAZs:            p.Strings("PreferredCacheClusterAZs"),
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if spec.Engine == "" {
		spec.Engine = "redis"
	}
	if spec.TransitEncryption {
		return nil, notImplemented("CreateReplicationGroup with TransitEncryptionEnabled")
	}
	if spec.EngineVersion == "" {
		spec.EngineVersion = databases.DefaultRedisVersion
		if spec.Engine == "valkey" {
			spec.EngineVersion = databases.DefaultValkeyVersion
		}
	}
	if _, err := databases.Valkey(spec.Engine, spec.EngineVersion, spec.AuthToken, spec.Port, 0, ""); err != nil {
		return nil, invalid("%s", err)
	}
	if spec.NodeType == "" {
		spec.NodeType = "cache.t4g.micro"
	}
	if _, err := model.DBClass(spec.NodeType); err != nil {
		return nil, invalid("%s", err)
	}
	if spec.NumCacheClusters < 1 || spec.NumCacheClusters > 6 {
		return nil, invalid("NumCacheClusters must be between 1 and 6")
	}
	if spec.AutomaticFailover && spec.NumCacheClusters < 2 {
		return nil, invalid("When automatic failover is enabled, NumCacheClusters must be at least 2.")
	}
	if spec.SnapshotWindow == "" {
		spec.SnapshotWindow = "05:00-06:00"
	}
	if spec.MaintenanceWindow == "" {
		spec.MaintenanceWindow = "sun:06:00-sun:07:00"
	}
	if spec.ParameterGroup == "" {
		spec.ParameterGroup = "default." + spec.Engine + majorMinor(spec.EngineVersion)
	}
	if spec.SecurityGroupIDs == nil {
		spec.SecurityGroupIDs = []string{}
	}
	group := strings.ToLower(p.String("CacheSubnetGroupName"))
	if group == "" {
		return nil, notImplemented("CreateReplicationGroup without CacheSubnetGroupName (the default VPC)")
	}
	g, err := s.store.Get(model.KindCacheSubnetGroup, group)
	if err != nil {
		return nil, subnetGroupNotFound(group)
	}
	var gs model.SubnetGroupSpec
	g.DecodeSpec(&gs)
	spec.SubnetGroup, spec.VPCID = g.ID, gs.VPCID
	if _, err := s.store.Create(model.KindCacheReplicationGroup, id, g.ID, spec, p.Tags("Tags")); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, fault("ReplicationGroupAlreadyExists", http.StatusBadRequest, "Replication group %s already exists.", id)
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindCacheReplicationGroup, id)
	return replicationGroupResult{ReplicationGroup: s.replicationGroup(o)}, nil
}

func majorMinor(version string) string {
	parts := strings.Split(version, ".")
	if len(parts) >= 2 && parts[0] != "6" {
		// default.redis7, default.valkey8: one family per major from 7 on.
		return parts[0]
	}
	if len(parts) >= 2 {
		return parts[0] + ".x"
	}
	return version
}

type replicationGroupsResult struct {
	XMLName           xml.Name              `xml:"Result"`
	ReplicationGroups []xmlReplicationGroup `xml:"ReplicationGroups>ReplicationGroup"`
}

func (s *service) describeReplicationGroups(ctx context.Context, p aws.Params) (any, error) {
	var objs []*store.Object
	if id := p.String("ReplicationGroupId"); id != "" {
		o, err := s.getGroup(id)
		if err != nil {
			return nil, err
		}
		objs = []*store.Object{o}
	} else {
		all, err := s.store.List(model.KindCacheReplicationGroup)
		if err != nil {
			return nil, err
		}
		objs = all
	}
	out := replicationGroupsResult{ReplicationGroups: []xmlReplicationGroup{}}
	for _, o := range objs {
		out.ReplicationGroups = append(out.ReplicationGroups, s.replicationGroup(o))
	}
	return out, nil
}

func (s *service) modifyReplicationGroup(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getGroup(p.String("ReplicationGroupId"))
	if err != nil {
		return nil, err
	}
	for _, n := range []string{"EngineVersion", "CacheNodeType", "AuthToken", "AuthTokenUpdateStrategy", "TransitEncryptionEnabled",
		"PrimaryClusterId", "Engine", "ClusterMode", "UserGroupIdsToAdd", "LogDeliveryConfigurations"} {
		if p.Has(n) && p.String(n) != "false" {
			return nil, notImplemented("ModifyReplicationGroup of " + n)
		}
	}
	var spec model.CacheReplicationGroupSpec
	o.DecodeSpec(&spec)
	if p.Has("ReplicationGroupDescription") {
		spec.Description = p.String("ReplicationGroupDescription")
	}
	if p.Has("SnapshotRetentionLimit") {
		spec.SnapshotRetention = p.Int("SnapshotRetentionLimit", spec.SnapshotRetention)
	}
	if p.Has("SnapshotWindow") {
		spec.SnapshotWindow = p.String("SnapshotWindow")
	}
	if p.Has("PreferredMaintenanceWindow") {
		spec.MaintenanceWindow = p.String("PreferredMaintenanceWindow")
	}
	if p.Has("CacheParameterGroupName") {
		spec.ParameterGroup = p.String("CacheParameterGroupName")
	}
	if p.Has("AutomaticFailoverEnabled") {
		spec.AutomaticFailover = p.Bool("AutomaticFailoverEnabled", spec.AutomaticFailover)
	}
	if p.Has("MultiAZEnabled") {
		spec.MultiAZ = p.Bool("MultiAZEnabled", spec.MultiAZ)
	}
	if p.Has("AutoMinorVersionUpgrade") {
		spec.AutoMinorVersionUpgrade = p.Bool("AutoMinorVersionUpgrade", spec.AutoMinorVersionUpgrade)
	}
	if p.Has("SecurityGroupIds") {
		spec.SecurityGroupIDs = p.Strings("SecurityGroupIds")
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return replicationGroupResult{ReplicationGroup: s.replicationGroup(o)}, nil
}

func (s *service) deleteReplicationGroup(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getGroup(p.String("ReplicationGroupId"))
	if err != nil {
		return nil, err
	}
	if p.Has("FinalSnapshotIdentifier") {
		return nil, notImplemented("DeleteReplicationGroup with a final snapshot")
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return replicationGroupResult{ReplicationGroup: s.replicationGroup(o)}, nil
}

// --- cache clusters: the members of replication groups ---

type xmlSecurityGroupMembership struct {
	SecurityGroupId string
	Status          string
}

type xmlCacheNode struct {
	CacheNodeId              string
	CacheNodeStatus          string
	CacheNodeCreateTime      string
	Endpoint                 *xmlEndpoint
	ParameterGroupStatus     string
	CustomerAvailabilityZone string
}

type xmlCacheCluster struct {
	CacheClusterId             string
	ConfigurationEndpoint      *xmlEndpoint
	ClientDownloadLandingPage  string
	CacheNodeType              string
	Engine                     string
	EngineVersion              string
	CacheClusterStatus         string
	NumCacheNodes              int
	PreferredAvailabilityZone  string
	CacheClusterCreateTime     string
	PreferredMaintenanceWindow string
	PendingModifiedValues      struct{}
	CacheSecurityGroups        []struct{} `xml:"CacheSecurityGroups>CacheSecurityGroup"`
	CacheParameterGroup        struct {
		CacheParameterGroupName string
		ParameterApplyStatus    string
	}
	CacheSubnetGroupName               string
	CacheNodes                         []xmlCacheNode `xml:"CacheNodes>CacheNode"`
	AutoMinorVersionUpgrade            bool
	SecurityGroups                     []xmlSecurityGroupMembership `xml:"SecurityGroups>member"`
	ReplicationGroupId                 string
	SnapshotRetentionLimit             int
	SnapshotWindow                     string
	AuthTokenEnabled                   bool
	TransitEncryptionEnabled           bool
	AtRestEncryptionEnabled            bool
	ARN                                string
	ReplicationGroupLogDeliveryEnabled bool
	NetworkType                        string
	IpDiscovery                        string
}

type cacheClustersResult struct {
	XMLName       xml.Name          `xml:"Result"`
	CacheClusters []xmlCacheCluster `xml:"CacheClusters>CacheCluster"`
}

func (s *service) describeCacheClusters(ctx context.Context, p aws.Params) (any, error) {
	want := strings.ToLower(p.String("CacheClusterId"))
	groups, err := s.store.List(model.KindCacheReplicationGroup)
	if err != nil {
		return nil, err
	}
	out := cacheClustersResult{CacheClusters: []xmlCacheCluster{}}
	for _, o := range groups {
		var spec model.CacheReplicationGroupSpec
		o.DecodeSpec(&spec)
		var status model.DBStatus
		o.DecodeStatus(&status)
		for i, id := range memberIDs(o.ID, spec.NumCacheClusters) {
			if want != "" && want != id {
				continue
			}
			c := xmlCacheCluster{
				CacheClusterId:             id,
				CacheNodeType:              spec.NodeType,
				Engine:                     spec.Engine,
				EngineVersion:              spec.EngineVersion,
				CacheClusterStatus:         cacheStatus(o),
				NumCacheNodes:              1,
				PreferredAvailabilityZone:  s.zone(spec, i),
				CacheClusterCreateTime:     spec.CreatedAt,
				PreferredMaintenanceWindow: spec.MaintenanceWindow,
				CacheSecurityGroups:        []struct{}{},
				CacheSubnetGroupName:       spec.SubnetGroup,
				AutoMinorVersionUpgrade:    spec.AutoMinorVersionUpgrade,
				ReplicationGroupId:         o.ID,
				SnapshotRetentionLimit:     spec.SnapshotRetention,
				SnapshotWindow:             spec.SnapshotWindow,
				AuthTokenEnabled:           spec.AuthToken != "",
				TransitEncryptionEnabled:   spec.TransitEncryption,
				AtRestEncryptionEnabled:    spec.AtRestEncryption,
				ARN:                        s.id.ARN("elasticache", "cluster:"+id),
				NetworkType:                "ipv4",
				IpDiscovery:                "ipv4",
			}
			c.CacheParameterGroup.CacheParameterGroupName = spec.ParameterGroup
			c.CacheParameterGroup.ParameterApplyStatus = "in-sync"
			for _, sg := range spec.SecurityGroupIDs {
				c.SecurityGroups = append(c.SecurityGroups, xmlSecurityGroupMembership{sg, "active"})
			}
			if p.Bool("ShowCacheNodeInfo", false) {
				node := xmlCacheNode{CacheNodeId: "0001", CacheNodeStatus: "available", CacheNodeCreateTime: spec.CreatedAt,
					ParameterGroupStatus: "in-sync", CustomerAvailabilityZone: c.PreferredAvailabilityZone}
				if status.Address != "" {
					node.Endpoint = &xmlEndpoint{status.Address, spec.Port}
				}
				c.CacheNodes = []xmlCacheNode{node}
			}
			out.CacheClusters = append(out.CacheClusters, c)
		}
	}
	if want != "" && len(out.CacheClusters) == 0 {
		return nil, fault("CacheClusterNotFound", http.StatusNotFound, "CacheCluster %s not found.", want)
	}
	return out, nil
}

// --- tags ---

func (s *service) objectOfARN(arn string) (*store.Object, error) {
	parts := strings.SplitN(arn, ":", 7)
	if len(parts) != 7 || parts[2] != "elasticache" {
		return nil, fault("InvalidARN", http.StatusBadRequest, "Invalid ARN: %s", arn)
	}
	switch parts[5] {
	case "replicationgroup":
		return s.getGroup(parts[6])
	case "subnetgroup":
		o, err := s.store.Get(model.KindCacheSubnetGroup, parts[6])
		if err != nil {
			return nil, subnetGroupNotFound(parts[6])
		}
		return o, nil
	case "cluster":
		// Members carry their group's tags.
		group := parts[6]
		if i := strings.LastIndex(group, "-"); i > 0 {
			group = group[:i]
		}
		return s.getGroup(group)
	}
	return nil, notImplemented("tags on " + parts[5] + " resources")
}

type tagListResult struct {
	XMLName xml.Name `xml:"Result"`
	TagList []xmlTag `xml:"TagList>Tag"`
}

func (s *service) listTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	return tagListResult{TagList: tagList(o.Tags)}, nil
}

func (s *service) addTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	if o.Tags == nil {
		o.Tags = map[string]string{}
	}
	for k, v := range p.Tags("Tags") {
		o.Tags[k] = v
	}
	if err := s.store.SetTags(o.Kind, o.ID, o.Tags); err != nil {
		return nil, err
	}
	return tagListResult{TagList: tagList(o.Tags)}, nil
}

func (s *service) removeTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	for _, k := range p.Strings("TagKeys") {
		delete(o.Tags, k)
	}
	if err := s.store.SetTags(o.Kind, o.ID, o.Tags); err != nil {
		return nil, err
	}
	return tagListResult{TagList: tagList(o.Tags)}, nil
}
