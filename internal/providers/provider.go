package providers

import (
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

// Provider is the base interface for cloud providers.
type Provider interface {
	Name() string
	HTTPHandler(store *core.Store) http.Handler
}
