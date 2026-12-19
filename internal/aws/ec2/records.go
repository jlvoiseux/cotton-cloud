package ec2

import (
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Network records (Tier 2): security groups, internet and NAT gateways,
// Elastic IPs and route tables are kept so the network module applies,
// reads back and destroys as on AWS. Nothing realizes them: every VPC is
// one flat Docker network with egress through Docker's own NAT, and
// security groups do not filter traffic.
const (
	KindSecurityGroup   = "ec2-security-group"
	KindInternetGateway = "ec2-internet-gateway"
	KindNATGateway      = "ec2-nat-gateway"
	KindAddress         = "ec2-address"
	KindRouteTable      = "ec2-route-table"
	// KindMainRouteTable records which table is a VPC's main one, once
	// ReplaceRouteTableAssociation has moved it off the synthesized table.
	// Its id is the VPC's.
	KindMainRouteTable = "ec2-main-route-table"
)

// createRecord stores a record and marks it converged at once: records
// have no reconciler.
func (s *service) createRecord(kind, id, parent string, spec any, tags map[string]string) (*store.Object, error) {
	o, err := s.store.Create(kind, id, parent, spec, tags)
	if err != nil {
		return nil, err
	}
	s.store.UpdateStatus(kind, id, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
	return o, nil
}

// updateRecord replaces a record's spec and keeps it converged.
func (s *service) updateRecord(kind, id string, spec any) error {
	if err := s.store.UpdateSpec(kind, id, spec); err != nil {
		return err
	}
	o, err := s.store.Get(kind, id)
	if err != nil {
		return err
	}
	return s.store.UpdateStatus(kind, id, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
}

func dependency(msg string) error {
	return &aws.Error{Code: "DependencyViolation", Message: msg, Status: 400}
}

func clientError(code, msg string) error {
	return &aws.Error{Code: code, Message: msg, Status: 400}
}
