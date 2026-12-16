package updates

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"services/internal/groups"
)

const maxRegistryChecks = 2048
const interactiveCheckLease = 3 * time.Minute // Outlives the review timeout; recovers after process death.

// A reservation invalidates the previous outcome before starting registry I/O.
// SQLite orders reservations across coordinators.
// A random token also fences a delayed writer if its cache row was evicted and
// recreated. Neither wall-clock ordering nor response order is used for fencing.
func (s *PublicationStore) startRegistryCheck(ctx context.Context, ref imageReference, expected *int64) (token []byte, publicationID int64, err error) {
	tx, err := s.beginRegistryWrite(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var scheduledAt time.Time
	if expected != nil {
		scheduledAt = time.Now()
	}
	token, publicationID, err = reserveRegistryCheck(ctx, tx, ref, expected, scheduledAt)
	if err == nil {
		err = trimRegistryChecks(ctx, tx)
	}
	if err == nil {
		err = tx.Commit()
	}
	return token, publicationID, err
}

func reserveRegistryCheck(ctx context.Context, tx *sql.Tx, ref imageReference, expected *int64, scheduledAt time.Time) (token []byte, publicationID int64, err error) {
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT event_id FROM publication_tags WHERE repository=? AND tag=?),0)`, ref.canonicalRepository(), ref.tag).Scan(&publicationID); err != nil {
		return nil, 0, err
	}
	if expected != nil && *expected != publicationID {
		return nil, 0, errCheckSuperseded
	}
	now := time.Now()
	interactive := scheduledAt.IsZero()
	if interactive {
		scheduledAt = now
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO registry_checks(repository,tag,token,started_at,started_event_id,interactive) VALUES(?,?,randomblob(16),?,?,?)
 ON CONFLICT(repository,tag) DO UPDATE SET token=excluded.token,started_at=excluded.started_at,started_event_id=excluded.started_event_id,interactive=excluded.interactive,event_id=0,digest='',completed_at=0
 WHERE excluded.interactive OR ((registry_checks.completed_at>=registry_checks.started_at OR registry_checks.started_event_id<>excluded.started_event_id OR registry_checks.started_at<=?) AND registry_checks.completed_at<=?)
 RETURNING token`, ref.canonicalRepository(), ref.tag, now.UnixNano(), publicationID, interactive, now.Add(-interactiveCheckLease).UnixNano(), scheduledAt.UnixNano()).Scan(&token)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, errCheckSuperseded
	}
	if err != nil {
		return nil, 0, err
	}

	return token, publicationID, nil
}

func trimRegistryChecks(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM registry_checks WHERE (repository,tag) IN
 (SELECT repository,tag FROM registry_checks ORDER BY started_at DESC, repository, tag LIMIT -1 OFFSET ?)`, maxRegistryChecks)
	return err
}

func finishRegistryCheck(ctx context.Context, db *sql.DB, ref imageReference, token []byte, publicationID int64, digest string, completedAt time.Time) (bool, error) {
	tx, err := beginRegistryWrite(ctx, db)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// A receipt received mid-flight prompts a new check; do not reconcile that
	// receipt with I/O started before it. An empty digest records a check failure.
	result, err := tx.ExecContext(ctx, `UPDATE registry_checks SET event_id=?, digest=?, completed_at=?, interactive=0
 WHERE repository=? AND tag=? AND token=? AND ?=COALESCE((SELECT event_id FROM publication_tags WHERE repository=? AND tag=?),0)`,
		publicationID, digest, completedAt.UnixNano(), ref.canonicalRepository(), ref.tag, token, publicationID, ref.canonicalRepository(), ref.tag)
	if err != nil {
		return false, err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return updated == 1, nil
}

func (s *PublicationStore) registryCheck(ctx context.Context, ref imageReference) (cachedResult, error) {
	return readRegistryCheck(ctx, s.db, ref)
}

func readRegistryCheck(ctx context.Context, q bindingQuerier, ref imageReference) (cachedResult, error) {
	var r cachedResult
	var completed int64
	var payload string
	// Older builds left the prior completion in the row when reserving a tag.
	// Ignore that completion on upgrade, including after an interrupted lookup.
	err := q.QueryRowContext(ctx, `SELECT COALESCE(t.event_id,0),
 CASE WHEN r.event_id=COALESCE(t.event_id,0) AND r.completed_at>=r.started_at THEN r.digest ELSE '' END,
 CASE WHEN r.event_id=COALESCE(t.event_id,0) AND r.completed_at>=r.started_at THEN r.completed_at ELSE 0 END, COALESCE(e.payload,''),
 COALESCE(r.completed_at<r.started_at AND r.started_event_id=COALESCE(t.event_id,0) AND r.started_at>?,0), COALESCE(r.token,x'')
 FROM (SELECT ? AS repository, ? AS tag) k
 LEFT JOIN publication_tags t ON t.repository=k.repository AND t.tag=k.tag
 LEFT JOIN registry_checks r ON r.repository=k.repository AND r.tag=k.tag
 LEFT JOIN publication_events e ON e.id=t.event_id AND r.event_id=e.id AND r.completed_at>=r.started_at AND json_extract(e.payload,'$.digest')=r.digest`, time.Now().Add(-interactiveCheckLease).UnixNano(), ref.canonicalRepository(), ref.tag).Scan(&r.publicationID, &r.digest, &completed, &payload, &r.active, &r.token)
	if err != nil {
		return cachedResult{}, err
	}
	if completed != 0 {
		r.checkedAt = time.Unix(0, completed)
	}
	if payload != "" {
		var p groups.ImagePublication
		if json.Unmarshal([]byte(payload), &p) == nil && ValidatePublication(p) == nil {
			r.publication = &p
		}
	}
	return r, nil
}

func (s *PublicationStore) beginRegistryWrite(ctx context.Context) (*sql.Tx, error) {
	return beginRegistryWrite(ctx, s.db)
}

func beginRegistryWrite(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE publication_guard SET id=id WHERE id=1`); err == nil {
		var version int
		err = tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version)
		if err == nil && version != 1 {
			err = errors.New("unsupported publication schema")
		}
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func (s *PublicationStore) initRegistryChecks() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS registry_checks (
 repository TEXT NOT NULL, tag TEXT NOT NULL, token BLOB NOT NULL, started_at INTEGER NOT NULL,
 started_event_id INTEGER NOT NULL, interactive INTEGER NOT NULL,
 event_id INTEGER NOT NULL DEFAULT 0, digest TEXT NOT NULL DEFAULT '', completed_at INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(repository,tag));
 CREATE INDEX IF NOT EXISTS registry_checks_recency ON registry_checks(started_at DESC,repository,tag);
 CREATE TABLE IF NOT EXISTS registry_poll (id INTEGER PRIMARY KEY CHECK (id=1), attempted_at INTEGER NOT NULL);
 INSERT OR IGNORE INTO registry_poll VALUES (1, 0);`)
	return err
}
