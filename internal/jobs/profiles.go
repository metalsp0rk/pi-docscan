package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Profile records layer panel-managed profiles (issue #58) over the YAML
// list. The store treats doc as opaque JSON (the app layer owns its shape),
// exactly like destination snapshots on jobs rows.
//
// State semantics:
//   - present + source "yaml:<name>": an Update of a YAML profile; overlays
//     the YAML entry of that name.
//   - present + source "panel": a profile created on the panel.
//   - deleted: a tombstone; hides the YAML profile of that name (source
//     "yaml:<name>") forever, even across config edits.
const (
	ProfilePresent = "present"
	ProfileDeleted = "deleted"

	// PanelSource is the source label for profiles created on the panel.
	PanelSource = "panel"
)

// ErrProfileNotFound is returned when a profile id matches no row.
var ErrProfileNotFound = errors.New("jobs: profile not found")

// ProfileRecord is one stored profile row.
type ProfileRecord struct {
	ID        string
	Source    string // "panel" or "yaml:<name>"
	State     string // ProfilePresent / ProfileDeleted
	Doc       string // opaque JSON payload
	Name      string // display name (the store never interprets it)
	CreatedAt time.Time
}

// PutProfile inserts or replaces the row for rec.ID.
func (s *Store) PutProfile(ctx context.Context, rec ProfileRecord) error {
	if rec.ID == "" || rec.Source == "" || rec.State == "" {
		return errors.New("jobs: profile record needs id, source, and state")
	}
	if rec.State != ProfilePresent && rec.State != ProfileDeleted {
		return fmt.Errorf("jobs: profile state must be %q or %q, got %q", ProfilePresent, ProfileDeleted, rec.State)
	}
	created := rec.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	_, err := s.db.ExecContext(contextOf(ctx), `INSERT INTO profiles (id, source, state, doc, name, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET source=excluded.source, state=excluded.state, doc=excluded.doc, name=excluded.name`,
		rec.ID, rec.Source, rec.State, rec.Doc, rec.Name, formatTime(created))
	if err != nil {
		return fmt.Errorf("jobs: put profile %s: %w", rec.ID, err)
	}
	return nil
}

// DeleteProfileRecord removes the row entirely (unlike a deleted tombstone,
// which hides a YAML profile: the row must survive to keep it hidden).
func (s *Store) DeleteProfileRecord(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(contextOf(ctx), `DELETE FROM profiles WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("jobs: delete profile %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("jobs: delete profile %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrProfileNotFound, id)
	}
	return nil
}

// ProfileRecords lists every stored profile row in creation order.
func (s *Store) ProfileRecords(ctx context.Context) ([]ProfileRecord, error) {
	rows, err := s.db.QueryContext(contextOf(ctx),
		`SELECT id, source, state, doc, name, created_at FROM profiles ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("jobs: profile records: %w", err)
	}
	defer rows.Close()
	var out []ProfileRecord
	for rows.Next() {
		var (
			r       ProfileRecord
			created string
		)
		if err := rows.Scan(&r.ID, &r.Source, &r.State, &r.Doc, &r.Name, &created); err != nil {
			return nil, fmt.Errorf("jobs: profile records scan: %w", err)
		}
		if t, err := time.Parse(time.RFC3339, created); err == nil {
			r.CreatedAt = t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
