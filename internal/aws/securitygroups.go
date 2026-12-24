package aws

import (
	"errors"
	"fmt"
	"hash/crc32"
	"slices"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// What the services that attach security groups (EKS, RDS, ElastiCache)
// share. Groups filter no traffic, but a database's are checked, reported
// and held as on AWS, so what is applied here can work there.

// CheckSecurityGroups checks that every group exists in the VPC.
func CheckSecurityGroups(st *store.Store, vpcID string, ids []string) error {
	for _, id := range ids {
		if id == model.DefaultSecurityGroupID(vpcID) {
			continue
		}
		o, err := st.Get(model.KindSecurityGroup, id)
		if err != nil {
			return Invalid("Invalid security group , groupId= %s, groupName= .", id)
		}
		var g model.SecurityGroupSpec
		o.DecodeSpec(&g)
		if g.VPCID != vpcID {
			return Invalid("security group %s is in %s, not in %s", id, g.VPCID, vpcID)
		}
	}
	return nil
}

// SecurityGroupsOr are a resource's groups: those it names, or its VPC's
// default one, as AWS gives it.
func SecurityGroupsOr(vpcID string, ids []string) []string {
	if len(ids) > 0 || vpcID == "" {
		return ids
	}
	return []string{model.DefaultSecurityGroupID(vpcID)}
}

// SecurityGroupUser names a resource the group is attached to, "" if none
// is.
func SecurityGroupUser(st *store.Store, id string) (string, error) {
	groups := map[string]func(o *store.Object) []string{
		model.KindDBInstance: func(o *store.Object) []string {
			var s model.DBInstanceSpec
			o.DecodeSpec(&s)
			return s.SecurityGroupIDs
		},
		model.KindDBCluster: func(o *store.Object) []string {
			var s model.DBClusterSpec
			o.DecodeSpec(&s)
			return s.SecurityGroupIDs
		},
		model.KindCacheReplicationGroup: func(o *store.Object) []string {
			var s model.CacheReplicationGroupSpec
			o.DecodeSpec(&s)
			return s.SecurityGroupIDs
		},
		model.KindEKSCluster: func(o *store.Object) []string {
			var s model.EKSClusterSpec
			o.DecodeSpec(&s)
			return append(s.SecurityGroupIDs, s.ClusterSecurityGroupID)
		},
	}
	for kind, of := range groups {
		objs, err := st.List(kind)
		if err != nil {
			return "", err
		}
		for _, o := range objs {
			if slices.Contains(of(o), id) {
				return o.ID, nil
			}
		}
	}
	return "", nil
}

// EnsureClusterSecurityGroup creates the group EKS makes with a cluster and
// attaches to its control plane and to the nodes of its managed node
// groups: all traffic between them, and all egress.
func EnsureClusterSecurityGroup(st *store.Store, cluster string, spec model.EKSClusterSpec) error {
	id := spec.ClusterSecurityGroupID
	name := fmt.Sprintf("eks-cluster-sg-%s-%d", cluster, crc32.ChecksumIEEE([]byte(id)))
	o, err := st.Create(model.KindSecurityGroup, id, spec.VPCID, model.SecurityGroupSpec{
		Name: name, VPCID: spec.VPCID,
		Description: "EKS created security group applied to ENI that is attached to EKS Control Plane master nodes, as well as any managed workloads.",
		Rules: []model.SecurityGroupRule{
			{ID: NewID("sgr"), Protocol: "-1", FromPort: -1, ToPort: -1, GroupID: id},
			{ID: NewID("sgr"), Egress: true, Protocol: "-1", FromPort: -1, ToPort: -1, CidrIPv4: "0.0.0.0/0"},
		},
	}, map[string]string{"Name": name, "aws:eks:cluster-name": cluster, "kubernetes.io/cluster/" + cluster: "owned"})
	var exists *apierr.AlreadyExistsError
	if errors.As(err, &exists) {
		return nil
	}
	if err != nil {
		return err
	}
	return st.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
}

// RemoveClusterSecurityGroup removes a deleted cluster's group, unless a
// rule of another group still names it: AWS leaves it behind then.
func RemoveClusterSecurityGroup(st *store.Store, id string) error {
	if _, err := st.Get(model.KindSecurityGroup, id); err != nil {
		return nil
	}
	objs, err := st.List(model.KindSecurityGroup)
	if err != nil {
		return err
	}
	for _, o := range objs {
		var g model.SecurityGroupSpec
		o.DecodeSpec(&g)
		if o.ID != id && slices.ContainsFunc(g.Rules, func(r model.SecurityGroupRule) bool { return r.GroupID == id }) {
			return nil
		}
	}
	return st.Remove(model.KindSecurityGroup, id)
}
