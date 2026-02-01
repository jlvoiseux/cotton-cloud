package providers

import (
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

type Provider interface {
	Name() string
	HTTPHandler(store *core.Store) http.Handler
}
