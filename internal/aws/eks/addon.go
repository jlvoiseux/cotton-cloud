package eks

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func (s *service) addonRoutes(route func(string, int, func(*http.Request) (any, error))) {
	route("POST /clusters/{name}/addons", http.StatusOK, s.createAddon)
	route("GET /clusters/{name}/addons", http.StatusOK, s.listAddons)
	route("GET /clusters/{name}/addons/{addon}", http.StatusOK, s.describeAddon)
	route("DELETE /clusters/{name}/addons/{addon}", http.StatusOK, s.deleteAddon)
	route("POST /clusters/{name}/addons/{addon}/update", http.StatusOK, s.updateAddon)
	route("GET /addons/supported-versions", http.StatusOK, s.describeAddonVersions)
}

func addonStatus(o *store.Object) string {
	switch {
	case o.Deleting:
		return "DELETING"
	case o.ObservedGeneration > 0 && o.ObservedGeneration != o.Generation:
		return "UPDATING"
	case o.Phase == store.PhaseActive, o.Phase == store.PhaseStopped:
		return "ACTIVE"
	case o.Phase == store.PhaseFailed:
		return "DEGRADED"
	default:
		return "CREATING"
	}
}

func addon(o *store.Object) map[string]any {
	var spec model.EKSAddonSpec
	o.DecodeSpec(&spec)
	a := map[string]any{
		"addonName":               spec.Name,
		"clusterName":             spec.Cluster,
		"status":                  addonStatus(o),
		"addonVersion":            spec.Version,
		"health":                  map[string]any{"issues": []any{}},
		"addonArn":                spec.ARN,
		"createdAt":               spec.CreatedAt,
		"modifiedAt":              float64(o.UpdatedAt.Unix()),
		"tags":                    nonNilMap(o.Tags),
		"podIdentityAssociations": []string{},
	}
	if spec.ConfigurationValues != "" {
		a["configurationValues"] = spec.ConfigurationValues
	}
	if spec.ServiceAccountRoleARN != "" {
		a["serviceAccountRoleArn"] = spec.ServiceAccountRoleARN
	}
	return a
}

func (s *service) createAddon(r *http.Request) (any, error) {
	clusterName := r.PathValue("name")
	cluster, err := s.getCluster(clusterName)
	if err != nil {
		return nil, err
	}
	var req struct {
		AddonName               string            `json:"addonName"`
		AddonVersion            string            `json:"addonVersion"`
		ServiceAccountRoleARN   string            `json:"serviceAccountRoleArn"`
		ResolveConflicts        string            `json:"resolveConflicts"`
		ConfigurationValues     string            `json:"configurationValues"`
		Tags                    map[string]string `json:"tags"`
		PodIdentityAssociations []any             `json:"podIdentityAssociations"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	known, ok := model.Addons[req.AddonName]
	if !ok {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "add-on " + req.AddonName}
	}
	if len(req.PodIdentityAssociations) > 0 {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "add-on pod identity associations"}
	}
	if cluster.Deleting {
		return nil, inUse("Cluster " + clusterName + " is being deleted")
	}
	spec := model.EKSAddonSpec{
		ARN:                   s.id.ARN("eks", fmt.Sprintf("addon/%s/%s/%s", clusterName, req.AddonName, uuid())),
		Cluster:               clusterName,
		Name:                  req.AddonName,
		Version:               req.AddonVersion,
		ConfigurationValues:   req.ConfigurationValues,
		ServiceAccountRoleARN: req.ServiceAccountRoleARN,
		CreatedAt:             float64(time.Now().Unix()),
	}
	if spec.Version == "" {
		spec.Version = known.Version
	}
	id := clusterName + "/" + req.AddonName
	if _, err := s.store.Create(model.KindEKSAddon, id, clusterName, spec, req.Tags); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, inUse("Addon already exists.")
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindEKSAddon, id)
	return map[string]any{"addon": addon(o)}, nil
}

func (s *service) getAddon(r *http.Request) (*store.Object, error) {
	cluster, name := r.PathValue("name"), r.PathValue("addon")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	o, err := s.store.Get(model.KindEKSAddon, cluster+"/"+name)
	if err != nil {
		return nil, notFound("addon found for name: " + name)
	}
	return o, nil
}

func (s *service) describeAddon(r *http.Request) (any, error) {
	o, err := s.getAddon(r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"addon": addon(o)}, nil
}

func (s *service) listAddons(r *http.Request) (any, error) {
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	objs, err := s.store.ListChildren(model.KindEKSAddon, cluster)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, o := range objs {
		var spec model.EKSAddonSpec
		o.DecodeSpec(&spec)
		names = append(names, spec.Name)
	}
	return map[string]any{"addons": names}, nil
}

func (s *service) deleteAddon(r *http.Request) (any, error) {
	o, err := s.getAddon(r)
	if err != nil {
		return nil, err
	}
	if r.URL.Query().Get("preserve") == "true" {
		return nil, &apierr.NotImplementedError{Service: "eks", Operation: "DeleteAddon with preserve"}
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return map[string]any{"addon": addon(o)}, nil
}

func (s *service) updateAddon(r *http.Request) (any, error) {
	o, err := s.getAddon(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		AddonVersion          *string `json:"addonVersion"`
		ServiceAccountRoleARN *string `json:"serviceAccountRoleArn"`
		ConfigurationValues   *string `json:"configurationValues"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	var spec model.EKSAddonSpec
	o.DecodeSpec(&spec)
	if req.AddonVersion != nil && *req.AddonVersion != "" {
		spec.Version = *req.AddonVersion
	}
	if req.ServiceAccountRoleARN != nil {
		spec.ServiceAccountRoleARN = *req.ServiceAccountRoleARN
	}
	if req.ConfigurationValues != nil {
		spec.ConfigurationValues = *req.ConfigurationValues
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	u := doneUpdate("AddonUpdate")
	u["status"] = nodegroupUpdateStatus(o)
	return map[string]any{"update": u}, nil
}

// describeAddonVersions lists the add-ons Cotton Cloud serves, one version
// each, compatible with every supported Kubernetes version.
func (s *service) describeAddonVersions(r *http.Request) (any, error) {
	want := r.URL.Query().Get("addonName")
	var names []string
	for name := range model.Addons {
		if want == "" || want == name {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var versions []string
	for v := range model.K3sImages {
		versions = append(versions, v)
	}
	sort.Strings(versions)
	var compat []map[string]any
	for _, v := range versions {
		compat = append(compat, map[string]any{"clusterVersion": v, "defaultVersion": true, "platformVersions": []string{"*"}})
	}
	addons := []map[string]any{}
	for _, name := range names {
		addons = append(addons, map[string]any{
			"addonName": name,
			"type":      "observability",
			"owner":     "aws",
			"addonVersions": []map[string]any{{
				"addonVersion":          model.Addons[name].Version,
				"architecture":          []string{"amd64", "arm64"},
				"compatibilities":       compat,
				"requiresConfiguration": false,
			}},
		})
	}
	return map[string]any{"addons": addons}, nil
}
