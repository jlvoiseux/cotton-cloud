// Package rds serves the RDS API (query protocol) for RDS for PostgreSQL
// and for DocumentDB, which shares it (DocumentDB clients sign as "rds").
// Instances and clusters are realized by internal/databases; this package
// records desired state and reports actual state.
package rds

import (
	"context"
	"encoding/xml"
	"net/http"
	"regexp"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

const namespace = "http://rds.amazonaws.com/doc/2014-10-31/"

type service struct {
	id    aws.Identity
	store *store.Store
}

func New(id aws.Identity, st *store.Store) *aws.QueryService {
	s := &service{id: id, store: st}
	return &aws.QueryService{
		Name:      "rds",
		Namespace: namespace,
		Codes: aws.ErrorCodes{
			NotFound: "DBInstanceNotFound", NotFoundStatus: http.StatusNotFound,
			AlreadyExists:    "DBInstanceAlreadyExists",
			InvalidParameter: "InvalidParameterValue",
		},
		Actions: map[string]aws.Action{
			"CreateDBSubnetGroup":    s.createSubnetGroup,
			"DescribeDBSubnetGroups": s.describeSubnetGroups,
			"ModifyDBSubnetGroup":    s.modifySubnetGroup,
			"DeleteDBSubnetGroup":    s.deleteSubnetGroup,
			"CreateDBInstance":       s.createInstance,
			"DescribeDBInstances":    s.describeInstances,
			"ModifyDBInstance":       s.modifyInstance,
			"DeleteDBInstance":       s.deleteInstance,
			"CreateDBCluster":        s.createCluster,
			"DescribeDBClusters":     s.describeClusters,
			"ModifyDBCluster":        s.modifyCluster,
			"DeleteDBCluster":        s.deleteCluster,
			"DescribeGlobalClusters": s.describeGlobalClusters,
			"ListTagsForResource":    s.listTags,
			"AddTagsToResource":      s.addTags,
			"RemoveTagsFromResource": s.removeTags,

			"CreateDBSnapshot":                s.createDBSnapshot,
			"DescribeDBSnapshots":             s.describeDBSnapshots,
			"DeleteDBSnapshot":                s.deleteSnapshot(model.KindDBSnapshot),
			"RestoreDBInstanceFromDBSnapshot": s.restoreDBInstanceFromDBSnapshot,
			"CreateDBClusterSnapshot":         s.createDBClusterSnapshot,
			"DescribeDBClusterSnapshots":      s.describeDBClusterSnapshots,
			"DeleteDBClusterSnapshot":         s.deleteSnapshot(model.KindDBClusterSnapshot),
			"RestoreDBClusterFromSnapshot":    s.restoreDBClusterFromSnapshot,
		},
	}
}

var identifier = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*(-[a-zA-Z0-9]+)*$`)

// --- XML shapes ---

type xmlSGMembership struct {
	VpcSecurityGroupId string
	Status             string
}

func sgMemberships(ids []string) []xmlSGMembership {
	out := []xmlSGMembership{}
	for _, id := range ids {
		out = append(out, xmlSGMembership{id, "active"})
	}
	return out
}

type xmlSubnet struct {
	SubnetIdentifier       string
	SubnetAvailabilityZone struct{ Name string }
	SubnetStatus           string
}

type xmlSubnetGroup struct {
	DBSubnetGroupName        string
	DBSubnetGroupDescription string
	VpcId                    string
	SubnetGroupStatus        string
	Subnets                  []xmlSubnet `xml:"Subnets>Subnet"`
	DBSubnetGroupArn         string
	SupportedNetworkTypes    []string `xml:"SupportedNetworkTypes>member"`
}

// --- tags ---

// arnKinds maps the resource types of RDS ARNs to kinds.
var arnKinds = map[string]string{
	"db":               model.KindDBInstance,
	"cluster":          model.KindDBCluster,
	"subgrp":           model.KindDBSubnetGroup,
	"snapshot":         model.KindDBSnapshot,
	"cluster-snapshot": model.KindDBClusterSnapshot,
}

// objectOfARN finds the object behind an RDS ARN.
func (s *service) objectOfARN(arn string) (*store.Object, error) {
	parts := strings.SplitN(arn, ":", 7)
	if len(parts) != 7 || parts[2] != "rds" {
		return nil, aws.Invalid("invalid resource name: %s", arn)
	}
	kind, ok := arnKinds[parts[5]]
	if !ok {
		return nil, aws.NotImplemented("rds", "tags on "+parts[5]+" resources")
	}
	return s.get(kind, parts[6])
}

// notFoundFor is the error for a missing object of a kind.
func notFoundFor(kind, id string) error {
	switch kind {
	case model.KindDBInstance:
		return aws.Fault("DBInstanceNotFound", http.StatusNotFound, "DBInstance %s not found.", id)
	case model.KindDBCluster:
		return aws.Fault("DBClusterNotFoundFault", http.StatusNotFound, "DBCluster %s not found.", id)
	case model.KindDBSubnetGroup:
		return aws.Fault("DBSubnetGroupNotFoundFault", http.StatusNotFound, "DB subnet group '%s' not found.", id)
	}
	return snapKinds[kind].notFound(id)
}

func (s *service) get(kind, id string) (*store.Object, error) {
	o, err := s.store.Get(kind, strings.ToLower(id))
	if err != nil {
		return nil, notFoundFor(kind, id)
	}
	return o, nil
}

// list returns the object of a kind named id, or every one when id is "".
func (s *service) list(kind, id string) ([]*store.Object, error) {
	return aws.GetOrList(s.store, kind, id, func(id string) error { return notFoundFor(kind, id) })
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
	_, err = s.store.UpdateTags(o.Kind, o.ID, p.Tags("Tags"), nil)
	return nil, err
}

func (s *service) removeTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, nil, p.Strings("TagKeys"))
	return nil, err
}

// filters reads RDS's Filters.Filter.N.Name / Values.Value.N.
func filters(p aws.Params) []aws.Filter {
	var out []aws.Filter
	for _, f := range p.List("Filters") {
		out = append(out, aws.Filter{Name: f.String("Name"), Values: f.Strings("Values")})
	}
	return out
}
