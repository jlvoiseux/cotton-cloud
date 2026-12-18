package protocol

import (
	"fmt"
	"net/http"
)

// EncodeS3Error writes an S3-style XML error. Cotton Cloud does not serve S3
// (the S3 store does); this only tells misrouted clients where to go.
func EncodeS3Error(w http.ResponseWriter, statusCode int, code, message, requestID string) {
	SetS3RequestID(w, requestID)
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(statusCode)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<Error><Code>%s</Code><Message>%s</Message><RequestId>%s</RequestId></Error>`,
		xmlEscape(code), xmlEscape(message), requestID)
}
