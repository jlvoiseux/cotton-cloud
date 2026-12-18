package aws

import (
	"encoding/json"
	"net/http"
)

// WriteRestJSON writes a REST-JSON response body.
func WriteRestJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		json.NewEncoder(w).Encode(body)
	}
}

// WriteRestError writes a REST-JSON error: the code in X-Amzn-ErrorType, the
// message in the body.
func WriteRestError(w http.ResponseWriter, e *Error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Amzn-Errortype", e.Code)
	w.WriteHeader(e.Status)
	json.NewEncoder(w).Encode(map[string]string{"message": e.Message})
}

// RestHandler adapts a function returning (body, error) to a handler; errors
// are mapped with codes.
func RestHandler(codes ErrorCodes, status int, fn func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := fn(r)
		if err != nil {
			WriteRestError(w, toAWSError(err, codes))
			return
		}
		WriteRestJSON(w, status, body)
	}
}

// RestNotImplemented is the fallback route of a REST service.
func RestNotImplemented(service string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		WriteRestError(w, NotImplemented(service, r.Method+" "+r.URL.Path))
	}
}
