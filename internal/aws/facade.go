// Package aws is Cotton Cloud's AWS facade: it speaks the AWS wire protocols,
// turns requests into desired state in the store, and reports actual state
// back. It never touches Docker or k3d; reconcilers do.
package aws

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/protocol"
	"github.com/jlvoiseux/cotton-cloud/internal/metrics"
)

// Action handles one operation of a query or JSON protocol service.
type Action func(ctx context.Context, p Params) (any, error)

// QueryService is a service on the query protocol (form-encoded Action=...,
// XML responses): EC2, IAM, STS, RDS, ElastiCache.
type QueryService struct {
	Name      string // SigV4 signing name
	Namespace string // XML namespace of results (not used by EC2-style)
	EC2Style  bool   // EC2's response and error shapes differ from the rest
	Codes     ErrorCodes
	Actions   map[string]Action

	// mu runs one operation at a time: operations read, change and write
	// records, and concurrent ones (Terraform applies in parallel) would
	// lose each other's changes.
	mu sync.Mutex
}

// JSONService is a service on the JSON protocol (X-Amz-Target): ECR.
type JSONService struct {
	Name    string
	Codes   ErrorCodes
	Actions map[string]Action

	mu sync.Mutex // see QueryService
}

// RestService is a service on the REST-JSON protocol (EKS). It routes its
// own paths; WriteRestJSON and WriteRestError encode responses.
type RestService struct {
	Name    string
	Handler http.Handler

	mu sync.Mutex // see QueryService
}

type Facade struct {
	// S3Endpoint is where S3 is served; S3 requests sent to the facade get
	// an error pointing there.
	S3Endpoint string

	query map[string]*QueryService
	json  map[string]*JSONService
	rest  map[string]*RestService
	extra *http.ServeMux

	s3control http.Handler
}

// SetS3Control serves S3 Control. It signs as "s3" like S3 itself; its
// paths all start with /v20180820/.
func (f *Facade) SetS3Control(h http.Handler) { f.s3control = h }

func NewFacade() *Facade {
	return &Facade{
		query: map[string]*QueryService{},
		json:  map[string]*JSONService{},
		rest:  map[string]*RestService{},
		extra: http.NewServeMux(),
	}
}

func (f *Facade) AddQuery(s *QueryService) { f.query[s.Name] = s }
func (f *Facade) AddJSON(s *JSONService)   { f.json[s.Name] = s }
func (f *Facade) AddRest(s *RestService)   { f.rest[s.Name] = s }

// HandleInternal serves a Cotton Cloud endpoint under /_cotton/ (the EKS
// token webhook, the status API). These paths never reach AWS routing.
func (f *Facade) HandleInternal(pattern string, h http.Handler) {
	f.extra.Handle(pattern, h)
}

func (f *Facade) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_cotton/") {
		f.extra.ServeHTTP(w, r)
		return
	}
	requestID := protocol.GenerateRequestID()
	sig := protocol.ParseSigV4(r)
	service := sig.Service
	r = r.WithContext(WithAccessKey(r.Context(), sig.AccessKey))
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	operation := "unknown"
	defer func() {
		metrics.APIRequests.WithLabelValues(service, operation, strconv.Itoa(sw.status)).Inc()
	}()

	if s, ok := f.query[service]; ok {
		operation = f.serveQuery(sw, r, s, requestID)
		return
	}
	if s, ok := f.json[service]; ok {
		operation = f.serveJSON(sw, r, s, requestID)
		return
	}
	if s, ok := f.rest[service]; ok {
		sw.Header().Set("x-amzn-RequestId", requestID)
		func() {
			s.mu.Lock()
			defer s.mu.Unlock() // a panic must not hold the service
			s.Handler.ServeHTTP(sw, r)
		}()
		// The service's mux records the route it matched.
		operation = r.Pattern
		return
	}
	f.serveUnknownService(sw, r, service, requestID)
}

// statusWriter remembers the status code, for metrics.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// readOnly matches the operations that change nothing.
var readOnly = regexp.MustCompile("^(Get|List|Describe)")

// serveQuery answers a query protocol request and returns its operation.
func (f *Facade) serveQuery(w http.ResponseWriter, r *http.Request, s *QueryService, requestID string) (op string) {
	qr, err := protocol.DecodeQueryRequest(r)
	if err != nil {
		writeQueryError(w, s, &Error{Code: "MalformedQueryString", Message: err.Error(), Status: http.StatusBadRequest}, requestID)
		return "unknown"
	}
	op = qr.Action
	log := slog.With("service", s.Name, "action", qr.Action)
	if r.Method != http.MethodPost && !readOnly.MatchString(op) {
		// Any web page can make the browser send a GET; SDKs POST.
		writeQueryError(w, s, &Error{Code: "InvalidAction", Message: op + " needs a POST request", Status: http.StatusMethodNotAllowed}, requestID)
		return
	}
	action, ok := s.Actions[qr.Action]
	if !ok {
		log.Warn("not implemented")
		writeQueryError(w, s, NotImplemented(s.Name, qr.Action), requestID)
		return
	}
	result, err := s.run(r.Context(), action, Params(qr.Params))
	if err != nil {
		awsErr := toAWSError(err, s.Codes)
		log.Debug("request failed", "code", awsErr.Code, "message", awsErr.Message)
		writeQueryError(w, s, awsErr, requestID)
		return
	}
	log.Debug("request")

	var body []byte
	if s.EC2Style {
		body, err = protocol.EncodeEC2Response(qr.Action, requestID, result)
	} else {
		body, err = protocol.EncodeResultResponse(qr.Action, s.Namespace, requestID, result)
	}
	if err != nil {
		log.Error("encode response", "error", err)
		writeQueryError(w, s, &Error{Code: "InternalFailure", Message: err.Error(), Status: 500}, requestID)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	w.Write(body)
	return
}

func writeQueryError(w http.ResponseWriter, s *QueryService, e *Error, requestID string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(e.Status)
	if s.EC2Style {
		w.Write(protocol.EncodeEC2Error(e.Code, e.Message, requestID))
	} else {
		w.Write(protocol.EncodeQueryError(e.Code, e.Message, requestID))
	}
}

// serveJSON answers a JSON protocol request and returns its operation.
func (f *Facade) serveJSON(w http.ResponseWriter, r *http.Request, s *JSONService, requestID string) (op string) {
	protocol.SetJSONRequestID(w, requestID)
	jr, err := protocol.DecodeJSONRequest(r)
	if err != nil {
		protocol.EncodeJSONError(w, http.StatusBadRequest, "SerializationException", err.Error())
		return "unknown"
	}
	op = jr.Action
	log := slog.With("service", s.Name, "action", jr.Action)
	action, ok := s.Actions[jr.Action]
	if !ok {
		log.Warn("not implemented")
		e := NotImplemented(s.Name, jr.Action)
		protocol.EncodeJSONError(w, e.Status, e.Code, e.Message)
		return
	}
	result, err := runLocked(&s.mu, r.Context(), action, Params(jr.Params))
	if err != nil {
		e := toAWSError(err, s.Codes)
		log.Debug("request failed", "code", e.Code, "message", e.Message)
		protocol.EncodeJSONError(w, e.Status, e.Code, e.Message)
		return
	}
	log.Debug("request")
	if result == nil {
		result = struct{}{}
	}
	protocol.EncodeJSONResponse(w, result)
	return
}

// serveUnknownService answers a service Cotton Cloud does not serve, in the
// shape its protocol expects, so the client reports the operation.
func (f *Facade) serveUnknownService(w http.ResponseWriter, r *http.Request, service, requestID string) {
	if service == "" {
		service = "unknown"
	}
	if service == "s3" && f.s3control != nil && strings.HasPrefix(r.URL.Path, "/v20180820/") {
		f.s3control.ServeHTTP(w, r)
		return
	}
	if service == "s3" {
		e := &Error{Code: NotImplementedCode, Status: http.StatusNotImplemented,
			Message: "S3 is served by the S3 store at " + f.S3Endpoint + ", not by the Cotton Cloud API; point the s3 endpoint there"}
		protocol.EncodeS3Error(w, e.Status, e.Code, e.Message, requestID)
		return
	}
	operation := r.Method + " " + r.URL.Path
	switch {
	case r.Header.Get("X-Amz-Target") != "":
		_, op, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
		e := NotImplemented(service, op)
		slog.Warn("not implemented", "service", service, "action", op)
		protocol.EncodeJSONError(w, e.Status, e.Code, e.Message)
	case strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded"):
		if qr, err := protocol.DecodeQueryRequest(r); err == nil {
			operation = qr.Action
		}
		slog.Warn("not implemented", "service", service, "action", operation)
		writeQueryError(w, &QueryService{Name: service, EC2Style: service == "ec2"}, NotImplemented(service, operation), requestID)
	default:
		slog.Warn("not implemented", "service", service, "operation", operation)
		WriteRestError(w, NotImplemented(service, operation))
	}
}

func (s *QueryService) run(ctx context.Context, action Action, p Params) (any, error) {
	return runLocked(&s.mu, ctx, action, p)
}

// runLocked runs an action holding mu, released even if it panics.
func runLocked(mu *sync.Mutex, ctx context.Context, action Action, p Params) (any, error) {
	mu.Lock()
	defer mu.Unlock()
	return action(ctx, p)
}
