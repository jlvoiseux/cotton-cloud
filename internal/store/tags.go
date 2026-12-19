package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
)

// UpdateTags sets and removes tags in one transaction, so concurrent tag
// calls do not lose each other's changes, and returns the tags after.
// Tags are metadata: no reconcile is triggered.
func (s *Store) UpdateTags(kind, id string, set map[string]string, remove []string) (map[string]string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRow(`SELECT tags FROM objects WHERE kind = ? AND id = ?`, kind, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &apierr.NotFoundError{Kind: kind, ID: id}
	}
	if err != nil {
		return nil, err
	}
	tags := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &tags); err != nil {
		return nil, fmt.Errorf("tags of %s/%s: %w", kind, id, err)
	}
	if tags == nil {
		tags = map[string]string{}
	}
	for k, v := range set {
		tags[k] = v
	}
	for _, k := range remove {
		delete(tags, k)
	}
	tagsJSON, err := marshalTags(tags)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE objects SET tags = ?, updated_at = ? WHERE kind = ? AND id = ?`, tagsJSON, now(), kind, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.changed()
	return tags, nil
}
