package store

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// UpdateSpecIf replaces the desired state, as UpdateSpec does, only if the
// object is still at generation. It reports false, and writes nothing,
// when another writer changed the spec since the object was read.
func (s *Store) UpdateSpecIf(kind, id string, generation int64, spec any) (bool, error) {
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`UPDATE objects SET spec = ?, generation = generation + 1, updated_at = ?
		WHERE kind = ? AND id = ? AND generation = ?`, string(specJSON), now(), kind, id, generation)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Either missing or changed: tell them apart.
		if _, err := s.Get(kind, id); err != nil {
			return false, err
		}
		return false, nil
	}
	s.Record(kind, id, EventNormal, "Updated", "desired state changed")
	s.notify(Key{kind, id})
	return true, nil
}

// mutateAttempts bounds MutateSpec's retries: writers are few (the API, the
// cluster autoscaler), so conflicts are rare.
const mutateAttempts = 10

// MutateSpec reads an object, lets fn change its spec, and writes the spec
// back unless another writer changed it meanwhile, in which case it reads
// it again and retries. An error from fn is returned as is; an unchanged
// spec is not written.
func MutateSpec[T any](s *Store, kind, id string, fn func(o *Object, spec *T) error) error {
	for range mutateAttempts {
		o, err := s.Get(kind, id)
		if err != nil {
			return err
		}
		var spec T
		if err := o.DecodeSpec(&spec); err != nil {
			return err
		}
		if err := fn(o, &spec); err != nil {
			return err
		}
		b, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		if bytes.Equal(b, o.Spec) {
			return nil
		}
		if ok, err := s.UpdateSpecIf(kind, id, o.Generation, spec); err != nil || ok {
			return err
		}
	}
	return fmt.Errorf("%s/%s: changed concurrently %d times, giving up", kind, id, mutateAttempts)
}
