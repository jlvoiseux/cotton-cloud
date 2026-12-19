package console

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func (c *Console) eksRoutes() {
	c.mux.HandleFunc("GET /eks", c.handle(c.eksClusters))
	c.mux.HandleFunc("GET /eks/{name}", c.handle(c.eksCluster))
	c.mux.HandleFunc("GET /eks/{name}/kubeconfig", c.kubeconfig)
	c.mux.HandleFunc("POST /eks/{name}/nodegroups/{ng}/scale", c.handle(c.scaleNodegroup))
}

type clusterView struct {
	Object     *store.Object
	Spec       model.EKSClusterSpec
	Status     model.EKSClusterStatus
	Nodegroups []nodegroupView
	Addons     []*store.Object
	Nodes      int // desired nodes over all groups
}

type nodegroupView struct {
	Object *store.Object
	Spec   model.EKSNodegroupSpec
	Status model.EKSNodegroupStatus
	// HostPorts is what the group publishes on the Mac: its UDP range and
	// node 0's fixed ports, "" without any.
	HostPorts string
}

func (c *Console) clusterView(o *store.Object) (*clusterView, error) {
	v := &clusterView{Object: o}
	o.DecodeSpec(&v.Spec)
	o.DecodeStatus(&v.Status)
	ngs, err := c.Store.ListChildren(model.KindEKSNodegroup, o.ID)
	if err != nil {
		return nil, err
	}
	for _, ng := range ngs {
		nv := nodegroupView{Object: ng}
		ng.DecodeSpec(&nv.Spec)
		ng.DecodeStatus(&nv.Status)
		if p := nv.Spec.UDP; p != nil {
			first, last := p.HostRange(nv.Spec.MaxSize)
			nv.HostPorts = fmt.Sprintf("%d-%d → %d-%d", p.Start, p.Start+p.Count-1, first, last)
		}
		for _, p := range nv.Spec.Ports {
			if nv.HostPorts != "" {
				nv.HostPorts += ", "
			}
			nv.HostPorts += fmt.Sprintf("127.0.0.1:%d → %d/%s", p.Host, p.Node, p.Protocol)
		}
		v.Nodes += nv.Spec.DesiredSize
		v.Nodegroups = append(v.Nodegroups, nv)
	}
	v.Addons, err = c.Store.ListChildren(model.KindEKSAddon, o.ID)
	return v, err
}

func (c *Console) eksClusters(r *http.Request) (*page, error) {
	objs, err := c.Store.List(model.KindEKSCluster)
	if err != nil {
		return nil, err
	}
	var views []*clusterView
	for _, o := range objs {
		v, err := c.clusterView(o)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return &page{Name: "eks", Title: "EKS clusters", Nav: "eks", Data: views}, nil
}

func (c *Console) eksCluster(r *http.Request) (*page, error) {
	name := r.PathValue("name")
	o, err := c.Store.Get(model.KindEKSCluster, name)
	if err != nil {
		return nil, notFound("no cluster %s", name)
	}
	v, err := c.clusterView(o)
	if err != nil {
		return nil, err
	}
	events, err := c.Store.Events(store.EventFilter{Kind: model.KindEKSCluster, ID: name, Limit: 20})
	if err != nil {
		return nil, err
	}
	return &page{Name: "eks_cluster", Title: "Cluster " + name, Nav: "eks", Data: map[string]any{
		"C":       v,
		"Events":  events,
		"Grafana": c.grafanaLink("cotton-clusters", url.Values{"var-cluster": {name}}),
	}}, nil
}

// scaleNodegroup changes a node group's scaling through UpdateNodegroupConfig,
// as the AWS console does.
func (c *Console) scaleNodegroup(r *http.Request) (*page, error) {
	name, ng := r.PathValue("name"), r.PathValue("ng")
	var sizes [3]int32
	for i, field := range []string{"min", "desired", "max"} {
		n, err := strconv.Atoi(r.FormValue(field))
		if err != nil || n < 0 {
			return nil, badRequest("%s size must be a whole number", field)
		}
		sizes[i] = int32(n)
	}
	_, err := sdkeks.NewFromConfig(c.awsConfig()).UpdateNodegroupConfig(r.Context(), &sdkeks.UpdateNodegroupConfigInput{
		ClusterName:   sdkaws.String(name),
		NodegroupName: sdkaws.String(ng),
		ScalingConfig: &ekstypes.NodegroupScalingConfig{MinSize: &sizes[0], DesiredSize: &sizes[1], MaxSize: &sizes[2]},
	})
	if err != nil {
		return nil, badRequest("%s", apiMessage(err))
	}
	return redirect("/eks/" + url.PathEscape(name)), nil
}

// kubeconfig is what `aws eks update-kubeconfig` writes: the cluster's
// endpoint and CA, and `aws eks get-token` for credentials, with Cotton
// Cloud's API as the endpoint.
func (c *Console) kubeconfig(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	o, err := c.Store.Get(model.KindEKSCluster, name)
	if err != nil {
		c.error(w, r, notFound("no cluster %s", name))
		return
	}
	var spec model.EKSClusterSpec
	var status model.EKSClusterStatus
	o.DecodeSpec(&spec)
	o.DecodeStatus(&status)
	if status.Endpoint == "" {
		c.error(w, r, badRequest("cluster %s is not ready yet", name))
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="kubeconfig-%s.yaml"`, name))
	fmt.Fprint(w, kubeconfigYAML(spec.ARN, name, status, c.Region, c.APIURL()))
}

func kubeconfigYAML(arn, name string, status model.EKSClusterStatus, region, api string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: %[1]s
  cluster:
    server: %[3]s
    certificate-authority-data: %[4]s
contexts:
- name: %[1]s
  context:
    cluster: %[1]s
    user: %[1]s
current-context: %[1]s
users:
- name: %[1]s
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: aws
      args: [--region, %[5]s, eks, get-token, --cluster-name, %[2]s, --output, json]
      env:
      - {name: AWS_ENDPOINT_URL, value: "%[6]s"}
      - {name: AWS_ACCESS_KEY_ID, value: cotton}
      - {name: AWS_SECRET_ACCESS_KEY, value: cotton}
      interactiveMode: Never
`, arn, name, status.Endpoint, status.CAData, region, api)
}

// grafanaLink is a link to a provisioned dashboard, "" when Grafana is not
// running.
func (c *Console) grafanaLink(uid string, q url.Values) string {
	s, ok := regional.Endpoint(c.Store, "grafana")
	if !ok {
		return ""
	}
	u := s.HostEndpoint + "/d/" + uid
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// apiMessage is an AWS API error's message without the SDK's operation
// prefix.
func apiMessage(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, "api error "); i >= 0 {
		return msg[i+len("api error "):]
	}
	return msg
}
