package console

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func (c *Console) databaseRoutes() {
	c.mux.HandleFunc("GET /databases", c.handle(c.databases))
	c.mux.HandleFunc("GET /databases/{kind}/{id}", c.handle(c.database))
	c.mux.HandleFunc("GET /chart", c.chartHandler)
}

// dbSpec is what the three database kinds share in their specs.
type dbSpec struct {
	Engine         string `json:"engine"`
	EngineVersion  string `json:"engineVersion"`
	DBName         string `json:"dbName"`
	MasterUsername string `json:"masterUsername"`
	MasterPassword string `json:"masterPassword"`
	Port           int    `json:"port"`
	VPCID          string `json:"vpcId"`
	Class          string `json:"class"`
	NodeType       string `json:"nodeType"`
}

type dbView struct {
	Object  *store.Object
	Service string // RDS, DocumentDB, ElastiCache
	Spec    dbSpec
	Status  model.DBStatus
}

// Connection strings from the Mac (the published port) and from pods (the
// AWS-style address on the VPC network). The password is shown on request
// only.
func (v dbView) FromMac() string {
	return v.connection(fmt.Sprintf("127.0.0.1:%d", v.Status.HostPort), false)
}
func (v dbView) FromPods() string {
	return v.connection(fmt.Sprintf("%s:%d", v.Status.Address, v.Status.Port), false)
}
func (v dbView) WithSecret() string {
	return v.connection(fmt.Sprintf("127.0.0.1:%d", v.Status.HostPort), true)
}

func (v dbView) connection(hostPort string, secret bool) string {
	user := url.User(v.Spec.MasterUsername)
	if secret && v.Spec.MasterPassword != "" {
		user = url.UserPassword(v.Spec.MasterUsername, v.Spec.MasterPassword)
	}
	switch v.Service {
	case "RDS":
		u := url.URL{Scheme: "postgres", User: user, Host: hostPort, Path: "/" + v.Spec.DBName}
		return u.String()
	case "DocumentDB":
		u := url.URL{Scheme: "mongodb", User: user, Host: hostPort, Path: "/", RawQuery: "directConnection=true"}
		return u.String()
	default:
		return "redis://" + hostPort
	}
}

// Charts are a few key series per engine, from its exporter.
func (v dbView) Charts() []chart {
	sel := fmt.Sprintf(`{db=%q}`, v.Object.ID)
	switch v.Service {
	case "RDS":
		return []chart{
			{Title: "Connections", Query: "sum by (state) (pg_stat_activity_count" + sel + ")", Legend: "state"},
			{Title: "Transactions", Query: "sum(rate(pg_stat_database_xact_commit" + sel + "[5m]))", Unit: "/s"},
			{Title: "Database size", Query: "sum(pg_database_size_bytes" + sel + ")", Unit: "bytes"},
		}
	case "DocumentDB":
		return []chart{
			{Title: "Connections", Query: `mongodb_ss_connections{db="` + v.Object.ID + `",conn_type="current"}`},
			{Title: "Operations", Query: "sum by (legacy_op_type) (rate(mongodb_ss_opcounters" + sel + "[5m]))", Unit: "/s", Legend: "legacy_op_type"},
		}
	default:
		return []chart{
			{Title: "Clients", Query: "redis_connected_clients" + sel},
			{Title: "Commands", Query: "sum(rate(redis_commands_processed_total" + sel + "[5m]))", Unit: "/s"},
			{Title: "Memory", Query: "redis_memory_used_bytes" + sel, Unit: "bytes"},
		}
	}
}

func (c *Console) dbViews() ([]dbView, error) {
	var out []dbView
	for _, k := range databaseKinds {
		objs, err := c.Store.List(k.Kind)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			v := dbView{Object: o, Service: k.Service}
			o.DecodeSpec(&v.Spec)
			o.DecodeStatus(&v.Status)
			out = append(out, v)
		}
	}
	return out, nil
}

func (c *Console) databases(r *http.Request) (*page, error) {
	views, err := c.dbViews()
	if err != nil {
		return nil, err
	}
	return &page{Name: "databases", Title: "Databases", Nav: "databases", Data: views}, nil
}

func (c *Console) database(r *http.Request) (*page, error) {
	kind, id := r.PathValue("kind"), r.PathValue("id")
	views, err := c.dbViews()
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if v.Object.Kind == kind && v.Object.ID == id {
			events, err := c.Store.Events(store.EventFilter{Kind: kind, ID: id, Limit: 20})
			if err != nil {
				return nil, err
			}
			return &page{Name: "database", Title: v.Service + " " + id, Nav: "databases", Data: map[string]any{
				"D": v, "Events": events, "Obs": c.Observability,
				"Grafana": c.grafanaLink("cotton-databases", nil),
			}}, nil
		}
	}
	return nil, notFound("no database %s/%s", kind, id)
}
