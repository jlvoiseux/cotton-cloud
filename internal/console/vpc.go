package console

import (
	"encoding/json"
	"net/http"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func (c *Console) vpcRoutes() {
	c.mux.HandleFunc("GET /vpc", c.handle(c.vpcs))
	c.mux.HandleFunc("GET /vpc/{id}", c.handle(c.vpc))
}

type vpcView struct {
	Object    *store.Object
	Spec      model.VPCSpec
	Status    model.VPCStatus
	Subnets   []subnetView
	Clusters  []*store.Object
	Databases []*store.Object
}

type subnetView struct {
	Object *store.Object
	Spec   model.SubnetSpec
}

// vpcOf reads the vpcId every attached kind keeps in its spec.
func vpcOf(o *store.Object) string {
	var s struct {
		VPCID string `json:"vpcId"`
	}
	json.Unmarshal(o.Spec, &s)
	return s.VPCID
}

func (c *Console) vpcViews() ([]*vpcView, error) {
	vpcs, err := c.Store.List(model.KindVPC)
	if err != nil {
		return nil, err
	}
	byID := map[string]*vpcView{}
	var out []*vpcView
	for _, o := range vpcs {
		v := &vpcView{Object: o}
		o.DecodeSpec(&v.Spec)
		o.DecodeStatus(&v.Status)
		byID[o.ID] = v
		out = append(out, v)
	}
	subnets, err := c.Store.List(model.KindSubnet)
	if err != nil {
		return nil, err
	}
	for _, o := range subnets {
		s := subnetView{Object: o}
		o.DecodeSpec(&s.Spec)
		if v := byID[s.Spec.VPCID]; v != nil {
			v.Subnets = append(v.Subnets, s)
		}
	}
	clusters, err := c.Store.List(model.KindEKSCluster)
	if err != nil {
		return nil, err
	}
	for _, o := range clusters {
		if v := byID[vpcOf(o)]; v != nil {
			v.Clusters = append(v.Clusters, o)
		}
	}
	for _, k := range databaseKinds {
		dbs, err := c.Store.List(k.Kind)
		if err != nil {
			return nil, err
		}
		for _, o := range dbs {
			if v := byID[vpcOf(o)]; v != nil {
				v.Databases = append(v.Databases, o)
			}
		}
	}
	return out, nil
}

func (c *Console) vpcs(r *http.Request) (*page, error) {
	views, err := c.vpcViews()
	if err != nil {
		return nil, err
	}
	roles, err := c.Store.List(model.KindIAMRole)
	if err != nil {
		return nil, err
	}
	return &page{Name: "vpc", Title: "VPCs", Nav: "vpc", Data: map[string]any{"VPCs": views, "Roles": roles}}, nil
}

func (c *Console) vpc(r *http.Request) (*page, error) {
	id := r.PathValue("id")
	views, err := c.vpcViews()
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if v.Object.ID == id {
			return &page{Name: "vpc_detail", Title: "VPC " + id, Nav: "vpc", Data: v}, nil
		}
	}
	return nil, notFound("no VPC %s", id)
}
