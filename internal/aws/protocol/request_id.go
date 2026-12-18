package protocol

import (
	"crypto/rand"
	"fmt"
	"net/http"
)

func GenerateRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func SetJSONRequestID(w http.ResponseWriter, requestID string) {
	w.Header().Set("x-amzn-requestid", requestID)
}

func SetS3RequestID(w http.ResponseWriter, requestID string) {
	w.Header().Set("x-amz-request-id", requestID)
	w.Header().Set("x-amz-id-2", requestID)
}
