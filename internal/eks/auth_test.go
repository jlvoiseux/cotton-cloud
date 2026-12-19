package eks

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// token builds a token the way aws_eks_cluster_auth does.
func token(query string) string {
	u := "https://sts.us-east-1.amazonaws.com/?" + query
	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(u))
}

const validQuery = "Action=GetCallerIdentity&Version=2011-06-15&X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIDEXAMPLE%2F20261219%2Fus-east-1%2Fsts%2Faws4_request&X-Amz-Date=20261219T000000Z&X-Amz-Expires=60&X-Amz-SignedHeaders=host%3Bx-k8s-aws-id&X-Amz-Signature=abc"

func TestParseToken(t *testing.T) {
	if ak, ok := parseToken(token(validQuery)); !ok || ak != "AKIDEXAMPLE" {
		t.Errorf("valid token: %q %v", ak, ok)
	}
	bad := map[string]string{
		"no prefix":          base64.RawURLEncoding.EncodeToString([]byte("https://sts/?" + validQuery)),
		"not base64":         "k8s-aws-v1.!!!",
		"other action":       token("Action=AssumeRole&X-Amz-Signature=x&X-Amz-SignedHeaders=x-k8s-aws-id&X-Amz-Credential=A/x"),
		"cluster not signed": token("Action=GetCallerIdentity&X-Amz-Signature=x&X-Amz-SignedHeaders=host&X-Amz-Credential=A/x"),
		"unsigned":           token("Action=GetCallerIdentity&X-Amz-SignedHeaders=x-k8s-aws-id&X-Amz-Credential=A/x"),
	}
	for name, tok := range bad {
		if _, ok := parseToken(tok); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFixedToken(t *testing.T) {
	if ak, ok := parseToken(FixedToken("cotton-headlamp")); !ok || ak != "cotton-headlamp" {
		t.Errorf("fixed token: %q %v", ak, ok)
	}
}

func review(t *testing.T, tok string) map[string]any {
	body, _ := json.Marshal(map[string]any{"apiVersion": "authentication.k8s.io/v1", "kind": "TokenReview", "spec": map[string]string{"token": tok}})
	rec := httptest.NewRecorder()
	WebhookHandler("123456789012").ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestWebhook(t *testing.T) {
	ok := review(t, token(validQuery))
	status := ok["status"].(map[string]any)
	if status["authenticated"] != true {
		t.Fatalf("valid token not authenticated: %v", ok)
	}
	user := status["user"].(map[string]any)
	if user["username"] != adminUsername || user["groups"].([]any)[0] != "system:masters" {
		t.Errorf("user = %v", user)
	}
	if spec := ok["spec"].(map[string]any); spec["token"] != nil && spec["token"] != "" {
		t.Error("token echoed back")
	}
	if denied := review(t, "garbage")["status"].(map[string]any); denied["authenticated"] == true {
		t.Error("garbage token authenticated")
	}
}
