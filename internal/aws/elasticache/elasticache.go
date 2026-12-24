// Package elasticache serves ElastiCache (query protocol): subnet groups,
// and replication groups for Redis OSS and Valkey, realized by
// internal/databases as one Valkey container per group. Member clusters
// are derived from the group: every member is served by that container.
package elasticache

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/databases"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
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

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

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
		sub.SubnetAvailabilityZone.Name = aws.SubnetZone(s.store, id)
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
		return spec, aws.Invalid("SubnetIds is required")
	}
	vpc, _, err := aws.SubnetGroupVPC(s.store, spec.SubnetIDs)
	spec.VPCID = vpc
	return spec, err
}

func subnetGroupNotFound(name string) error {
	return aws.Fault("CacheSubnetGroupNotFoundFault", http.StatusBadRequest, "no cache subnet group %s", name)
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
	o, err := s.store.Create(model.KindCacheSubnetGroup, name, "", spec, p.Tags("Tags"))
	if err != nil {
		if apierr.IsAlreadyExists(err) {
			return nil, aws.Fault("CacheSubnetGroupAlreadyExists", http.StatusBadRequest, "cache subnet group %s exists already", name)
		}
		return nil, err
	}
	return subnetGroupResult{CacheSubnetGroup: s.subnetGroup(o)}, nil
}

type subnetGroupsResult struct {
	XMLName           xml.Name         `xml:"Result"`
	CacheSubnetGroups []xmlSubnetGroup `xml:"CacheSubnetGroups>CacheSubnetGroup"`
}

func (s *service) describeSubnetGroups(ctx context.Context, p aws.Params) (any, error) {
	objs, err := aws.GetOrList(s.store, model.KindCacheSubnetGroup, p.String("CacheSubnetGroupName"), subnetGroupNotFound)
	if err != nil {
		return nil, err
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
			return nil, aws.NotImplemented("elasticache", "ModifyCacheSubnetGroup to another VPC")
		}
		spec.SubnetIDs = next.SubnetIDs
	}
	if p.Has("CacheSubnetGroupDescription") {
		spec.Description = p.String("CacheSubnetGroupDescription")
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o = s.store.Refresh(o)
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
		return nil, aws.Fault("CacheSubnetGroupInUse", http.StatusBadRequest, "Cache subnet group %s is currently in use by a cache cluster.", name)
	}
	return nil, s.store.Remove(o.Kind, o.ID)
}

// --- replication groups ---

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
		Status:                     aws.DatabaseStatus(o, "create-failed"),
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

func groupNotFound(id string) error {
	return aws.Fault("ReplicationGroupNotFoundFault", http.StatusNotFound, "no replication group %s", id)
}

func (s *service) getGroup(id string) (*store.Object, error) {
	o, err := s.store.Get(model.KindCacheReplicationGroup, strings.ToLower(id))
	if err != nil {
		return nil, groupNotFound(id)
	}
	return o, nil
}

type replicationGroupResult struct {
	XMLName          xml.Name            `xml:"Result"`
	ReplicationGroup xmlReplicationGroup `xml:"ReplicationGroup"`
}

func (s *service) createReplicationGroup(ctx context.Context, p aws.Params) (any, error) {
	if p.String("NumNodeGroups") != "1" {
		if err := p.Unsupported("elasticache", "CreateReplicationGroup", "NumNodeGroups"); err != nil {
			return nil, err
		}
	}
	if err := p.Unsupported("elasticache", "CreateReplicationGroup", "NodeGroupConfiguration", "GlobalReplicationGroupId", "SnapshotArns",
		"SnapshotName", "UserGroupIds", "LogDeliveryConfigurations", "DataTieringEnabled", "ServerlessCacheSnapshotName"); err != nil {
		return nil, err
	}
	if p.String("ClusterMode") == "enabled" || p.String("ClusterMode") == "compatible" {
		return nil, aws.NotImplemented("elasticache", "CreateReplicationGroup with cluster mode")
	}
	id, err := p.Required("ReplicationGroupId")
	if err != nil {
		return nil, err
	}
	id = strings.ToLower(id)
	if !identifier.MatchString(id) || len(id) > 40 {
		return nil, aws.Invalid("bad replication group identifier: %s", id)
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
		return nil, aws.NotImplemented("elasticache", "CreateReplicationGroup with TransitEncryptionEnabled")
	}
	if spec.EngineVersion == "" {
		spec.EngineVersion = databases.DefaultRedisVersion
		if spec.Engine == "valkey" {
			spec.EngineVersion = databases.DefaultValkeyVersion
		}
	}
	tags := p.Tags("Tags")
	if _, err := databases.Valkey(spec.Engine, spec.EngineVersion, spec.AuthToken, spec.Port, 0, tags[model.TagMaxMemoryPolicy]); err != nil {
		return nil, aws.Invalid("%s", err)
	}
	if err := model.CheckMemoryTag(tags); err != nil {
		return nil, aws.Invalid("%s", err)
	}
	if spec.NodeType == "" {
		spec.NodeType = "cache.t4g.micro"
	}
	if _, err := model.DBClass(spec.NodeType); err != nil {
		return nil, aws.Invalid("%s", err)
	}
	if spec.NumCacheClusters < 1 || spec.NumCacheClusters > 6 {
		return nil, aws.Invalid("NumCacheClusters must be between 1 and 6")
	}
	if spec.AutomaticFailover && spec.NumCacheClusters < 2 {
		return nil, aws.Invalid("automatic failover needs NumCacheClusters of 2 or more")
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
		return nil, aws.NotImplemented("elasticache", "CreateReplicationGroup without CacheSubnetGroupName (the default VPC)")
	}
	g, err := s.store.Get(model.KindCacheSubnetGroup, group)
	if err != nil {
		return nil, subnetGroupNotFound(group)
	}
	var gs model.SubnetGroupSpec
	g.DecodeSpec(&gs)
	spec.SubnetGroup, spec.VPCID = g.ID, gs.VPCID
	if err := aws.CheckSecurityGroups(s.store, spec.VPCID, spec.SecurityGroupIDs); err != nil {
		return nil, err
	}
	o, err := s.store.Create(model.KindCacheReplicationGroup, id, g.ID, spec, tags)
	if err != nil {
		if apierr.IsAlreadyExists(err) {
			return nil, aws.Fault("ReplicationGroupAlreadyExists", http.StatusBadRequest, "replication group %s exists already", id)
		}
		return nil, err
	}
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
	objs, err := aws.GetOrList(s.store, model.KindCacheReplicationGroup, p.String("ReplicationGroupId"), groupNotFound)
	if err != nil {
		return nil, err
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
	if err := p.Unsupported("elasticache", "ModifyReplicationGroup", "EngineVersion", "CacheNodeType", "AuthToken", "AuthTokenUpdateStrategy",
		"TransitEncryptionEnabled", "PrimaryClusterId", "Engine", "ClusterMode", "UserGroupIdsToAdd", "LogDeliveryConfigurations"); err != nil {
		return nil, err
	}
	var spec model.CacheReplicationGroupSpec
	o.DecodeSpec(&spec)
	p.SetString("ReplicationGroupDescription", &spec.Description)
	p.SetInt("SnapshotRetentionLimit", &spec.SnapshotRetention)
	p.SetString("SnapshotWindow", &spec.SnapshotWindow)
	p.SetString("PreferredMaintenanceWindow", &spec.MaintenanceWindow)
	p.SetString("CacheParameterGroupName", &spec.ParameterGroup)
	p.SetBool("AutomaticFailoverEnabled", &spec.AutomaticFailover)
	p.SetBool("MultiAZEnabled", &spec.MultiAZ)
	p.SetBool("AutoMinorVersionUpgrade", &spec.AutoMinorVersionUpgrade)
	if p.Has("SecurityGroupIds") {
		spec.SecurityGroupIDs = p.Strings("SecurityGroupIds")
		if err := aws.CheckSecurityGroups(s.store, spec.VPCID, spec.SecurityGroupIDs); err != nil {
			return nil, err
		}
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o = s.store.Refresh(o)
	return replicationGroupResult{ReplicationGroup: s.replicationGroup(o)}, nil
}

func (s *service) deleteReplicationGroup(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.getGroup(p.String("ReplicationGroupId"))
	if err != nil {
		return nil, err
	}
	if p.Has("FinalSnapshotIdentifier") {
		return nil, aws.NotImplemented("elasticache", "DeleteReplicationGroup with a final snapshot")
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	o = s.store.Refresh(o)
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
				CacheClusterStatus:         aws.DatabaseStatus(o, "create-failed"),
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
			for _, sg := range aws.SecurityGroupsOr(spec.VPCID, spec.SecurityGroupIDs) {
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
		return nil, aws.Fault("CacheClusterNotFound", http.StatusNotFound, "no cache cluster %s", want)
	}
	return out, nil
}

// --- tags ---

func (s *service) objectOfARN(arn string) (*store.Object, error) {
	parts := strings.SplitN(arn, ":", 7)
	if len(parts) != 7 || parts[2] != "elasticache" {
		return nil, aws.Fault("InvalidARN", http.StatusBadRequest, "Invalid ARN: %s", arn)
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
	return nil, aws.NotImplemented("elasticache", "tags on "+parts[5]+" resources")
}

type tagListResult struct {
	XMLName xml.Name  `xml:"Result"`
	TagList []aws.Tag `xml:"TagList>Tag"`
}

func (s *service) listTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	return tagListResult{TagList: aws.SortedTags(o.Tags)}, nil
}

func (s *service) addTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	tags, err := s.store.UpdateTags(o.Kind, o.ID, p.Tags("Tags"), nil)
	if err != nil {
		return nil, err
	}
	return tagListResult{TagList: aws.SortedTags(tags)}, nil
}

func (s *service) removeTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	tags, err := s.store.UpdateTags(o.Kind, o.ID, nil, p.Strings("TagKeys"))
	if err != nil {
		return nil, err
	}
	return tagListResult{TagList: aws.SortedTags(tags)}, nil
}
