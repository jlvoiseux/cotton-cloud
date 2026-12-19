package eks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

var testPodIdentity = &PodIdentityConfig{WebhookURL: "https://host.k3d.internal:4571", CABundle: []byte("CA"),
	APIURL: "http://host.k3d.internal:4566", Region: "us-east-1", S3URL: func() string { return "http://s3.cotton.internal:8333" }}

func associate(st *store.Store, ns, sa, role string) {
	st.Create(model.KindEKSPodIdentity, "dev/a-1", "dev", model.EKSPodIdentitySpec{Cluster: "dev", ID: "a-1", Namespace: ns, ServiceAccount: sa, RoleARN: role}, nil)
}

func admit(t *testing.T, h http.Handler, ns string, pod corev1.Pod) *admissionv1.AdmissionResponse {
	t.Helper()
	raw, _ := json.Marshal(pod)
	body, _ := json.Marshal(admissionv1.AdmissionReview{TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{UID: types.UID("u1"), Namespace: ns, Object: k8sruntime.RawExtension{Raw: raw}}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/pod-identity/dev", bytes.NewReader(body)))
	var out admissionv1.AdmissionReview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Response == nil || out.Response.UID != "u1" || !out.Response.Allowed {
		t.Fatalf("review %s: %v", rec.Body, err)
	}
	return out.Response
}

func TestPodIdentityWebhook(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	associate(st, "horde", "horde-server", "arn:aws:iam::123456789012:role/horde")
	h := PodIdentityWebhook(st, func() *PodIdentityConfig { return testPodIdentity })

	pod := corev1.Pod{Spec: corev1.PodSpec{ServiceAccountName: "horde-server",
		Containers:     []corev1.Container{{Name: "server", Env: []corev1.EnvVar{{Name: "AWS_REGION", Value: "eu-west-1"}}}, {Name: "sidecar"}},
		InitContainers: []corev1.Container{{Name: "init"}}}}
	resp := admit(t, h, "horde", pod)
	var ops []patchOp
	if err := json.Unmarshal(resp.Patch, &ops); err != nil || len(ops) == 0 {
		t.Fatalf("patch %s", resp.Patch)
	}
	// Apply the patch the way the API server would, by hand: collect what
	// each container gets.
	env := map[string]map[string]string{}
	mounts := map[string]int{}
	volumes := 0
	for _, op := range ops {
		b, _ := json.Marshal(op.Value)
		switch {
		case op.Path == "/spec/volumes/-":
			var v corev1.Volume
			json.Unmarshal(b, &v)
			if v.Projected.Sources[0].ServiceAccountToken.Audience != PodIdentityAudience {
				t.Errorf("volume %+v", v)
			}
			volumes++
		case len(op.Path) > 6 && op.Path[len(op.Path)-6:] == "/env/-":
			var e corev1.EnvVar
			json.Unmarshal(b, &e)
			if env[op.Path] == nil {
				env[op.Path] = map[string]string{}
			}
			env[op.Path][e.Name] = e.Value
		case len(op.Path) > 15 && op.Path[len(op.Path)-15:] == "/volumeMounts/-":
			mounts[op.Path]++
		}
	}
	server := env["/spec/containers/0/env/-"]
	if volumes != 1 || len(mounts) != 3 || len(env) != 3 {
		t.Errorf("volumes %d, mounts %v, env %v", volumes, mounts, env)
	}
	if _, set := server["AWS_REGION"]; set {
		t.Error("the pod's own AWS_REGION was overridden")
	}
	if server["AWS_CONTAINER_CREDENTIALS_FULL_URI"] != "http://169.254.170.23/v1/credentials" ||
		server["AWS_ENDPOINT_URL"] != "http://host.k3d.internal:4566" || server["AWS_ENDPOINT_URL_S3"] != "http://s3.cotton.internal:8333" {
		t.Errorf("env %v", server)
	}

	if resp := admit(t, h, "horde", corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "x"}}}}); resp.Patch != nil {
		t.Error("pod of the default service account mutated")
	}
	if resp := admit(t, h, "other", pod); resp.Patch != nil {
		t.Error("pod of another namespace mutated")
	}
}

func TestPodIdentityCredentials(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	defer st.Close()
	associate(st, "horde", "horde-server", "arn:aws:iam::123456789012:role/horde")
	fc := runtime.NewFakeClusters()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	fc.Cluster("t-dev").Kube.PrependReactor("create", "tokenreviews", func(a k8stesting.Action) (bool, k8sruntime.Object, error) {
		tr := a.(k8stesting.CreateAction).GetObject().(*authnv1.TokenReview)
		if tr.Spec.Audiences[0] != PodIdentityAudience {
			t.Errorf("audiences %v", tr.Spec.Audiences)
		}
		switch tr.Spec.Token {
		case "good":
			tr.Status = authnv1.TokenReviewStatus{Authenticated: true, User: authnv1.UserInfo{Username: "system:serviceaccount:horde:horde-server",
				Extra: map[string]authnv1.ExtraValue{"authentication.kubernetes.io/pod-name": {"horde-0"}}}}
		case "other-sa":
			tr.Status = authnv1.TokenReviewStatus{Authenticated: true, User: authnv1.UserInfo{Username: "system:serviceaccount:horde:default"}}
		}
		return true, tr, nil
	})
	mux := http.NewServeMux()
	mux.Handle("GET /_cotton/eks/pod-identity/{cluster}/credentials", PodIdentityCredentials("t", aws.Identity{AccountID: "123456789012"}, st, fc))
	get := func(token string) (int, map[string]string) {
		req := httptest.NewRequest("GET", "/_cotton/eks/pod-identity/dev/credentials", nil)
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]string
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, creds := get("good")
	if code != 200 || creds["AccountId"] != "123456789012" || creds["Token"] == "" {
		t.Fatalf("%d %v", code, creds)
	}
	sess, ok := sts.Lookup(st, creds["AccessKeyId"])
	if !ok || sess.RoleARN != "arn:aws:iam::123456789012:role/horde" || sess.SessionName != "eks-dev-horde-0" {
		t.Errorf("session %+v %v", sess, ok)
	}
	if code, _ := get("bad"); code != http.StatusUnauthorized {
		t.Errorf("bad token: %d", code)
	}
	if code, _ := get("other-sa"); code != http.StatusForbidden {
		t.Errorf("service account without an association: %d", code)
	}
}

func TestPodIdentityAddon(t *testing.T) {
	st, fc, r := addonFixture(t, model.AddonPodIdentity)
	ctx := context.Background()
	id := "dev/" + model.AddonPodIdentity
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	if _, err := r.Reconcile(ctx, addonObj(t, st, id)); err == nil {
		t.Error("installed without a webhook")
	}
	r.PodIdentity = testPodIdentity
	if _, err := r.Reconcile(ctx, addonObj(t, st, id)); err != nil {
		t.Fatal(err)
	}
	kube := fc.Cluster("t-dev").Kube
	wh, err := kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(ctx, podIdentityWebhook, metav1.GetOptions{})
	if err != nil || *wh.Webhooks[0].ClientConfig.URL != "https://host.k3d.internal:4571/pod-identity/dev" || string(wh.Webhooks[0].ClientConfig.CABundle) != "CA" {
		t.Errorf("webhook %+v %v", wh, err)
	}
	cm, _ := kube.CoreV1().ConfigMaps("kube-system").Get(ctx, podIdentityName, metav1.GetOptions{})
	if !bytes.Contains([]byte(cm.Data["nginx.conf"]), []byte("proxy_pass http://host.k3d.internal:4566/_cotton/eks/pod-identity/dev/credentials")) {
		t.Errorf("nginx.conf %s", cm.Data["nginx.conf"])
	}
	if _, err := kube.AppsV1().DaemonSets("kube-system").Get(ctx, podIdentityName, metav1.GetOptions{}); err != nil {
		t.Error(err)
	}
}
