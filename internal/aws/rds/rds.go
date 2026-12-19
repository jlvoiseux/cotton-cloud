// Package rds serves the RDS API (query protocol) for RDS for PostgreSQL
// and for DocumentDB, which shares it (DocumentDB clients sign as "rds").
// Instances and clusters are realized by internal/databases; this package
// records desired state and reports actual state.
package rds

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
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
			"DeleteDBSnapshot":                s.deleteDBSnapshot,
			"RestoreDBInstanceFromDBSnapshot": s.restoreDBInstanceFromDBSnapshot,
			"CreateDBClusterSnapshot":         s.createDBClusterSnapshot,
			"DescribeDBClusterSnapshots":      s.describeDBClusterSnapshots,
			"DeleteDBClusterSnapshot":         s.deleteDBClusterSnapshot,
			"RestoreDBClusterFromSnapshot":    s.restoreDBClusterFromSnapshot,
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
	return &apierr.NotImplementedError{Service: "rds", Operation: op}
}

var identifier = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]*(-[a-zA-Z0-9]+)*$`)

// --- XML shapes ---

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

// --- status ---

// dbStatus maps the store phase to an RDS status.
func dbStatus(o *store.Object) string {
	switch {
	case o.Deleting:
		return "deleting"
	case o.Phase == store.PhaseStopped:
		// Not "stopped": Tofu's create and modify waiters only accept
		// available, and a stopped environment is Cotton Cloud's notion.
		return "available"
	case o.ObservedGeneration == 0 && o.Phase != store.PhaseActive:
		return "creating"
	case o.Phase == store.PhaseFailed:
		return "failed"
	case o.Phase != store.PhaseActive || o.ObservedGeneration != o.Generation:
		return "modifying"
	default:
		return "available"
	}
}

// --- tags ---

// objectOfARN finds the object behind an RDS ARN.
func (s *service) objectOfARN(arn string) (*store.Object, error) {
	parts := strings.SplitN(arn, ":", 7)
	if len(parts) != 7 || parts[2] != "rds" {
		return nil, invalid("invalid resource name: %s", arn)
	}
	var kind string
	switch parts[5] {
	case "db":
		kind = model.KindDBInstance
	case "cluster":
		kind = model.KindDBCluster
	case "subgrp":
		kind = model.KindDBSubnetGroup
	case "snapshot":
		kind = model.KindDBSnapshot
	case "cluster-snapshot":
		kind = model.KindDBClusterSnapshot
	default:
		return nil, notImplemented("tags on " + parts[5] + " resources")
	}
	o, err := s.store.Get(kind, parts[6])
	if err != nil {
		return nil, notFoundFor(kind, parts[6])
	}
	return o, nil
}

func notFoundFor(kind, id string) error {
	switch kind {
	case model.KindDBInstance:
		return fault("DBInstanceNotFound", http.StatusNotFound, "DBInstance %s not found.", id)
	case model.KindDBCluster:
		return fault("DBClusterNotFoundFault", http.StatusNotFound, "DBCluster %s not found.", id)
	default:
		return fault("DBSubnetGroupNotFoundFault", http.StatusNotFound, "DB subnet group '%s' not found.", id)
	}
}

func (s *service) get(kind, id string) (*store.Object, error) {
	o, err := s.store.Get(kind, strings.ToLower(id))
	if err != nil {
		return nil, notFoundFor(kind, id)
	}
	return o, nil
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
	return nil, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

func (s *service) removeTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.objectOfARN(p.String("ResourceName"))
	if err != nil {
		return nil, err
	}
	for _, k := range p.Strings("TagKeys") {
		delete(o.Tags, k)
	}
	return nil, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

// filters reads RDS's Filters.Filter.N.Name / Values.Value.N.
func filters(p aws.Params) []aws.Filter {
	var out []aws.Filter
	for _, f := range p.List("Filters") {
		out = append(out, aws.Filter{Name: f.String("Name"), Values: f.Strings("Values")})
	}
	return out
}

func alreadyExists(err error) bool {
	var ae *apierr.AlreadyExistsError
	return errors.As(err, &ae)
}
