package ec2

import (
	"context"
	"encoding/xml"
	"net/netip"
	"slices"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
)

type rtSpec struct {
	VPCID        string    `json:"vpcId"`
	Routes       []rtRoute `json:"routes,omitempty"`
	Associations []rtAssoc `json:"associations,omitempty"`
}

type rtRoute struct {
	Destination  string `json:"destination"`
	GatewayID    string `json:"gatewayId,omitempty"`
	NATGatewayID string `json:"natGatewayId,omitempty"`
	PeeringID    string `json:"vpcPeeringConnectionId,omitempty"`
}

type rtAssoc struct {
	ID        string `json:"id"`
	SubnetID  string `json:"subnetId,omitempty"`
	GatewayID string `json:"gatewayId,omitempty"`
}

// mainSpec moves a VPC's main association off the synthesized table.
type mainSpec struct {
	RouteTableID  string `json:"routeTableId"`
	AssociationID string `json:"associationId"`
}

// --- wire shapes ---

type routeTableItem struct {
	RouteTableID string `xml:"routeTableId"`
	VpcID        string `xml:"vpcId"`
	OwnerID      string `xml:"ownerId"`
	RouteSet     struct {
		Items []routeItem `xml:"item"`
	} `xml:"routeSet"`
	AssociationSet struct {
		Items []routeTableAssociation `xml:"item"`
	} `xml:"associationSet"`
	PropagatingVgwSet struct{} `xml:"propagatingVgwSet"`
	TagSet            tagSet   `xml:"tagSet"`
}

type routeItem struct {
	DestinationCidrBlock   string `xml:"destinationCidrBlock"`
	GatewayID              string `xml:"gatewayId,omitempty"`
	NatGatewayID           string `xml:"natGatewayId,omitempty"`
	VpcPeeringConnectionID string `xml:"vpcPeeringConnectionId,omitempty"`
	State                  string `xml:"state"`
	Origin                 string `xml:"origin"`
}

type routeTableAssociation struct {
	RouteTableAssociationID string `xml:"routeTableAssociationId"`
	RouteTableID            string `xml:"routeTableId"`
	SubnetID                string `xml:"subnetId,omitempty"`
	GatewayID               string `xml:"gatewayId,omitempty"`
	Main                    bool   `xml:"main"`
	AssociationState        struct {
		State string `xml:"state"`
	} `xml:"associationState"`
}

// --- the tables: records and the synthesized main ones ---

type table struct {
	id     string
	spec   rtSpec
	tags   map[string]string
	record bool
	// mainAssoc is the main association's id when this is the VPC's main
	// table, else "".
	mainAssoc string
}

func mainTableID(vpcID string) string { return "rtb-" + suffix(vpcID) }

func (s *service) tables() ([]table, error) {
	vpcs, err := s.liveVPCs()
	if err != nil {
		return nil, err
	}
	main := map[string]mainSpec{} // by VPC
	for _, vpc := range vpcs {
		m := mainSpec{RouteTableID: mainTableID(vpc.ID), AssociationID: "rtbassoc-" + suffix(vpc.ID)}
		if o, err := s.store.Get(KindMainRouteTable, vpc.ID); err == nil {
			o.DecodeSpec(&m)
		}
		main[vpc.ID] = m
	}
	var out []table
	for _, vpc := range vpcs {
		t := table{id: mainTableID(vpc.ID), spec: rtSpec{VPCID: vpc.ID}, tags: map[string]string{}}
		if m := main[vpc.ID]; m.RouteTableID == t.id {
			t.mainAssoc = m.AssociationID
		}
		out = append(out, t)
	}
	objs, err := s.store.List(KindRouteTable)
	if err != nil {
		return nil, err
	}
	for _, o := range objs {
		var spec rtSpec
		o.DecodeSpec(&spec)
		t := table{id: o.ID, spec: spec, tags: o.Tags, record: true}
		if m := main[spec.VPCID]; m.RouteTableID == o.ID {
			t.mainAssoc = m.AssociationID
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *service) table(id string) (table, error) {
	all, err := s.tables()
	if err != nil {
		return table{}, err
	}
	for _, t := range all {
		if t.id == id {
			return t, nil
		}
	}
	return table{}, notFound("InvalidRouteTableID.NotFound", id)
}

func (s *service) recordTable(id string) (table, error) {
	t, err := s.table(id)
	if err != nil {
		return t, err
	}
	if !t.record {
		return t, &apierr.NotImplementedError{Service: "ec2", Operation: "changing the routes of a VPC's default main route table " + id}
	}
	return t, nil
}

func (s *service) saveTable(t table) error { return s.updateRecord(KindRouteTable, t.id, t.spec) }

// routeState is blackhole once the target is gone, as on AWS.
func (s *service) routeState(r rtRoute) string {
	switch {
	case r.GatewayID != "":
		if _, err := s.store.Get(KindInternetGateway, r.GatewayID); err != nil {
			return "blackhole"
		}
	case r.NATGatewayID != "":
		if _, err := s.store.Get(KindNATGateway, r.NATGatewayID); err != nil {
			return "blackhole"
		}
	}
	return "active"
}

func (s *service) tableItem(t table) routeTableItem {
	item := routeTableItem{RouteTableID: t.id, VpcID: t.spec.VPCID, OwnerID: s.id.AccountID, TagSet: toTagSet(t.tags)}
	cidr := ""
	if vpc, err := s.store.Get(model.KindVPC, t.spec.VPCID); err == nil {
		var spec model.VPCSpec
		vpc.DecodeSpec(&spec)
		cidr = spec.CIDR
	}
	item.RouteSet.Items = []routeItem{{DestinationCidrBlock: cidr, GatewayID: "local", State: "active", Origin: "CreateRouteTable"}}
	for _, r := range t.spec.Routes {
		item.RouteSet.Items = append(item.RouteSet.Items, routeItem{DestinationCidrBlock: r.Destination, GatewayID: r.GatewayID,
			NatGatewayID: r.NATGatewayID, VpcPeeringConnectionID: r.PeeringID, State: s.routeState(r), Origin: "CreateRoute"})
	}
	assoc := func(id, subnet, gateway string, main bool) {
		a := routeTableAssociation{RouteTableAssociationID: id, RouteTableID: t.id, SubnetID: subnet, GatewayID: gateway, Main: main}
		a.AssociationState.State = "associated"
		item.AssociationSet.Items = append(item.AssociationSet.Items, a)
	}
	if t.mainAssoc != "" {
		assoc(t.mainAssoc, "", "", true)
	}
	for _, a := range t.spec.Associations {
		assoc(a.ID, a.SubnetID, a.GatewayID, false)
	}
	return item
}

// --- operations ---

type createRouteTableResult struct {
	XMLName xml.Name `xml:"routeTable"`
	routeTableItem
}

func (s *service) createRouteTable(ctx context.Context, p aws.Params) (any, error) {
	vpcID, err := p.Required("VpcId")
	if err != nil {
		return nil, err
	}
	if _, err := s.liveVPC(vpcID); err != nil {
		return nil, err
	}
	o, err := s.createRecord(KindRouteTable, aws.NewID("rtb"), vpcID, rtSpec{VPCID: vpcID}, p.EC2TagSpecifications("route-table"))
	if err != nil {
		return nil, err
	}
	return &createRouteTableResult{routeTableItem: s.tableItem(table{id: o.ID, spec: rtSpec{VPCID: vpcID}, tags: o.Tags, record: true})}, nil
}

type describeRouteTablesResult struct {
	XMLName xml.Name         `xml:"routeTableSet"`
	Items   []routeTableItem `xml:"item"`
}

func (s *service) describeRouteTables(ctx context.Context, p aws.Params) (any, error) {
	ids := p.Strings("RouteTableId")
	all, err := s.tables()
	if err != nil {
		return nil, err
	}
	res := &describeRouteTablesResult{}
	found := map[string]bool{}
	for _, t := range all {
		if len(ids) > 0 && !slices.Contains(ids, t.id) {
			continue
		}
		item := s.tableItem(t)
		fields := map[string][]string{
			"route-table-id":                         {t.id},
			"vpc-id":                                 {t.spec.VPCID},
			"owner-id":                               {s.id.AccountID},
			"association.main":                       nil,
			"association.subnet-id":                  nil,
			"association.gateway-id":                 nil,
			"association.route-table-association-id": nil,
			"association.route-table-id":             nil,
			"association.association-state":          nil,
			"route.destination-cidr-block":           nil,
			"route.gateway-id":                       nil,
			"route.nat-gateway-id":                   nil,
			"route.vpc-peering-connection-id":        nil,
			"route.state":                            nil,
			"route.origin":                           nil,
		}
		add := func(k, v string) {
			if v != "" {
				fields[k] = append(fields[k], v)
			}
		}
		for _, a := range item.AssociationSet.Items {
			if a.Main {
				add("association.main", "true")
			} else {
				add("association.main", "false")
			}
			add("association.subnet-id", a.SubnetID)
			add("association.gateway-id", a.GatewayID)
			add("association.route-table-association-id", a.RouteTableAssociationID)
			add("association.route-table-id", a.RouteTableID)
			add("association.association-state", a.AssociationState.State)
		}
		for _, r := range item.RouteSet.Items {
			add("route.destination-cidr-block", r.DestinationCidrBlock)
			add("route.gateway-id", r.GatewayID)
			add("route.nat-gateway-id", r.NatGatewayID)
			add("route.vpc-peering-connection-id", r.VpcPeeringConnectionID)
			add("route.state", r.State)
			add("route.origin", r.Origin)
		}
		match, err := aws.Match(p.Filters(), fields, t.tags)
		if err != nil {
			return nil, err
		}
		if match {
			res.Items = append(res.Items, item)
			found[t.id] = true
		}
	}
	for _, id := range ids {
		if !found[id] {
			return nil, notFound("InvalidRouteTableID.NotFound", id)
		}
	}
	return res, nil
}

func (s *service) deleteRouteTable(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("RouteTableId")
	if err != nil {
		return nil, err
	}
	t, err := s.table(id)
	if err != nil {
		return nil, err
	}
	if t.mainAssoc != "" || len(t.spec.Associations) > 0 || !t.record {
		return nil, dependency("The routeTable '" + id + "' has dependencies and cannot be deleted.")
	}
	return ok(), s.store.Remove(KindRouteTable, id)
}

// routeTarget reads and checks a route's destination and target.
func (s *service) routeTarget(p aws.Params, t table) (rtRoute, error) {
	r := rtRoute{Destination: p.String("DestinationCidrBlock")}
	if r.Destination == "" {
		if p.Has("DestinationIpv6CidrBlock") || p.Has("DestinationPrefixListId") {
			return r, &apierr.NotImplementedError{Service: "ec2", Operation: "IPv6 and prefix list routes"}
		}
		return r, clientError("MissingParameter", "The request must contain the parameter destinationCidrBlock")
	}
	prefix, err := netip.ParsePrefix(r.Destination)
	if err != nil || !prefix.Addr().Is4() {
		return r, clientError("InvalidParameterValue", "Value ("+r.Destination+") for parameter destinationCidrBlock is invalid.")
	}
	r.Destination = prefix.Masked().String()
	r.GatewayID, r.NATGatewayID, r.PeeringID = p.String("GatewayId"), p.String("NatGatewayId"), p.String("VpcPeeringConnectionId")
	targets := 0
	for _, v := range []string{r.GatewayID, r.NATGatewayID, r.PeeringID} {
		if v != "" {
			targets++
		}
	}
	if targets != 1 {
		for _, k := range []string{"TransitGatewayId", "NetworkInterfaceId", "InstanceId", "EgressOnlyInternetGatewayId", "LocalGatewayId", "CarrierGatewayId", "CoreNetworkArn", "VpcEndpointId"} {
			if p.Has(k) {
				return r, &apierr.NotImplementedError{Service: "ec2", Operation: "routes to " + k}
			}
		}
		return r, clientError("InvalidParameterCombination", "a route takes exactly one target")
	}
	switch {
	case r.GatewayID != "":
		_, spec, err := s.internetGateway(r.GatewayID)
		if err != nil {
			return r, clientError("InvalidGatewayID.NotFound", "The gateway ID '"+r.GatewayID+"' does not exist")
		}
		if spec.VPCID != t.spec.VPCID {
			return r, clientError("InvalidParameterValue", "route table "+t.id+" and network gateway "+r.GatewayID+" belong to different networks")
		}
	case r.NATGatewayID != "":
		if _, err := s.store.Get(KindNATGateway, r.NATGatewayID); err != nil {
			return r, clientError("InvalidNatGatewayID.NotFound", "The natGateway ID '"+r.NATGatewayID+"' does not exist")
		}
	case r.PeeringID != "":
		if o, err := s.store.Get(model.KindVPCPeering, r.PeeringID); err != nil || o.Deleting {
			return r, clientError("InvalidVpcPeeringConnectionID.NotFound", "The vpcPeeringConnection ID '"+r.PeeringID+"' does not exist")
		}
	}
	return r, nil
}

func (s *service) createRoute(ctx context.Context, p aws.Params) (any, error) {
	t, err := s.recordTable(p.String("RouteTableId"))
	if err != nil {
		return nil, err
	}
	r, err := s.routeTarget(p, t)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(t.spec.Routes, func(x rtRoute) bool { return x.Destination == r.Destination }) {
		return nil, clientError("RouteAlreadyExists", "The route identified by "+r.Destination+" already exists.")
	}
	t.spec.Routes = append(t.spec.Routes, r)
	return ok(), s.saveTable(t)
}

func (s *service) replaceRoute(ctx context.Context, p aws.Params) (any, error) {
	t, err := s.recordTable(p.String("RouteTableId"))
	if err != nil {
		return nil, err
	}
	r, err := s.routeTarget(p, t)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(t.spec.Routes, func(x rtRoute) bool { return x.Destination == r.Destination })
	if i < 0 {
		return nil, clientError("InvalidRoute.NotFound", "no route with destination-cidr-block "+r.Destination+" in route table "+t.id)
	}
	t.spec.Routes[i] = r
	return ok(), s.saveTable(t)
}

func (s *service) deleteRoute(ctx context.Context, p aws.Params) (any, error) {
	t, err := s.recordTable(p.String("RouteTableId"))
	if err != nil {
		return nil, err
	}
	dest := p.String("DestinationCidrBlock")
	if prefix, err := netip.ParsePrefix(dest); err == nil {
		dest = prefix.Masked().String()
	}
	i := slices.IndexFunc(t.spec.Routes, func(x rtRoute) bool { return x.Destination == dest })
	if i < 0 {
		return nil, clientError("InvalidRoute.NotFound", "no route with destination-cidr-block "+dest+" in route table "+t.id)
	}
	t.spec.Routes = slices.Delete(t.spec.Routes, i, i+1)
	return ok(), s.saveTable(t)
}

type associateRouteTableResult struct {
	XMLName          xml.Name `xml:"AssociateRouteTableResponse"`
	AssociationID    string   `xml:"associationId"`
	AssociationState struct {
		State string `xml:"state"`
	} `xml:"associationState"`
}

func (s *service) associateRouteTable(ctx context.Context, p aws.Params) (any, error) {
	t, err := s.recordTable(p.String("RouteTableId"))
	if err != nil {
		return nil, err
	}
	a := rtAssoc{ID: aws.NewID("rtbassoc"), SubnetID: p.String("SubnetId"), GatewayID: p.String("GatewayId")}
	switch {
	case a.SubnetID != "" && a.GatewayID == "":
		sub, err := s.store.Get(model.KindSubnet, a.SubnetID)
		if err != nil {
			return nil, notFound("InvalidSubnetID.NotFound", a.SubnetID)
		}
		var spec model.SubnetSpec
		sub.DecodeSpec(&spec)
		if spec.VPCID != t.spec.VPCID {
			return nil, clientError("InvalidParameterValue", "route table "+t.id+" and subnet "+a.SubnetID+" belong to different networks")
		}
	case a.GatewayID != "" && a.SubnetID == "":
		if _, _, err := s.internetGateway(a.GatewayID); err != nil {
			return nil, err
		}
	default:
		return nil, clientError("InvalidParameterCombination", "associate a route table with a subnet or a gateway")
	}
	all, err := s.tables()
	if err != nil {
		return nil, err
	}
	for _, other := range all {
		for _, have := range other.spec.Associations {
			if (a.SubnetID != "" && have.SubnetID == a.SubnetID) || (a.GatewayID != "" && have.GatewayID == a.GatewayID) {
				return nil, clientError("Resource.AlreadyAssociated", "the specified association for route table "+other.id+" conflicts with an existing association")
			}
		}
	}
	t.spec.Associations = append(t.spec.Associations, a)
	if err := s.saveTable(t); err != nil {
		return nil, err
	}
	res := &associateRouteTableResult{AssociationID: a.ID}
	res.AssociationState.State = "associated"
	return res, nil
}

// findAssociation returns the table holding an association, and whether
// it is a VPC's main one.
func (s *service) findAssociation(id string) (table, int, bool, error) {
	all, err := s.tables()
	if err != nil {
		return table{}, 0, false, err
	}
	for _, t := range all {
		if t.mainAssoc == id {
			return t, -1, true, nil
		}
		for i, a := range t.spec.Associations {
			if a.ID == id {
				return t, i, false, nil
			}
		}
	}
	return table{}, 0, false, notFound("InvalidAssociationID.NotFound", id)
}

func (s *service) disassociateRouteTable(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("AssociationId")
	if err != nil {
		return nil, err
	}
	t, i, main, err := s.findAssociation(id)
	if err != nil {
		return nil, err
	}
	if main {
		return nil, clientError("InvalidParameterValue", "cannot disassociate the main route table association "+id)
	}
	t.spec.Associations = slices.Delete(t.spec.Associations, i, i+1)
	return ok(), s.saveTable(t)
}

type replaceRouteTableAssociationResult struct {
	XMLName          xml.Name `xml:"ReplaceRouteTableAssociationResponse"`
	NewAssociationID string   `xml:"newAssociationId"`
	AssociationState struct {
		State string `xml:"state"`
	} `xml:"associationState"`
}

func (s *service) replaceRouteTableAssociation(ctx context.Context, p aws.Params) (any, error) {
	id, err := p.Required("AssociationId")
	if err != nil {
		return nil, err
	}
	to, err := s.table(p.String("RouteTableId"))
	if err != nil {
		return nil, err
	}
	from, i, main, err := s.findAssociation(id)
	if err != nil {
		return nil, err
	}
	if from.spec.VPCID != to.spec.VPCID {
		return nil, clientError("InvalidParameterValue", "route tables "+from.id+" and "+to.id+" belong to different networks")
	}
	newID := aws.NewID("rtbassoc")
	if main {
		m := mainSpec{RouteTableID: to.id, AssociationID: newID}
		if _, err := s.store.Get(KindMainRouteTable, to.spec.VPCID); err == nil {
			err = s.updateRecord(KindMainRouteTable, to.spec.VPCID, m)
		} else {
			_, err = s.createRecord(KindMainRouteTable, to.spec.VPCID, to.spec.VPCID, m, nil)
		}
		if err != nil {
			return nil, err
		}
	} else {
		if !to.record {
			return nil, &apierr.NotImplementedError{Service: "ec2", Operation: "associating subnets with a VPC's default main route table"}
		}
		a := from.spec.Associations[i]
		a.ID = newID
		if from.id == to.id {
			to.spec.Associations[i] = a
		} else {
			from.spec.Associations = slices.Delete(from.spec.Associations, i, i+1)
			if err := s.saveTable(from); err != nil {
				return nil, err
			}
			to.spec.Associations = append(to.spec.Associations, a)
		}
		if err := s.saveTable(to); err != nil {
			return nil, err
		}
	}
	res := &replaceRouteTableAssociationResult{NewAssociationID: newID}
	res.AssociationState.State = "associated"
	return res, nil
}

// dropSubnetAssociations removes a deleted subnet's associations, as AWS
// does.
func (s *service) dropSubnetAssociations(subnetID string) error {
	objs, err := s.store.List(KindRouteTable)
	if err != nil {
		return err
	}
	for _, o := range objs {
		var spec rtSpec
		o.DecodeSpec(&spec)
		n := len(spec.Associations)
		spec.Associations = slices.DeleteFunc(spec.Associations, func(a rtAssoc) bool { return a.SubnetID == subnetID })
		if len(spec.Associations) != n {
			if err := s.updateRecord(KindRouteTable, o.ID, spec); err != nil {
				return err
			}
		}
	}
	return nil
}
