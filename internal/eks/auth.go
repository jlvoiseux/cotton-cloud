package eks

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	authnv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The EKS token path. aws_eks_cluster_auth (and aws eks get-token) build a
// token locally: "k8s-aws-v1." + base64url(a presigned STS
// GetCallerIdentity URL that signs the x-k8s-aws-id header). Real EKS
// calls STS with it to learn the caller. Every Cotton Cloud cluster's API
// server is started with a webhook token authenticator pointing here, which
// accepts well-formed tokens and maps them to an admin identity: signatures
// and IAM are not enforced.

const tokenPrefix = "k8s-aws-v1."

// adminUsername is the identity every valid token maps to.
const adminUsername = "kubernetes-admin"

// parseToken checks a token is a well-formed EKS token and returns the
// access key it was signed with.
func parseToken(token string) (accessKey string, ok bool) {
	if !strings.HasPrefix(token, tokenPrefix) {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimPrefix(token, tokenPrefix), "="))
	if err != nil {
		return "", false
	}
	u, err := url.Parse(string(raw))
	if err != nil {
		return "", false
	}
	q := u.Query()
	if q.Get("Action") != "GetCallerIdentity" || q.Get("X-Amz-Signature") == "" {
		return "", false
	}
	if !strings.Contains(strings.ToLower(q.Get("X-Amz-SignedHeaders")), "x-k8s-aws-id") {
		return "", false
	}
	cred := q.Get("X-Amz-Credential")
	accessKey, _, _ = strings.Cut(cred, "/")
	return accessKey, accessKey != ""
}

// FixedToken is a well-formed EKS token signed by nobody, for tools on the
// Mac that cannot run aws eks get-token (Headlamp): the webhook checks a
// token's form, not its signature or age, so it never expires. accessKey
// is the identity the clusters' audit logs show.
func FixedToken(accessKey string) string {
	q := url.Values{
		"Action":              {"GetCallerIdentity"},
		"Version":             {"2011-06-15"},
		"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    {accessKey + "/20260101/us-east-1/sts/aws4_request"},
		"X-Amz-SignedHeaders": {"host;x-k8s-aws-id"},
		"X-Amz-Signature":     {"unsigned"},
	}
	u := "https://sts.us-east-1.amazonaws.com/?" + q.Encode()
	return tokenPrefix + base64.RawURLEncoding.EncodeToString([]byte(u))
}

// WebhookHandler answers the API servers' TokenReview requests.
func WebhookHandler(accountID string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var review authnv1.TokenReview
		if err := json.NewDecoder(r.Body).Decode(&review); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		token := review.Spec.Token
		review.Spec.Token = ""
		review.TypeMeta = metav1.TypeMeta{APIVersion: "authentication.k8s.io/v1", Kind: "TokenReview"}
		if accessKey, ok := parseToken(token); ok {
			review.Status.Authenticated = true
			review.Status.User = authnv1.UserInfo{
				Username: adminUsername,
				UID:      "aws-iam-authenticator:" + accountID + ":" + accessKey,
				Groups:   []string{"system:masters", "system:authenticated"},
			}
		} else {
			// Not an EKS token: let the API server try its other
			// authenticators (k3s's own client certificates).
			review.Status.Error = "not an EKS token"
			slog.Debug("token review rejected")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(review)
	})
}

// webhookKubeconfig is the kubeconfig the API server uses to reach the
// webhook on the host.
func webhookKubeconfig(url string) []byte {
	return []byte(`apiVersion: v1
kind: Config
clusters:
- name: cotton-cloud
  cluster:
    server: ` + url + `
users:
- name: kube-apiserver
  user: {}
contexts:
- name: webhook
  context:
    cluster: cotton-cloud
    user: kube-apiserver
current-context: webhook
`)
}
