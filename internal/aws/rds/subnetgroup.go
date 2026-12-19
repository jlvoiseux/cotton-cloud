package rds

import (
	"context"
	"encoding/xml"
	"net/http"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func (s *service) subnetGroup(o *store.Object) xmlSubnetGroup {
	var spec model.SubnetGroupSpec
	o.DecodeSpec(&spec)
	g := xmlSubnetGroup{
		DBSubnetGroupName:        o.ID,
		DBSubnetGroupDescription: spec.Description,
		VpcId:                    spec.VPCID,
		SubnetGroupStatus:        "Complete",
		DBSubnetGroupArn:         spec.ARN,
		SupportedNetworkTypes:    []string{"IPV4"},
	}
	for _, id := range spec.SubnetIDs {
		sub := xmlSubnet{SubnetIdentifier: id, SubnetStatus: "Active"}
		if so, err := s.store.Get(model.KindSubnet, id); err == nil {
			var ss model.SubnetSpec
			so.DecodeSpec(&ss)
			sub.SubnetAvailabilityZone.Name = ss.AvailabilityZone
		}
		g.Subnets = append(g.Subnets, sub)
	}
	return g
}

// subnetGroupSpec checks the subnets exist, share a VPC and span two
// zones, as RDS requires.
func (s *service) subnetGroupSpec(p aws.Params, name string) (model.SubnetGroupSpec, error) {
	ids := p.Strings("SubnetIds")
	spec := model.SubnetGroupSpec{
		ARN:         s.id.ARN("rds", "subgrp:"+name),
		Description: p.String("DBSubnetGroupDescription"),
		SubnetIDs:   ids,
	}
	zones := map[string]bool{}
	for _, id := range ids {
		o, err := s.store.Get(model.KindSubnet, id)
		if err != nil {
			return spec, fault("InvalidSubnet", http.StatusBadRequest, "The subnet %s does not exist.", id)
		}
		var sub model.SubnetSpec
		o.DecodeSpec(&sub)
		if spec.VPCID != "" && sub.VPCID != spec.VPCID {
			return spec, fault("InvalidSubnet", http.StatusBadRequest, "Subnets must all be in the same VPC.")
		}
		spec.VPCID = sub.VPCID
		zones[sub.AvailabilityZone] = true
	}
	if len(zones) < 2 {
		return spec, fault("DBSubnetGroupDoesNotCoverEnoughAZs", http.StatusBadRequest,
			"The DB subnet group doesn't meet Availability Zone (AZ) coverage requirement. Current AZ coverage: %d. Add subnets to cover at least 2 AZs.", len(zones))
	}
	return spec, nil
}

type subnetGroupResult struct {
	XMLName       xml.Name       `xml:"Result"`
	DBSubnetGroup xmlSubnetGroup `xml:"DBSubnetGroup"`
}

func (s *service) createSubnetGroup(ctx context.Context, p aws.Params) (any, error) {
	name, err := p.Required("DBSubnetGroupName")
	if err != nil {
		return nil, err
	}
	name = strings.ToLower(name)
	spec, err := s.subnetGroupSpec(p, name)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Create(model.KindDBSubnetGroup, name, "", spec, p.Tags("Tags")); err != nil {
		if alreadyExists(err) {
			return nil, fault("DBSubnetGroupAlreadyExists", http.StatusBadRequest, "The DB subnet group '%s' already exists.", name)
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindDBSubnetGroup, name)
	return subnetGroupResult{DBSubnetGroup: s.subnetGroup(o)}, nil
}

type subnetGroupsResult struct {
	XMLName        xml.Name         `xml:"Result"`
	DBSubnetGroups []xmlSubnetGroup `xml:"DBSubnetGroups>DBSubnetGroup"`
}

func (s *service) describeSubnetGroups(ctx context.Context, p aws.Params) (any, error) {
	var objs []*store.Object
	if name := p.String("DBSubnetGroupName"); name != "" {
		o, err := s.get(model.KindDBSubnetGroup, name)
		if err != nil {
			return nil, err
		}
		objs = []*store.Object{o}
	} else {
		all, err := s.store.List(model.KindDBSubnetGroup)
		if err != nil {
			return nil, err
		}
		objs = all
	}
	out := subnetGroupsResult{DBSubnetGroups: []xmlSubnetGroup{}}
	for _, o := range objs {
		out.DBSubnetGroups = append(out.DBSubnetGroups, s.subnetGroup(o))
	}
	return out, nil
}

func (s *service) modifySubnetGroup(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBSubnetGroup, p.String("DBSubnetGroupName"))
	if err != nil {
		return nil, err
	}
	var old model.SubnetGroupSpec
	o.DecodeSpec(&old)
	spec, err := s.subnetGroupSpec(p, o.ID)
	if err != nil {
		return nil, err
	}
	if spec.VPCID != old.VPCID {
		return nil, notImplemented("ModifyDBSubnetGroup to another VPC")
	}
	if !p.Has("DBSubnetGroupDescription") {
		spec.Description = old.Description
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return subnetGroupResult{DBSubnetGroup: s.subnetGroup(o)}, nil
}

func (s *service) deleteSubnetGroup(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBSubnetGroup, p.String("DBSubnetGroupName"))
	if err != nil {
		return nil, err
	}
	for _, kind := range []string{model.KindDBInstance, model.KindDBCluster} {
		users, err := s.store.ListChildren(kind, o.ID)
		if err != nil {
			return nil, err
		}
		if len(users) > 0 {
			return nil, fault("InvalidDBSubnetGroupStateFault", http.StatusBadRequest,
				"Cannot delete the subnet group '%s' because at least one database instance: %s is still using it.", o.ID, users[0].ID)
		}
	}
	return nil, s.store.Remove(o.Kind, o.ID)
}
