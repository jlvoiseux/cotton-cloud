package eks

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Pod identity associations are real: the eks-pod-identity-agent add-on
// gives pods of the service account credentials of the role. Access
// entries are records.
func (s *service) identityRoutes(route func(string, int, func(*http.Request) (any, error))) {
	route("POST /clusters/{name}/pod-identity-associations", http.StatusOK, s.createPodIdentity)
	route("GET /clusters/{name}/pod-identity-associations", http.StatusOK, s.listPodIdentities)
	route("GET /clusters/{name}/pod-identity-associations/{id}", http.StatusOK, s.describePodIdentity)
	route("POST /clusters/{name}/pod-identity-associations/{id}", http.StatusOK, s.updatePodIdentity)
	route("DELETE /clusters/{name}/pod-identity-associations/{id}", http.StatusOK, s.deletePodIdentity)

	route("POST /clusters/{name}/access-entries", http.StatusOK, s.createAccessEntry)
	route("GET /clusters/{name}/access-entries", http.StatusOK, s.listAccessEntries)
	route("GET /clusters/{name}/access-entries/{principal}", http.StatusOK, s.describeAccessEntry)
	route("POST /clusters/{name}/access-entries/{principal}", http.StatusOK, s.updateAccessEntry)
	route("DELETE /clusters/{name}/access-entries/{principal}", http.StatusOK, s.deleteAccessEntry)
	route("POST /clusters/{name}/access-entries/{principal}/access-policies", http.StatusOK, s.associateAccessPolicy)
	route("GET /clusters/{name}/access-entries/{principal}/access-policies", http.StatusOK, s.listAssociatedAccessPolicies)
	route("DELETE /clusters/{name}/access-entries/{principal}/access-policies/{policy}", http.StatusOK, s.disassociateAccessPolicy)
	route("GET /access-policies", http.StatusOK, s.listAccessPolicies)
}

// --- pod identity associations ---

func podIdentity(o *store.Object) map[string]any {
	var spec model.EKSPodIdentitySpec
	o.DecodeSpec(&spec)
	a := map[string]any{
		"clusterName": spec.Cluster, "namespace": spec.Namespace, "serviceAccount": spec.ServiceAccount,
		"roleArn": spec.RoleARN, "associationArn": spec.ARN, "associationId": spec.ID,
		"tags": nonNilMap(o.Tags), "createdAt": spec.CreatedAt, "modifiedAt": float64(o.UpdatedAt.Unix()),
		"disableSessionTags": spec.DisableSessionTags,
	}
	if spec.TargetRoleARN != "" {
		a["targetRoleArn"] = spec.TargetRoleARN
	}
	return a
}

func (s *service) createPodIdentity(r *http.Request) (any, error) {
	clusterName := r.PathValue("name")
	cluster, err := s.getCluster(clusterName)
	if err != nil {
		return nil, err
	}
	var req struct {
		Namespace          string            `json:"namespace"`
		ServiceAccount     string            `json:"serviceAccount"`
		RoleARN            string            `json:"roleArn"`
		TargetRoleARN      string            `json:"targetRoleArn"`
		DisableSessionTags bool              `json:"disableSessionTags"`
		Tags               map[string]string `json:"tags"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.Namespace == "" || req.ServiceAccount == "" || !strings.Contains(req.RoleARN, ":role/") {
		return nil, invalid("namespace, serviceAccount and a role ARN are required")
	}
	if cluster.Deleting {
		return nil, inUse("Cluster " + clusterName + " is being deleted")
	}
	existing, err := s.store.ListChildren(model.KindEKSPodIdentity, clusterName)
	if err != nil {
		return nil, err
	}
	for _, o := range existing {
		var spec model.EKSPodIdentitySpec
		o.DecodeSpec(&spec)
		if spec.Namespace == req.Namespace && spec.ServiceAccount == req.ServiceAccount {
			return nil, inUse("Association already exists: " + spec.ID)
		}
	}
	id := "a-" + strings.ToLower(randomHex(9))[:17]
	spec := model.EKSPodIdentitySpec{
		Cluster: clusterName, ID: id, Namespace: req.Namespace, ServiceAccount: req.ServiceAccount,
		RoleARN: req.RoleARN, TargetRoleARN: req.TargetRoleARN, DisableSessionTags: req.DisableSessionTags,
		ARN:       s.id.ARN("eks", fmt.Sprintf("podidentityassociation/%s/%s", clusterName, id)),
		CreatedAt: float64(time.Now().Unix()),
	}
	o, err := s.store.Create(model.KindEKSPodIdentity, clusterName+"/"+id, clusterName, spec, req.Tags)
	if err != nil {
		return nil, err
	}
	s.store.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
	return map[string]any{"association": podIdentity(o)}, nil
}

func (s *service) getPodIdentity(r *http.Request) (*store.Object, error) {
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	o, err := s.store.Get(model.KindEKSPodIdentity, cluster+"/"+r.PathValue("id"))
	if err != nil {
		return nil, notFound("association found for ID: " + r.PathValue("id"))
	}
	return o, nil
}

func (s *service) describePodIdentity(r *http.Request) (any, error) {
	o, err := s.getPodIdentity(r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"association": podIdentity(o)}, nil
}

func (s *service) listPodIdentities(r *http.Request) (any, error) {
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	objs, err := s.store.ListChildren(model.KindEKSPodIdentity, cluster)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	list := []any{}
	for _, o := range objs {
		var spec model.EKSPodIdentitySpec
		o.DecodeSpec(&spec)
		if ns := q.Get("namespace"); ns != "" && ns != spec.Namespace {
			continue
		}
		if sa := q.Get("serviceAccount"); sa != "" && sa != spec.ServiceAccount {
			continue
		}
		list = append(list, map[string]any{
			"clusterName": spec.Cluster, "namespace": spec.Namespace, "serviceAccount": spec.ServiceAccount,
			"associationArn": spec.ARN, "associationId": spec.ID,
		})
	}
	return map[string]any{"associations": list}, nil
}

func (s *service) updatePodIdentity(r *http.Request) (any, error) {
	o, err := s.getPodIdentity(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		RoleARN            *string `json:"roleArn"`
		TargetRoleARN      *string `json:"targetRoleArn"`
		DisableSessionTags *bool   `json:"disableSessionTags"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	var spec model.EKSPodIdentitySpec
	o.DecodeSpec(&spec)
	if req.RoleARN != nil {
		spec.RoleARN = *req.RoleARN
	}
	if req.TargetRoleARN != nil {
		spec.TargetRoleARN = *req.TargetRoleARN
	}
	if req.DisableSessionTags != nil {
		spec.DisableSessionTags = *req.DisableSessionTags
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	s.store.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
	return map[string]any{"association": podIdentity(o)}, nil
}

func (s *service) deletePodIdentity(r *http.Request) (any, error) {
	o, err := s.getPodIdentity(r)
	if err != nil {
		return nil, err
	}
	out := podIdentity(o)
	return map[string]any{"association": out}, s.store.Remove(o.Kind, o.ID)
}

// PodIdentityRole is the role pods of a service account get, if any.
func PodIdentityRole(st *store.Store, cluster, namespace, serviceAccount string) (model.EKSPodIdentitySpec, bool) {
	objs, _ := st.ListChildren(model.KindEKSPodIdentity, cluster)
	for _, o := range objs {
		var spec model.EKSPodIdentitySpec
		o.DecodeSpec(&spec)
		if spec.Namespace == namespace && spec.ServiceAccount == serviceAccount {
			return spec, true
		}
	}
	return model.EKSPodIdentitySpec{}, false
}

// --- access entries ---

func accessEntry(o *store.Object) map[string]any {
	var spec model.EKSAccessEntrySpec
	o.DecodeSpec(&spec)
	groups := spec.KubernetesGroups
	if groups == nil {
		groups = []string{}
	}
	return map[string]any{
		"clusterName": spec.Cluster, "principalArn": spec.PrincipalARN, "kubernetesGroups": groups,
		"accessEntryArn": spec.ARN, "createdAt": spec.CreatedAt, "modifiedAt": float64(o.UpdatedAt.Unix()),
		"tags": nonNilMap(o.Tags), "username": spec.Username, "type": spec.Type,
	}
}

func (s *service) createAccessEntry(r *http.Request) (any, error) {
	clusterName := r.PathValue("name")
	if _, err := s.getCluster(clusterName); err != nil {
		return nil, err
	}
	var req struct {
		PrincipalARN     string            `json:"principalArn"`
		KubernetesGroups []string          `json:"kubernetesGroups"`
		Username         string            `json:"username"`
		Type             string            `json:"type"`
		Tags             map[string]string `json:"tags"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(req.PrincipalARN, "arn:") {
		return nil, invalid("principalArn must be an IAM principal ARN")
	}
	if req.Type == "" {
		req.Type = "STANDARD"
	}
	if req.Username == "" {
		req.Username = req.PrincipalARN
		if req.Type == "EC2_LINUX" || req.Type == "EC2_WINDOWS" {
			req.Username = "system:node:{{EC2PrivateDNSName}}"
		}
	}
	name := req.PrincipalARN[strings.LastIndex(req.PrincipalARN, ":")+1:]
	spec := model.EKSAccessEntrySpec{
		Cluster: clusterName, PrincipalARN: req.PrincipalARN, KubernetesGroups: req.KubernetesGroups,
		Username: req.Username, Type: req.Type, CreatedAt: float64(time.Now().Unix()),
		ARN: s.id.ARN("eks", fmt.Sprintf("access-entry/%s/%s/%s", clusterName, name, uuid())),
	}
	o, err := s.store.Create(model.KindEKSAccessEntry, clusterName+"|"+req.PrincipalARN, clusterName, spec, req.Tags)
	if err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, inUse("The specified access entry resource is already in use on this cluster.")
		}
		return nil, err
	}
	s.store.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})
	return map[string]any{"accessEntry": accessEntry(o)}, nil
}

func (s *service) getAccessEntry(r *http.Request) (*store.Object, model.EKSAccessEntrySpec, error) {
	var spec model.EKSAccessEntrySpec
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, spec, err
	}
	o, err := s.store.Get(model.KindEKSAccessEntry, cluster+"|"+r.PathValue("principal"))
	if err != nil {
		return nil, spec, notFound("access entry found for principal: " + r.PathValue("principal"))
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) describeAccessEntry(r *http.Request) (any, error) {
	o, _, err := s.getAccessEntry(r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"accessEntry": accessEntry(o)}, nil
}

func (s *service) listAccessEntries(r *http.Request) (any, error) {
	cluster := r.PathValue("name")
	if _, err := s.getCluster(cluster); err != nil {
		return nil, err
	}
	objs, err := s.store.ListChildren(model.KindEKSAccessEntry, cluster)
	if err != nil {
		return nil, err
	}
	policy := r.URL.Query().Get("associatedPolicyArn")
	list := []string{}
	for _, o := range objs {
		var spec model.EKSAccessEntrySpec
		o.DecodeSpec(&spec)
		if policy != "" && !slices.ContainsFunc(spec.Policies, func(p model.EKSAccessPolicyRef) bool { return p.PolicyARN == policy }) {
			continue
		}
		list = append(list, spec.PrincipalARN)
	}
	sort.Strings(list)
	return map[string]any{"accessEntries": list}, nil
}

func (s *service) updateAccessEntry(r *http.Request) (any, error) {
	o, spec, err := s.getAccessEntry(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		KubernetesGroups []string `json:"kubernetesGroups"`
		Username         *string  `json:"username"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.KubernetesGroups != nil {
		spec.KubernetesGroups = req.KubernetesGroups
	}
	if req.Username != nil {
		spec.Username = *req.Username
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return map[string]any{"accessEntry": accessEntry(o)}, nil
}

func (s *service) deleteAccessEntry(r *http.Request) (any, error) {
	o, _, err := s.getAccessEntry(r)
	if err != nil {
		return nil, err
	}
	return map[string]any{}, s.store.Remove(o.Kind, o.ID)
}

func policyRef(p model.EKSAccessPolicyRef) map[string]any {
	ns := p.Namespaces
	if ns == nil {
		ns = []string{}
	}
	return map[string]any{
		"policyArn":    p.PolicyARN,
		"accessScope":  map[string]any{"type": p.ScopeType, "namespaces": ns},
		"associatedAt": p.AssociatedAt, "modifiedAt": p.AssociatedAt,
	}
}

func (s *service) associateAccessPolicy(r *http.Request) (any, error) {
	o, spec, err := s.getAccessEntry(r)
	if err != nil {
		return nil, err
	}
	var req struct {
		PolicyARN   string `json:"policyArn"`
		AccessScope struct {
			Type       string   `json:"type"`
			Namespaces []string `json:"namespaces"`
		} `json:"accessScope"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	known := false
	for _, name := range model.EKSAccessPolicies {
		known = known || strings.HasSuffix(req.PolicyARN, ":cluster-access-policy/"+name)
	}
	if !known {
		return nil, invalid("unknown access policy " + req.PolicyARN)
	}
	if req.AccessScope.Type != "cluster" && req.AccessScope.Type != "namespace" {
		return nil, invalid("accessScope.type must be cluster or namespace")
	}
	ref := model.EKSAccessPolicyRef{PolicyARN: req.PolicyARN, ScopeType: req.AccessScope.Type,
		Namespaces: req.AccessScope.Namespaces, AssociatedAt: float64(time.Now().Unix())}
	spec.Policies = slices.DeleteFunc(spec.Policies, func(p model.EKSAccessPolicyRef) bool { return p.PolicyARN == req.PolicyARN })
	spec.Policies = append(spec.Policies, ref)
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	return map[string]any{"clusterName": spec.Cluster, "principalArn": spec.PrincipalARN, "associatedAccessPolicy": policyRef(ref)}, nil
}

func (s *service) listAssociatedAccessPolicies(r *http.Request) (any, error) {
	_, spec, err := s.getAccessEntry(r)
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, p := range spec.Policies {
		list = append(list, policyRef(p))
	}
	return map[string]any{"clusterName": spec.Cluster, "principalArn": spec.PrincipalARN, "associatedAccessPolicies": list}, nil
}

func (s *service) disassociateAccessPolicy(r *http.Request) (any, error) {
	o, spec, err := s.getAccessEntry(r)
	if err != nil {
		return nil, err
	}
	before := len(spec.Policies)
	spec.Policies = slices.DeleteFunc(spec.Policies, func(p model.EKSAccessPolicyRef) bool { return p.PolicyARN == r.PathValue("policy") })
	if len(spec.Policies) == before {
		return nil, notFound("access policy association for " + r.PathValue("policy"))
	}
	return map[string]any{}, s.store.UpdateSpec(o.Kind, o.ID, spec)
}

func (s *service) listAccessPolicies(r *http.Request) (any, error) {
	list := []any{}
	for _, name := range model.EKSAccessPolicies {
		list = append(list, map[string]any{"name": name, "arn": "arn:" + s.id.Partition + ":eks::aws:cluster-access-policy/" + name})
	}
	return map[string]any{"accessPolicies": list}, nil
}
