package mappers

import (
	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

// Identity holds AWS identity info passed to mappers. Avoids import cycle with parent aws package.
type Identity struct {
	AccountID string
	Region    string
	Partition string
}

type Mapper interface {
	Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error)
}

type MapperFunc func(action string, params map[string]any, store *core.Store, identity *Identity) (any, error)

func (f MapperFunc) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	return f(action, params, store, identity)
}
