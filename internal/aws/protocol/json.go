package protocol

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type JSONRequest struct {
	Service string
	Action  string
	Params  map[string]any
}

// X-Amz-Target prefix to service name, for the JSON-protocol services Cotton
// Cloud serves.
var jsonTargetPrefixToService = map[string]string{
	"AmazonEC2ContainerRegistry_V20150921": "ecr",
}

// Service to Content-Type version, where it differs from the 1.1 default.
var serviceContentType = map[string]string{}

func DecodeJSONRequest(r *http.Request) (*JSONRequest, error) {
	target := r.Header.Get("X-Amz-Target")
	if target == "" {
		return nil, fmt.Errorf("missing X-Amz-Target header")
	}

	parts := strings.SplitN(target, ".", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid X-Amz-Target format: %s", target)
	}

	service, ok := jsonTargetPrefixToService[parts[0]]
	if !ok {
		return nil, fmt.Errorf("unknown X-Amz-Target prefix: %s", parts[0])
	}

	action := parts[1]

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}

	var params map[string]any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &params); err != nil {
			return nil, err
		}
	}
	if params == nil {
		params = make(map[string]any)
	}

	return &JSONRequest{
		Service: service,
		Action:  action,
		Params:  params,
	}, nil
}

func EncodeJSONResponse(w http.ResponseWriter, service string, body any) error {
	ct := "application/x-amz-json-1.1"
	if override, ok := serviceContentType[service]; ok {
		ct = override
	}
	w.Header().Set("Content-Type", ct)

	return json.NewEncoder(w).Encode(body)
}

func EncodeJSONError(w http.ResponseWriter, service string, statusCode int, errorType, message string) {
	ct := "application/x-amz-json-1.1"
	if override, ok := serviceContentType[service]; ok {
		ct = override
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(map[string]string{
		"__type":  errorType,
		"message": message,
	})
}

func ContentTypeForService(service string) string {
	if ct, ok := serviceContentType[service]; ok {
		return ct
	}
	return "application/x-amz-json-1.1"
}
