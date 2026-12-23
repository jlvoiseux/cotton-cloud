//go:build e2e

package e2e

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/s3control"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
)

// The S3 store runs, the bootstrap creates the state bucket,
// and a stack keeps its state there with native locking.
func TestRemoteStateOnCottonS3(t *testing.T) {
	h := start(t)

	boot := h.copyStack("platform/bootstrap")
	h.tofu(boot, "init")
	h.tofu(boot, "apply", "-auto-approve", "-var", "s3_use_path_style=true")
	h.requireNoChanges(boot, "-var", "s3_use_path_style=true")

	h.requireChunkedUploads("city-of-stars-tfstate")

	stack := h.copyStack("tests/e2e/testdata/remote-state")
	h.tofu(stack, "init", "-backend-config=use_path_style=true")
	h.tofu(stack, "apply", "-auto-approve")
	if out := h.tofu(stack, "output", "-raw", "marker"); out != "stored remotely" {
		t.Errorf("output = %q", out)
	}
	// The state is in the bucket: a second working copy sees it.
	other := h.copyStack("tests/e2e/testdata/remote-state")
	h.tofu(other, "init", "-backend-config=use_path_style=true")
	if out := h.tofu(other, "state", "list"); !strings.Contains(out, "terraform_data.marker") {
		t.Errorf("state not shared through S3:\n%s", out)
	}
	h.tofu(stack, "destroy", "-auto-approve")

	// Emptying the bucket is the bootstrap's job in real life; force it here.
	h.tofu(boot, "destroy", "-auto-approve", "-var", "s3_use_path_style=true", "-var", "force_destroy=true")
	if left := h.managedObjects(s3control.Kind); len(left) != 0 {
		t.Errorf("bucket tags left behind: %v", left)
	}
}

// requireChunkedUploads uploads signed chunk by chunk, as SDKs do by default
// over http, through the proxy on the Mac and through the front VPCs use,
// addressing the bucket by path and by host name.
func (h *harness) requireChunkedUploads(bucket string) {
	h.t.Helper()
	front, ok := regional.Endpoint(h.app.Store, "s3-front")
	if !ok {
		h.t.Fatal("the S3 front is not up")
	}
	do := func(method, base, host, path, body string, header map[string]string) string {
		h.t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			h.t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		for k, v := range header {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			h.t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode/100 != 2 {
			h.t.Errorf("%s %s at %s: %s %s", method, path, host, resp.Status, b)
		}
		return string(b)
	}
	const signature = ";chunk-signature=0000000000000000000000000000000000000000000000000000000000000000\r\n"
	for name, c := range map[string]struct{ base, host string }{
		"proxy": {"http://" + h.app.S3Proxy.Addr(), bucket + ".localhost"},
		"front": {front.HostEndpoint, bucket + ".s3.cotton.internal"},
	} {
		key := "/chunked/" + name
		do("PUT", c.base, "", "/"+bucket+key, "5"+signature+name+"\r\n0"+signature+"\r\n", map[string]string{
			"X-Amz-Content-Sha256":         "STREAMING-AWS4-HMAC-SHA256-PAYLOAD",
			"X-Amz-Decoded-Content-Length": "5",
			"Content-Encoding":             "aws-chunked",
			"Authorization":                "AWS4-HMAC-SHA256 Credential=any/20260101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=0",
		})
		if got := do("GET", c.base, c.host, key, "", nil); got != name {
			h.t.Errorf("%s: read back %q", name, got)
		}
		do("DELETE", c.base, c.host, key, "", nil)
	}
}
