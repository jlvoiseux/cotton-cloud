package protocol

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
)

type S3Request struct {
	Bucket      string
	Key         string
	Action      string
	SubResource string
}

func DecodeS3Request(r *http.Request) *S3Request {
	path := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.SplitN(path, "/", 2)

	req := &S3Request{}
	if len(parts) >= 1 && parts[0] != "" {
		req.Bucket = parts[0]
	}
	if len(parts) >= 2 && parts[1] != "" {
		req.Key = parts[1]
	}

	req.Action = determineS3Action(r.Method, req.Bucket, req.Key, r.URL.Query())
	if sub := getSubResource(r.URL.Query()); sub != "" {
		req.SubResource = sub
	}

	return req
}

var bucketSubResources = []string{
	"location", "acl", "policy", "versioning", "tagging", "cors",
	"lifecycle", "logging", "replication", "encryption", "requestPayment",
	"accelerate", "object-lock",
}

func getSubResource(query map[string][]string) string {
	for _, sr := range bucketSubResources {
		if _, ok := query[sr]; ok {
			return sr
		}
	}
	return ""
}

func determineS3Action(method, bucket, key string, query map[string][]string) string {
	if bucket == "" {
		return "ListBuckets"
	}

	// Object operations
	if key != "" {
		switch method {
		case "PUT":
			return "PutObject"
		case "GET":
			return "GetObject"
		case "HEAD":
			return "HeadObject"
		case "DELETE":
			return "DeleteObject"
		}
	}

	// Bucket sub-resource operations
	if sub := getSubResource(query); sub != "" {
		switch method {
		case "GET":
			return "GetBucket" + capitalize(sub)
		case "PUT":
			return "PutBucket" + capitalize(sub)
		case "DELETE":
			return "DeleteBucket" + capitalize(sub)
		}
	}

	// List objects
	if method == "GET" {
		if _, ok := query["list-type"]; ok {
			return "ListObjectsV2"
		}
		return "ListObjectsV2"
	}

	// Bucket operations
	switch method {
	case "PUT":
		return "CreateBucket"
	case "HEAD":
		return "HeadBucket"
	case "DELETE":
		return "DeleteBucket"
	}

	return "Unknown"
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	// Handle hyphenated sub-resources like "object-lock"
	parts := strings.Split(s, "-")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

func EncodeS3XMLResponse(w http.ResponseWriter, requestID string, body any) error {
	SetS3RequestID(w, requestID)
	w.Header().Set("Content-Type", "application/xml")

	if body == nil {
		return nil
	}

	b, err := xml.Marshal(body)
	if err != nil {
		return err
	}
	w.Write([]byte(xml.Header))
	w.Write(b)
	return nil
}

func EncodeS3Error(w http.ResponseWriter, statusCode int, code, message, requestID, bucket, key string) {
	SetS3RequestID(w, requestID)
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(statusCode)
	w.Write([]byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Error><Code>%s</Code><Message>%s</Message><Resource>%s</Resource><RequestId>%s</RequestId></Error>`,
		xmlEscape(code), xmlEscape(message), xmlEscape("/"+bucket+"/"+key), requestID)))
}
