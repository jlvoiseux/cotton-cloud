package eks

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	awseks "github.com/jlvoiseux/cotton_cloud/internal/aws/eks"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// EKS Pod Identity, as EKS does it: a mutating webhook gives pods of a
// service account with an association the credential environment and a
// projected token; an agent on every node, at 169.254.170.23, trades the
// token for the role's credentials. On Cotton Cloud the webhook is served
// by Cotton Cloud over TLS, and the agent is nginx forwarding to Cotton
// Cloud's API, which checks the token with the cluster (TokenReview) and
// issues an STS session for the role.
const (
	PodIdentityAddress  = "169.254.170.23"
	PodIdentityAudience = "pods.eks.amazonaws.com"
	podIdentityTokenDir = "/var/run/secrets/pods.eks.amazonaws.com/serviceaccount"
	podIdentityToken    = "eks-pod-identity-token"
	podIdentityVolume   = "eks-pod-identity-token"
	ImagePodIdentity    = "nginx:1.29-alpine"
	podIdentityName     = "eks-pod-identity-agent"
	podIdentityWebhook  = "cotton-pod-identity-webhook"
	// PodIdentitySessionTTL is how long a pod's credentials last; SDKs
	// refresh them before they expire.
	PodIdentitySessionTTL = 6 * time.Hour
)

// PodIdentityConfig is where the cluster finds Cotton Cloud. Set once the
// servers listen.
type PodIdentityConfig struct {
	// WebhookURL is the TLS server's base URL, as cluster nodes reach it
	// (https://host.k3d.internal:<port>), and CABundle its CA.
	WebhookURL string
	CABundle   []byte
	// APIURL is the AWS API as nodes and pods reach it
	// (http://host.k3d.internal:<port>).
	APIURL string
	// S3URL is S3 as pods reach it, "" while unknown.
	S3URL  func() string
	Region string
}

func podIdentityObjects(cfg *PodIdentityConfig, cluster string) ([]any, error) {
	if cfg == nil || cfg.WebhookURL == "" {
		return nil, fmt.Errorf("the pod identity webhook is not running yet")
	}
	labels := map[string]string{"app.kubernetes.io/name": podIdentityName, "app.kubernetes.io/managed-by": "cotton-cloud"}
	nginx := fmt.Sprintf(`worker_processes 1;
events { worker_connections 256; }
http {
  access_log off;
  server {
    listen %s:80;
    location = /v1/credentials {
      proxy_pass %s/_cotton/eks/pod-identity/%s/credentials;
      proxy_set_header Authorization $http_authorization;
    }
    location / { return 404; }
  }
}
`, PodIdentityAddress, cfg.APIURL, cluster)
	cm := &corev1.ConfigMap{
		TypeMeta:   typeMeta("v1", "ConfigMap"),
		ObjectMeta: metav1.ObjectMeta{Name: podIdentityName, Namespace: "kube-system", Labels: labels},
		Data:       map[string]string{"nginx.conf": nginx},
	}
	ds := &appsv1.DaemonSet{
		TypeMeta:   typeMeta("apps/v1", "DaemonSet"),
		ObjectMeta: metav1.ObjectMeta{Name: podIdentityName, Namespace: "kube-system", Labels: labels},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"cotton.cloud/config": hash(nginx)}},
				Spec: corev1.PodSpec{
					HostNetwork:       true,
					DNSPolicy:         corev1.DNSClusterFirstWithHostNet,
					PriorityClassName: "system-node-critical",
					Tolerations:       tolerateAll,
					InitContainers: []corev1.Container{{
						Name: "link-local", Image: ImageHelper,
						// The agent's address, on the node's loopback: pods
						// reach it through the node, as on EKS.
						Command:         []string{"sh", "-c", "ip addr add " + PodIdentityAddress + "/32 dev lo 2>/dev/null || true"},
						SecurityContext: &corev1.SecurityContext{Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"NET_ADMIN"}}},
					}},
					Containers: []corev1.Container{{
						Name: "agent", Image: ImagePodIdentity,
						VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/etc/nginx/nginx.conf", SubPath: "nginx.conf"}},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("5m"), corev1.ResourceMemory: resource.MustParse("8Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("32Mi")},
						},
					}},
					Volumes: []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: podIdentityName}}}}},
				},
			},
		},
	}
	webhook := &admissionregistrationv1.MutatingWebhookConfiguration{
		TypeMeta:   typeMeta("admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration"),
		ObjectMeta: metav1.ObjectMeta{Name: podIdentityWebhook, Labels: labels},
		Webhooks: []admissionregistrationv1.MutatingWebhook{{
			Name: "pod-identity.cotton.cloud",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{
				URL: ptr(cfg.WebhookURL + "/pod-identity/" + cluster), CABundle: cfg.CABundle},
			Rules: []admissionregistrationv1.RuleWithOperations{{
				Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Create},
				Rule: admissionregistrationv1.Rule{APIGroups: []string{""}, APIVersions: []string{"v1"},
					Resources: []string{"pods"}, Scope: ptr(admissionregistrationv1.NamespacedScope)},
			}},
			// Pods start without credentials rather than not at all when
			// Cotton Cloud is down.
			FailurePolicy:           ptr(admissionregistrationv1.Ignore),
			SideEffects:             ptr(admissionregistrationv1.SideEffectClassNone),
			AdmissionReviewVersions: []string{"v1"},
			TimeoutSeconds:          ptr(int32(5)),
			NamespaceSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
				Key: "kubernetes.io/metadata.name", Operator: metav1.LabelSelectorOpNotIn, Values: []string{"kube-system"}}}},
		}},
	}
	return []any{cm, ds, webhook}, nil
}

// PodIdentityWebhook serves POST /pod-identity/{cluster}: it adds the
// credential environment to pods whose service account has an association.
func PodIdentityWebhook(st *store.Store, config func() *PodIdentityConfig) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /pod-identity/{cluster}", func(w http.ResponseWriter, r *http.Request) {
		var review admissionv1.AdmissionReview
		if err := json.NewDecoder(r.Body).Decode(&review); err != nil || review.Request == nil {
			http.Error(w, "bad admission review", http.StatusBadRequest)
			return
		}
		resp := &admissionv1.AdmissionResponse{UID: review.Request.UID, Allowed: true}
		var pod corev1.Pod
		cfg := config()
		if err := json.Unmarshal(review.Request.Object.Raw, &pod); err == nil && cfg != nil {
			sa := pod.Spec.ServiceAccountName
			if sa == "" {
				sa = "default"
			}
			if _, ok := awseks.PodIdentityRole(st, r.PathValue("cluster"), review.Request.Namespace, sa); ok {
				if patch := podIdentityPatch(&pod, cfg); len(patch) > 0 {
					b, _ := json.Marshal(patch)
					resp.Patch = b
					resp.PatchType = ptr(admissionv1.PatchTypeJSONPatch)
				}
			}
		}
		review.Response = resp
		review.Request = nil
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(review)
	})
	return mux
}

type patchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// podIdentityPatch is the JSON patch EKS's webhook applies: the
// environment, the token volume and its mount in every container. Cotton
// Cloud adds where its API is, unless the pod names its own.
func podIdentityPatch(pod *corev1.Pod, cfg *PodIdentityConfig) []patchOp {
	for _, v := range pod.Spec.Volumes {
		if v.Name == podIdentityVolume {
			return nil // already mutated
		}
	}
	env := []corev1.EnvVar{
		{Name: "AWS_STS_REGIONAL_ENDPOINTS", Value: "regional"},
		{Name: "AWS_DEFAULT_REGION", Value: cfg.Region},
		{Name: "AWS_REGION", Value: cfg.Region},
		{Name: "AWS_CONTAINER_CREDENTIALS_FULL_URI", Value: "http://" + PodIdentityAddress + "/v1/credentials"},
		{Name: "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", Value: podIdentityTokenDir + "/" + podIdentityToken},
		{Name: "AWS_ENDPOINT_URL", Value: cfg.APIURL},
	}
	if cfg.S3URL != nil {
		if s3 := cfg.S3URL(); s3 != "" {
			env = append(env, corev1.EnvVar{Name: "AWS_ENDPOINT_URL_S3", Value: s3})
		}
	}
	mount := corev1.VolumeMount{Name: podIdentityVolume, MountPath: podIdentityTokenDir, ReadOnly: true}
	var ops []patchOp
	if pod.Spec.Volumes == nil {
		ops = append(ops, patchOp{"add", "/spec/volumes", []any{}})
	}
	ops = append(ops, patchOp{"add", "/spec/volumes/-", corev1.Volume{Name: podIdentityVolume, VolumeSource: corev1.VolumeSource{
		Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
			Audience: PodIdentityAudience, ExpirationSeconds: ptr(int64(86400)), Path: podIdentityToken}}}}}}})
	for kind, containers := range map[string][]corev1.Container{"containers": pod.Spec.Containers, "initContainers": pod.Spec.InitContainers} {
		for i, c := range containers {
			base := fmt.Sprintf("/spec/%s/%d", kind, i)
			if c.Env == nil {
				ops = append(ops, patchOp{"add", base + "/env", []any{}})
			}
			for _, e := range env {
				if !hasEnv(c.Env, e.Name) {
					ops = append(ops, patchOp{"add", base + "/env/-", e})
				}
			}
			if c.VolumeMounts == nil {
				ops = append(ops, patchOp{"add", base + "/volumeMounts", []any{}})
			}
			ops = append(ops, patchOp{"add", base + "/volumeMounts/-", mount})
		}
	}
	return ops
}

func hasEnv(env []corev1.EnvVar, name string) bool {
	for _, e := range env {
		if e.Name == name {
			return true
		}
	}
	return false
}

// PodIdentityCredentials serves GET
// /_cotton/eks/pod-identity/{cluster}/credentials, the agent's upstream:
// the Authorization header is the pod's projected token.
func PodIdentityCredentials(instance string, id aws.Identity, st *store.Store, clusters runtime.Clusters) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cluster := r.PathValue("cluster")
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		fail := func(code int, msg string) {
			slog.Debug("pod identity refused", "cluster", cluster, "reason", msg)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"Message": msg})
		}
		if token == "" {
			fail(http.StatusBadRequest, "no token")
			return
		}
		kube, err := clusters.Kube(r.Context(), model.K3dClusterName(instance, cluster))
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		review, err := kube.AuthenticationV1().TokenReviews().Create(r.Context(), &authnv1.TokenReview{
			Spec: authnv1.TokenReviewSpec{Token: token, Audiences: []string{PodIdentityAudience}}}, metav1.CreateOptions{})
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		if !review.Status.Authenticated {
			fail(http.StatusUnauthorized, "token not valid: "+review.Status.Error)
			return
		}
		parts := strings.Split(review.Status.User.Username, ":")
		if len(parts) != 4 || parts[0] != "system" || parts[1] != "serviceaccount" {
			fail(http.StatusForbidden, "not a service account token")
			return
		}
		assoc, ok := awseks.PodIdentityRole(st, cluster, parts[2], parts[3])
		if !ok {
			fail(http.StatusForbidden, fmt.Sprintf("no pod identity association for %s/%s", parts[2], parts[3]))
			return
		}
		role := assoc.RoleARN
		if assoc.TargetRoleARN != "" {
			role = assoc.TargetRoleARN
		}
		pod := strings.Join(review.Status.User.Extra["authentication.kubernetes.io/pod-name"], "")
		session := "eks-" + cluster + "-" + pod
		if len(session) > 64 {
			session = session[:64]
		}
		creds, err := sts.Issue(st, role, session, "pod-identity:"+cluster, PodIdentitySessionTTL)
		if err != nil {
			fail(http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"AccessKeyId": creds.AccessKeyID, "SecretAccessKey": creds.SecretAccessKey, "Token": creds.SessionToken,
			"AccountId": id.AccountID, "Expiration": creds.Expiration.Format(time.RFC3339),
		})
	})
}
