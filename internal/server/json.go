package server

import (
	"encoding/json"
	"net/http"
)

// WriteJSON answers with v as JSON, for the internal /_cotton routes.
func WriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
