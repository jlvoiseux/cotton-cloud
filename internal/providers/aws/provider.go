package aws

import (
	"log/slog"
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/protocol"
	"github.com/jlvoiseux/cotton_cloud/internal/telemetry"
)

type AWSProvider struct {
	identity   *AWSIdentity
	mapperID   *mappers.Identity
	mapperMap  map[string]mappers.Mapper
}

func NewAWSProvider(accountID, region string) *AWSProvider {
	p := &AWSProvider{
		identity: NewAWSIdentity(accountID, region),
		mapperID: &mappers.Identity{
			AccountID: accountID,
			Region:    region,
			Partition: "aws",
		},
		mapperMap: make(map[string]mappers.Mapper),
	}
	return p
}

func (p *AWSProvider) Name() string {
	return "aws"
}

func (p *AWSProvider) RegisterMapper(service string, mapper mappers.Mapper) {
	p.mapperMap[service] = mapper
}

func (p *AWSProvider) HTTPHandler(store *core.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := protocol.GenerateRequestID()

		// Parse SigV4 to get service
		sigv4 := protocol.ParseSigV4(r)
		service := sigv4.Service

		// Route based on service protocol
		switch service {
		case "s3":
			p.handleS3(w, r, store, requestID)
		case "ec2":
			p.handleQuery(w, r, store, service, requestID, "ec2")
		case "iam":
			p.handleQuery(w, r, store, service, requestID, "iam")
		case "elasticloadbalancing":
			p.handleQuery(w, r, store, service, requestID, "elbv2")
		case "sts":
			p.handleQuery(w, r, store, service, requestID, "sts")
		case "monitoring":
			p.handleQuery(w, r, store, service, requestID, "monitoring")
		case "sns":
			p.handleQuery(w, r, store, service, requestID, "sns")
		case "ecs", "ecr", "dynamodb", "logs", "codebuild", "codedeploy",
			"codepipeline", "application-autoscaling":
			p.handleJSON(w, r, store, service, requestID)
		default:
			// Try JSON first (X-Amz-Target present)
			if r.Header.Get("X-Amz-Target") != "" {
				p.handleJSON(w, r, store, service, requestID)
				return
			}
			// Try query protocol
			p.handleQuery(w, r, store, service, requestID, service)
		}
	})
}

func (p *AWSProvider) handleQuery(w http.ResponseWriter, r *http.Request, store *core.Store, service, requestID, mapperKey string) {
	qr, err := protocol.DecodeQueryRequest(r)
	if err != nil {
		slog.Error("decode query request", "error", err, "service", service)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	action := qr.Action
	telemetry.SetAWSInfo(r.Context(), service, action)
	slog.Debug("aws request", "service", service, "action", action)

	mapper, ok := p.mapperMap[mapperKey]
	if !ok {
		p.sendQueryNotImplemented(w, service, action, requestID)
		return
	}

	result, err := mapper.Handle(action, qr.Params, store, p.mapperID)
	if err != nil {
		awsErr := MapCoreError(err, service)
		if service == "ec2" {
			w.Header().Set("Content-Type", "text/xml")
			w.WriteHeader(awsErr.StatusCode)
			w.Write(protocol.EncodeEC2Error(awsErr.Code, awsErr.Message, requestID))
		} else {
			w.Header().Set("Content-Type", "text/xml")
			w.WriteHeader(awsErr.StatusCode)
			w.Write(protocol.EncodeQueryError(awsErr.Code, awsErr.Message, requestID))
		}
		return
	}

	w.Header().Set("Content-Type", "text/xml")
	var resp []byte
	switch service {
	case "ec2":
		resp, err = protocol.EncodeEC2Response(action, requestID, result)
	case "iam", "sts":
		resp, err = protocol.EncodeIAMResponse(action, requestID, result)
	default:
		resp, err = protocol.EncodeResultResponse(action, requestID, result)
	}
	if err != nil {
		slog.Error("encode response", "error", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Write(resp)
}

func (p *AWSProvider) handleJSON(w http.ResponseWriter, r *http.Request, store *core.Store, service, requestID string) {
	jr, err := protocol.DecodeJSONRequest(r)
	if err != nil {
		slog.Error("decode json request", "error", err, "service", service)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	resolvedService := jr.Service
	if service == "" {
		service = resolvedService
	}
	action := jr.Action
	telemetry.SetAWSInfo(r.Context(), service, action)

	slog.Debug("aws request", "service", service, "action", action)

	protocol.SetJSONRequestID(w, requestID)

	mapper, ok := p.mapperMap[resolvedService]
	if !ok {
		protocol.EncodeJSONError(w, resolvedService, http.StatusNotImplemented, "NotImplemented", action+" is not implemented")
		return
	}

	result, err := mapper.Handle(action, jr.Params, store, p.mapperID)
	if err != nil {
		awsErr := MapCoreError(err, service)
		protocol.EncodeJSONError(w, resolvedService, awsErr.StatusCode, awsErr.Code, awsErr.Message)
		return
	}

	protocol.EncodeJSONResponse(w, resolvedService, result)
}

func (p *AWSProvider) handleS3(w http.ResponseWriter, r *http.Request, store *core.Store, requestID string) {
	s3req := protocol.DecodeS3Request(r)

	telemetry.SetAWSInfo(r.Context(), "s3", s3req.Action)
	slog.Debug("aws request", "service", "s3", "action", s3req.Action, "bucket", s3req.Bucket)

	mapper, ok := p.mapperMap["s3"]
	if !ok {
		protocol.EncodeS3Error(w, http.StatusNotImplemented, "NotImplemented", "S3 is not implemented", requestID, s3req.Bucket, s3req.Key)
		return
	}

	params := map[string]any{
		"Bucket":      s3req.Bucket,
		"Key":         s3req.Key,
		"SubResource": s3req.SubResource,
		"Request":     r,
	}

	result, err := mapper.Handle(s3req.Action, params, store, p.mapperID)
	if err != nil {
		if s3Err, ok := err.(*mappers.S3Error); ok {
			protocol.EncodeS3Error(w, s3Err.StatusCode, s3Err.Code, s3Err.Message, requestID, s3req.Bucket, s3req.Key)
			return
		}
		awsErr := MapCoreError(err, "s3")
		protocol.EncodeS3Error(w, awsErr.StatusCode, awsErr.Code, awsErr.Message, requestID, s3req.Bucket, s3req.Key)
		return
	}

	if result == nil {
		protocol.SetS3RequestID(w, requestID)
		return
	}

	// If result is []byte, write directly (for GetObject etc.)
	if b, ok := result.([]byte); ok {
		protocol.SetS3RequestID(w, requestID)
		w.Write(b)
		return
	}

	// HeadObject returns metadata as headers
	if head, ok := result.(*mappers.HeadObjectResponse); ok {
		protocol.SetS3RequestID(w, requestID)
		for k, v := range head.Metadata {
			w.Header().Set(k, v)
		}
		return
	}

	// Otherwise encode as XML
	protocol.EncodeS3XMLResponse(w, requestID, result)
}

func (p *AWSProvider) sendQueryNotImplemented(w http.ResponseWriter, service, action, requestID string) {
	if service == "ec2" {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusNotImplemented)
		w.Write(protocol.EncodeEC2Error("NotImplemented", action+" is not implemented", requestID))
	} else {
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusNotImplemented)
		w.Write(protocol.EncodeQueryError("NotImplemented", action+" is not implemented", requestID))
	}
}
