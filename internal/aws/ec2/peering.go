package ec2

import (
	"context"
	"encoding/xml"
	"slices"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// VPC peering: see model.KindVPCPeering for what an active peering does.

func (s *service) peeringActions() map[string]aws.Action {
	return map[string]aws.Action{
		"CreateVpcPeeringConnection":        s.createVpcPeeringConnection,
		"AcceptVpcPeeringConnection":        s.acceptVpcPeeringConnection,
		"DeleteVpcPeeringConnection":        s.deleteVpcPeeringConnection,
		"DescribeVpcPeeringConnections":     s.describeVpcPeeringConnections,
		"ModifyVpcPeeringConnectionOptions": s.modifyVpcPeeringConnectionOptions,
	}
}

type peeringOptions struct {
	AllowDNSResolutionFromRemoteVpc            bool `xml:"allowDnsResolutionFromRemoteVpc"`
	AllowEgressFromLocalClassicLinkToRemoteVpc bool `xml:"allowEgressFromLocalClassicLinkToRemoteVpc"`
	AllowEgressFromLocalVpcToRemoteClassicLink bool `xml:"allowEgressFromLocalVpcToRemoteClassicLink"`
}

type peeringVpcInfo struct {
	OwnerID      string `xml:"ownerId"`
	VpcID        string `xml:"vpcId"`
	CidrBlock    string `xml:"cidrBlock,omitempty"`
	CidrBlockSet struct {
		Items []struct {
			CidrBlock string `xml:"cidrBlock"`
		} `xml:"item"`
	} `xml:"cidrBlockSet"`
	PeeringOptions *peeringOptions `xml:"peeringOptions,omitempty"`
	Region         string          `xml:"region"`
}

type peeringItem struct {
	VpcPeeringConnectionID string         `xml:"vpcPeeringConnectionId"`
	RequesterVpcInfo       peeringVpcInfo `xml:"requesterVpcInfo"`
	AccepterVpcInfo        peeringVpcInfo `xml:"accepterVpcInfo"`
	Status                 struct {
		Code    string `xml:"code"`
		Message string `xml:"message"`
	} `xml:"status"`
	TagSet tagSet `xml:"tagSet"`
}

type peeringResult struct {
	XMLName xml.Name `xml:"vpcPeeringConnection"`
	peeringItem
}

type describePeeringsResult struct {
	XMLName xml.Name      `xml:"vpcPeeringConnectionSet"`
	Items   []peeringItem `xml:"item"`
}

// vpcInfo describes one side: both are VPCs of this account and region.
func (s *service) vpcInfo(vpcID string, dns bool, active bool) peeringVpcInfo {
	info := peeringVpcInfo{OwnerID: s.id.AccountID, VpcID: vpcID, Region: s.id.Region}
	if o, err := s.store.Get(model.KindVPC, vpcID); err == nil {
		var spec model.VPCSpec
		o.DecodeSpec(&spec)
		info.CidrBlock = spec.CIDR
		info.CidrBlockSet.Items = append(info.CidrBlockSet.Items, struct {
			CidrBlock string `xml:"cidrBlock"`
		}{spec.CIDR})
	}
	if active {
		info.PeeringOptions = &peeringOptions{AllowDNSResolutionFromRemoteVpc: dns}
	}
	return info
}

func (s *service) peeringItem(o *store.Object) peeringItem {
	var spec model.VPCPeeringSpec
	o.DecodeSpec(&spec)
	active := spec.State == "active"
	item := peeringItem{
		VpcPeeringConnectionID: o.ID,
		RequesterVpcInfo:       s.vpcInfo(spec.RequesterVPC, spec.RequesterDNS, active),
		AccepterVpcInfo:        s.vpcInfo(spec.AccepterVPC, spec.AccepterDNS, active),
		TagSet:                 toTagSet(o.Tags),
	}
	code := spec.State
	if o.Deleting {
		code = "deleting"
	}
	item.Status.Code = code
	switch code {
	case "pending-acceptance":
		item.Status.Message = "Pending Acceptance by " + s.id.AccountID
	case "active":
		item.Status.Message = "Active"
	case "deleting":
		item.Status.Message = "Deleting"
	}
	return item
}

func (s *service) createVpcPeeringConnection(ctx context.Context, p aws.Params) (any, error) {
	requester, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	accepter, err := p.Required("PeerVpcId")
	if err != nil {
		return nil, err
	}
	if owner, region := p.String("PeerOwnerId"), p.String("PeerRegion"); (owner != "" && owner != s.id.AccountID) || (region != "" && region != s.id.Region) {
		return nil, clientError("InvalidParameterValue", "Cotton Cloud peers VPCs of its own account and region only")
	}
	for _, id := range []string{requester, accepter} {
		if _, err := s.liveVPC(id); err != nil {
			return nil, err
		}
	}
	if requester == accepter {
		return nil, clientError("InvalidParameterValue", "A VPC cannot be peered with itself")
	}
	spec := model.VPCPeeringSpec{RequesterVPC: requester, AccepterVPC: accepter, State: "pending-acceptance"}
	o, err := s.store.Create(model.KindVPCPeering, aws.NewID("pcx"), "", spec, p.EC2TagSpecifications("vpc-peering-connection"))
	if err != nil {
		return nil, err
	}
	return &peeringResult{peeringItem: s.peeringItem(o)}, nil
}

func (s *service) livePeering(id string) (*store.Object, model.VPCPeeringSpec, error) {
	var spec model.VPCPeeringSpec
	o, err := s.store.Get(model.KindVPCPeering, id)
	if err != nil || o.Deleting {
		return nil, spec, notFound("InvalidVpcPeeringConnectionID.NotFound", id)
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) setPeeringState(p aws.Params, from, to string) (*store.Object, error) {
	id, err := p.Required("VpcPeeringConnectionId")
	if err != nil {
		return nil, err
	}
	o, spec, err := s.livePeering(id)
	if err != nil {
		return nil, err
	}
	if spec.State != from {
		return nil, clientError("InvalidStateTransition", "Invalid state transition for pcx "+id+": "+spec.State+" to "+to)
	}
	spec.State = to
	if err := s.store.UpdateSpec(model.KindVPCPeering, id, spec); err != nil {
		return nil, err
	}
	return s.store.Get(model.KindVPCPeering, o.ID)
}

func (s *service) acceptVpcPeeringConnection(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.setPeeringState(p, "pending-acceptance", "active")
	if err != nil {
		return nil, err
	}
	return &peeringResult{peeringItem: s.peeringItem(o)}, nil
}

func (s *service) deleteVpcPeeringConnection(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("VpcPeeringConnectionId")
	if err != nil {
		return nil, err
	}
	if _, _, err := s.livePeering(id); err != nil {
		return nil, err
	}
	if err := s.store.MarkDeleting(model.KindVPCPeering, id); err != nil {
		return nil, err
	}
	return ok(), nil
}

func (s *service) describeVpcPeeringConnections(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("VpcPeeringConnectionId")
	objs, err := s.store.List(model.KindVPCPeering)
	if err != nil {
		return nil, err
	}
	res := &describePeeringsResult{}
	found := map[string]bool{}
	for _, o := range objs {
		if len(ids) > 0 && !slices.Contains(ids, o.ID) {
			continue
		}
		item := s.peeringItem(o)
		match, err := aws.Match(p.Filters(), map[string][]string{
			"vpc-peering-connection-id":     {o.ID},
			"status-code":                   {item.Status.Code},
			"requester-vpc-info.vpc-id":     {item.RequesterVpcInfo.VpcID},
			"requester-vpc-info.owner-id":   {item.RequesterVpcInfo.OwnerID},
			"requester-vpc-info.cidr-block": {item.RequesterVpcInfo.CidrBlock},
			"accepter-vpc-info.vpc-id":      {item.AccepterVpcInfo.VpcID},
			"accepter-vpc-info.owner-id":    {item.AccepterVpcInfo.OwnerID},
			"accepter-vpc-info.cidr-block":  {item.AccepterVpcInfo.CidrBlock},
		}, o.Tags)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, item)
			found[o.ID] = true
		}
	}
	for _, id := range ids {
		if !found[id] && len(p.Filters()) == 0 {
			return nil, notFound("InvalidVpcPeeringConnectionID.NotFound", id)
		}
	}
	return res, nil
}

type modifyPeeringOptionsResult struct {
	XMLName   xml.Name        `xml:"ModifyVpcPeeringConnectionOptionsResponse"`
	Requester *peeringOptions `xml:"requesterPeeringConnectionOptions,omitempty"`
	Accepter  *peeringOptions `xml:"accepterPeeringConnectionOptions,omitempty"`
}

func (s *service) modifyVpcPeeringConnectionOptions(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("VpcPeeringConnectionId")
	if err != nil {
		return nil, err
	}
	o, spec, err := s.livePeering(id)
	if err != nil {
		return nil, err
	}
	if spec.State != "active" {
		return nil, clientError("OperationNotPermitted", "Peering connection "+id+" is not active")
	}
	res := &modifyPeeringOptionsResult{}
	if p.Has("RequesterPeeringConnectionOptions") {
		spec.RequesterDNS = p.Map("RequesterPeeringConnectionOptions").Bool("AllowDnsResolutionFromRemoteVpc", spec.RequesterDNS)
		res.Requester = &peeringOptions{AllowDNSResolutionFromRemoteVpc: spec.RequesterDNS}
	}
	if p.Has("AccepterPeeringConnectionOptions") {
		spec.AccepterDNS = p.Map("AccepterPeeringConnectionOptions").Bool("AllowDnsResolutionFromRemoteVpc", spec.AccepterDNS)
		res.Accepter = &peeringOptions{AllowDNSResolutionFromRemoteVpc: spec.AccepterDNS}
	}
	if err := s.store.UpdateSpec(model.KindVPCPeering, o.ID, spec); err != nil {
		return nil, err
	}
	return res, nil
}
