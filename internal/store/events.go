package store

import (
	"time"
)

// Event types.
const (
	EventNormal  = "normal"
	EventWarning = "warning"
)

// Event is one line of an object's history: a change to its desired state,
// or what a reconciler made of it. A repeat of the latest event of an object
// (the same error on every retry) bumps its Count instead of adding a row.
type Event struct {
	Seq     int64
	Time    time.Time // first occurrence
	Last    time.Time // latest occurrence
	Kind    string
	ID      string
	Type    string // EventNormal or EventWarning
	Reason  string // Created, Updated, Converged, ReconcileError, ...
	Message string
	Count   int
}

// maxEvents bounds the history; older events are dropped.
const maxEvents = 5000

const eventColumns = `seq, time, last_time, kind, id, type, reason, message, count`

// Record appends an event, or counts a repeat of the object's latest one.
func (s *Store) Record(kind, id, typ, reason, message string) {
	t := now()
	res, err := s.db.Exec(`UPDATE events SET count = count + 1, last_time = ?
		WHERE seq = (SELECT MAX(seq) FROM events WHERE kind = ? AND id = ?)
		AND type = ? AND reason = ? AND message = ?`, t, kind, id, typ, reason, message)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.changed()
			return
		}
	}
	res, err = s.db.Exec(`INSERT INTO events (time, last_time, kind, id, type, reason, message) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t, t, kind, id, typ, reason, message)
	if err != nil {
		return
	}
	if seq, _ := res.LastInsertId(); seq%100 == 0 {
		s.db.Exec(`DELETE FROM events WHERE seq <= ?`, seq-maxEvents)
	}
	s.changed()
}

// EventFilter selects events. Zero values match everything.
type EventFilter struct {
	Kind  string
	ID    string
	Type  string
	Limit int // default 200
}

// Events returns matching events, newest first.
func (s *Store) Events(f EventFilter) ([]Event, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	rows, err := s.db.Query(`SELECT `+eventColumns+` FROM events
		WHERE (? = '' OR kind = ?) AND (? = '' OR id = ?) AND (? = '' OR type = ?)
		ORDER BY seq DESC LIMIT ?`, f.Kind, f.Kind, f.ID, f.ID, f.Type, f.Type, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var (
			e           Event
			first, last string
		)
		if err := rows.Scan(&e.Seq, &first, &last, &e.Kind, &e.ID, &e.Type, &e.Reason, &e.Message, &e.Count); err != nil {
			return nil, err
		}
		e.Time, _ = time.Parse(time.RFC3339Nano, first)
		e.Last, _ = time.Parse(time.RFC3339Nano, last)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Changed returns a channel closed at the next change of any kind: desired
// state, status or a new event. Watchers (the console's live updates) wait
// on it, then call it again.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.change == nil {
		s.change = make(chan struct{})
	}
	return s.change
}

func (s *Store) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.change != nil {
		close(s.change)
		s.change = nil
	}
}
