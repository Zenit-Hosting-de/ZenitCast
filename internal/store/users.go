package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Session is a row of user_session. The cookie value itself is never
// stored, only its hash.
type Session struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	TokenHash string
	CSRFToken string
	ExpiresAt time.Time
	CreatedAt time.Time
	IP        string
	UserAgent string
}

// SetupState is the single row of setup_state.
type SetupState struct {
	CompletedAt *time.Time
	CompletedBy string
}

// Completed reports whether the first-run setup has been finished.
func (s SetupState) Completed() bool { return s.CompletedAt != nil }

// ConfigHistoryEntry is a row of config_history.
type ConfigHistoryEntry struct {
	ID        uuid.UUID       `json:"id"`
	Key       string          `json:"key"`
	Version   int             `json:"version"`
	Data      json.RawMessage `json:"data,omitempty"`
	ChangedBy string          `json:"changedBy"`
	ChangedAt time.Time       `json:"changedAt"`
	Comment   string          `json:"comment"`
}

// Secret is an encrypted value in table secret (OAuth client secrets, CLI
// tokens, ...). Encryption happens outside the store.
type Secret struct {
	ID         uuid.UUID
	Scope      string
	Name       string
	ValueEnc   []byte
	Nonce      []byte
	KeyVersion int
	CreatedAt  time.Time
}

// --- users -----------------------------------------------------------------

const userCols = `id, username, display_name, password_hash, role, active, created_at, last_login_at`

func scanUser(row pgx.Row) (*domain.User, error) {
	var u domain.User
	var role string
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &role, &u.Active, &u.CreatedAt, &u.LastLoginAt); err != nil {
		return nil, notFound(err)
	}
	u.Role = domain.Role(role)
	return &u, nil
}

// CreateUser inserts u, assigning ID and CreatedAt when unset. A duplicate
// username yields ErrConflict.
func (s *Store) CreateUser(ctx context.Context, u *domain.User) error {
	newID(&u.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO app_user (id, username, display_name, password_hash, role, active, created_at, last_login_at)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7, now()), $8)
		RETURNING created_at`,
		u.ID, u.Username, u.DisplayName, u.PasswordHash, string(u.Role), u.Active, tsOrNil(u.CreatedAt), u.LastLoginAt,
	).Scan(&u.CreatedAt))
}

// GetUser loads a user by id.
func (s *Store) GetUser(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM app_user WHERE id = $1`, id))
}

// GetUserByUsername loads a user by username (case-sensitive).
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*domain.User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM app_user WHERE username = $1`, username))
}

// ListUsers returns all users ordered by username.
func (s *Store) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := s.db.Query(ctx, `SELECT `+userCols+` FROM app_user ORDER BY username`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanUser)
}

// UpdateUser writes display name, role, active flag and password hash.
func (s *Store) UpdateUser(ctx context.Context, u *domain.User) error {
	return execOne(ctx, s.db, `
		UPDATE app_user SET display_name = $2, role = $3, active = $4, password_hash = $5 WHERE id = $1`,
		u.ID, u.DisplayName, string(u.Role), u.Active, u.PasswordHash)
}

// SetUserLastLogin records a successful login.
func (s *Store) SetUserLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	return execOne(ctx, s.db, `UPDATE app_user SET last_login_at = $2 WHERE id = $1`, id, at)
}

// DeleteUser removes a user and (by cascade) their sessions.
func (s *Store) DeleteUser(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM app_user WHERE id = $1`, id)
}

// CountUsers returns the number of user accounts (0 means setup mode).
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM app_user`).Scan(&n)
	return n, err
}

// CountActiveAdmins returns the number of active ADMIN accounts. It locks
// those rows (FOR UPDATE) so that concurrent last-admin checks in other
// transactions, possibly on other replicas, wait for this one and then see
// its result instead of both passing on a stale count.
func (s *Store) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM (
		SELECT 1 FROM app_user WHERE role = 'ADMIN' AND active ORDER BY id FOR UPDATE) a`).Scan(&n)
	return n, err
}

// --- sessions --------------------------------------------------------------

const sessionCols = `id, user_id, token_hash, csrf_token, expires_at, created_at, ip, user_agent`

func scanSession(row pgx.Row) (*Session, error) {
	var x Session
	if err := row.Scan(&x.ID, &x.UserID, &x.TokenHash, &x.CSRFToken, &x.ExpiresAt, &x.CreatedAt, &x.IP, &x.UserAgent); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// CreateSession inserts a session, assigning ID and CreatedAt when unset.
func (s *Store) CreateSession(ctx context.Context, x *Session) error {
	newID(&x.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO user_session (id, user_id, token_hash, csrf_token, expires_at, created_at, ip, user_agent)
		VALUES ($1, $2, $3, $4, $5, COALESCE($6, now()), $7, $8) RETURNING created_at`,
		x.ID, x.UserID, x.TokenHash, x.CSRFToken, x.ExpiresAt, tsOrNil(x.CreatedAt), x.IP, x.UserAgent,
	).Scan(&x.CreatedAt))
}

// GetSessionByTokenHash loads a session by token hash. Expiry is not
// checked here; compare ExpiresAt with the clock.
func (s *Store) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error) {
	return scanSession(s.db.QueryRow(ctx, `SELECT `+sessionCols+` FROM user_session WHERE token_hash = $1`, tokenHash))
}

// ExtendSession moves the expiry of a session.
func (s *Store) ExtendSession(ctx context.Context, id uuid.UUID, expiresAt time.Time) error {
	return execOne(ctx, s.db, `UPDATE user_session SET expires_at = $2 WHERE id = $1`, id, expiresAt)
}

// DeleteSession removes one session.
func (s *Store) DeleteSession(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM user_session WHERE id = $1`, id)
}

// DeleteSessionByTokenHash removes the session with the given token hash.
func (s *Store) DeleteSessionByTokenHash(ctx context.Context, tokenHash string) error {
	return execOne(ctx, s.db, `DELETE FROM user_session WHERE token_hash = $1`, tokenHash)
}

// DeleteUserSessions removes all sessions of a user and returns how many.
func (s *Store) DeleteUserSessions(ctx context.Context, userID uuid.UUID) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM user_session WHERE user_id = $1`, userID)
	return tag.RowsAffected(), err
}

// DeleteExpiredSessions removes sessions with expires_at <= now.
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM user_session WHERE expires_at <= $1`, now)
	return tag.RowsAffected(), err
}

// --- setup state -----------------------------------------------------------

// GetSetupState returns the setup state (never ErrNotFound).
func (s *Store) GetSetupState(ctx context.Context) (SetupState, error) {
	var st SetupState
	err := s.db.QueryRow(ctx, `SELECT completed_at, completed_by FROM setup_state WHERE id = 1`).Scan(&st.CompletedAt, &st.CompletedBy)
	if err == pgx.ErrNoRows {
		return SetupState{}, nil
	}
	return st, err
}

// CompleteSetup marks setup as finished. It returns ErrConflict when setup
// was already completed, so only one caller can ever succeed.
func (s *Store) CompleteSetup(ctx context.Context, by string, at time.Time) error {
	tag, err := s.db.Exec(ctx, `
		INSERT INTO setup_state (id, completed_at, completed_by) VALUES (1, $1, $2)
		ON CONFLICT (id) DO UPDATE SET completed_at = EXCLUDED.completed_at, completed_by = EXCLUDED.completed_by
		WHERE setup_state.completed_at IS NULL`, at, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// --- configuration documents ----------------------------------------------

const configCols = `key, version, data, updated_by, updated_at`

func scanConfig(row pgx.Row) (*domain.ConfigDocument, error) {
	var d domain.ConfigDocument
	if err := row.Scan(&d.Key, &d.Version, &d.Data, &d.UpdatedBy, &d.UpdatedAt); err != nil {
		return nil, notFound(err)
	}
	return &d, nil
}

// GetConfig loads the current version of a configuration document.
func (s *Store) GetConfig(ctx context.Context, key string) (*domain.ConfigDocument, error) {
	return scanConfig(s.db.QueryRow(ctx, `SELECT `+configCols+` FROM config_document WHERE key = $1`, key))
}

// ListConfigs returns all configuration documents ordered by key.
func (s *Store) ListConfigs(ctx context.Context) ([]domain.ConfigDocument, error) {
	rows, err := s.db.Query(ctx, `SELECT `+configCols+` FROM config_document ORDER BY key`)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanConfig)
}

// SaveConfig stores a new version of a configuration document and appends
// it to the history, atomically. expectedVersion is the version the caller
// edited: 0 creates the document (version 1) and fails if it exists;
// otherwise the current version must equal expectedVersion. A mismatch
// returns ErrVersionConflict. The saved document is returned.
func (s *Store) SaveConfig(ctx context.Context, key string, data json.RawMessage, expectedVersion int, by, comment string) (*domain.ConfigDocument, error) {
	var out *domain.ConfigDocument
	err := s.tx(ctx, func(q *Store) error {
		var row pgx.Row
		if expectedVersion == 0 {
			row = q.db.QueryRow(ctx, `
				INSERT INTO config_document (key, version, data, updated_by, updated_at) VALUES ($1, 1, $2, $3, now())
				ON CONFLICT (key) DO NOTHING RETURNING `+configCols, key, string(data), by)
		} else {
			row = q.db.QueryRow(ctx, `
				UPDATE config_document SET version = version + 1, data = $3, updated_by = $4, updated_at = now()
				WHERE key = $1 AND version = $2 RETURNING `+configCols, key, expectedVersion, string(data), by)
		}
		d, err := scanConfig(row)
		if err == ErrNotFound {
			return ErrVersionConflict
		}
		if err != nil {
			return err
		}
		if _, err := q.db.Exec(ctx, `
			INSERT INTO config_history (id, key, version, data, changed_by, changed_at, comment)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			uuid.New(), d.Key, d.Version, string(d.Data), by, d.UpdatedAt, comment); err != nil {
			return mapErr(err)
		}
		out = d
		return nil
	})
	return out, err
}

// EnsureConfig creates a document with version 1 if it does not exist yet
// (used to seed defaults on first start). It reports whether it was created.
func (s *Store) EnsureConfig(ctx context.Context, key string, data json.RawMessage, by string) (bool, error) {
	_, err := s.SaveConfig(ctx, key, data, 0, by, "defaults")
	if err == ErrVersionConflict {
		return false, nil
	}
	return err == nil, err
}

// ListConfigHistory returns the history of a document, newest first,
// without the data payload.
func (s *Store) ListConfigHistory(ctx context.Context, key string) ([]ConfigHistoryEntry, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, key, version, changed_by, changed_at, comment FROM config_history
		WHERE key = $1 ORDER BY version DESC`, key)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*ConfigHistoryEntry, error) {
		var e ConfigHistoryEntry
		err := r.Scan(&e.ID, &e.Key, &e.Version, &e.ChangedBy, &e.ChangedAt, &e.Comment)
		return &e, err
	})
}

// GetConfigVersion loads one historic version including its data.
func (s *Store) GetConfigVersion(ctx context.Context, key string, version int) (*ConfigHistoryEntry, error) {
	var e ConfigHistoryEntry
	err := s.db.QueryRow(ctx, `
		SELECT id, key, version, data, changed_by, changed_at, comment FROM config_history
		WHERE key = $1 AND version = $2`, key, version).
		Scan(&e.ID, &e.Key, &e.Version, &e.Data, &e.ChangedBy, &e.ChangedAt, &e.Comment)
	if err != nil {
		return nil, notFound(err)
	}
	return &e, nil
}

// --- secrets ---------------------------------------------------------------

const secretCols = `id, scope, name, value_enc, nonce, key_version, created_at`

func scanSecret(row pgx.Row) (*Secret, error) {
	var x Secret
	if err := row.Scan(&x.ID, &x.Scope, &x.Name, &x.ValueEnc, &x.Nonce, &x.KeyVersion, &x.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// PutSecret inserts or replaces the secret identified by (Scope, Name).
// ID and CreatedAt are filled from the stored row.
func (s *Store) PutSecret(ctx context.Context, x *Secret) error {
	newID(&x.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO secret (id, scope, name, value_enc, nonce, key_version) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (scope, name) DO UPDATE SET value_enc = EXCLUDED.value_enc, nonce = EXCLUDED.nonce,
			key_version = EXCLUDED.key_version
		RETURNING id, created_at`,
		x.ID, x.Scope, x.Name, x.ValueEnc, x.Nonce, x.KeyVersion).Scan(&x.ID, &x.CreatedAt))
}

// PutSecretIfAbsent inserts the secret identified by (Scope, Name) only when
// it does not exist yet. ID and CreatedAt are filled from the stored row; if a
// secret with the same (Scope, Name) already exists, ErrConflict is returned.
func (s *Store) PutSecretIfAbsent(ctx context.Context, x *Secret) error {
	newID(&x.ID)
	err := s.db.QueryRow(ctx, `
		INSERT INTO secret (id, scope, name, value_enc, nonce, key_version) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (scope, name) DO NOTHING
		RETURNING id, created_at`,
		x.ID, x.Scope, x.Name, x.ValueEnc, x.Nonce, x.KeyVersion).Scan(&x.ID, &x.CreatedAt)
	if err == pgx.ErrNoRows {
		return ErrConflict
	}
	return mapErr(err)
}

// ReplaceSecretIfUnchanged replaces the encrypted value of the secret
// (x.Scope, x.Name) only while its stored ciphertext still equals oldEnc
// (compare-and-swap, e.g. for key rotation). It returns ErrNotFound when
// the secret was changed or deleted meanwhile.
func (s *Store) ReplaceSecretIfUnchanged(ctx context.Context, x *Secret, oldEnc []byte) error {
	return execOne(ctx, s.db, `UPDATE secret SET value_enc = $3, nonce = $4, key_version = $5
		WHERE scope = $1 AND name = $2 AND value_enc = $6`,
		x.Scope, x.Name, x.ValueEnc, x.Nonce, x.KeyVersion, oldEnc)
}

// GetSecret loads a secret by scope and name.
func (s *Store) GetSecret(ctx context.Context, scope, name string) (*Secret, error) {
	return scanSecret(s.db.QueryRow(ctx, `SELECT `+secretCols+` FROM secret WHERE scope = $1 AND name = $2`, scope, name))
}

// ListSecrets returns the secrets of a scope; an empty scope lists all
// (e.g. for key rotation).
func (s *Store) ListSecrets(ctx context.Context, scope string) ([]Secret, error) {
	rows, err := s.db.Query(ctx, `SELECT `+secretCols+` FROM secret WHERE $1 = '' OR scope = $1 ORDER BY scope, name`, scope)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSecret)
}

// DeleteSecret removes a secret.
func (s *Store) DeleteSecret(ctx context.Context, scope, name string) error {
	return execOne(ctx, s.db, `DELETE FROM secret WHERE scope = $1 AND name = $2`, scope, name)
}

// --- audit -----------------------------------------------------------------

// InsertAudit appends an audit entry, assigning ID and CreatedAt when unset.
func (s *Store) InsertAudit(ctx context.Context, e *domain.AuditEntry) error {
	newID(&e.ID)
	return mapErr(s.db.QueryRow(ctx, `
		INSERT INTO audit_log (id, actor, action, target_type, target_id, details, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7, now())) RETURNING created_at`,
		e.ID, e.Actor, e.Action, e.TargetType, e.TargetID, jsonParam(e.Details), tsOrNil(e.CreatedAt)).Scan(&e.CreatedAt))
}

// ListAudit returns audit entries newest first. before (optional) pages
// backwards: only entries created strictly before it are returned.
func (s *Store) ListAudit(ctx context.Context, limit int, before *time.Time) ([]domain.AuditEntry, error) {
	return s.ListAuditBefore(ctx, limit, before, nil)
}

// ListAuditBefore is ListAudit with a keyset cursor: given the created_at
// and id of the last entry of the previous page, it also returns the
// remaining entries sharing that created_at (many entries written in one
// transaction get the same timestamp). Without beforeID it behaves like
// ListAudit.
func (s *Store) ListAuditBefore(ctx context.Context, limit int, before *time.Time, beforeID *uuid.UUID) ([]domain.AuditEntry, error) {
	// The cursor is spelled out per case so that it bounds the scan of
	// audit_log_created_idx instead of filtering every newer entry.
	where, args := "", []any{limitOr(limit, 100)}
	switch {
	case before == nil:
	case beforeID == nil:
		where, args = `WHERE created_at < $2`, append(args, *before)
	default:
		where = `WHERE created_at <= $2 AND (created_at < $2 OR id < $3)`
		args = append(args, *before, *beforeID)
	}
	rows, err := s.db.Query(ctx, `
		SELECT id, actor, action, target_type, target_id, details, created_at FROM audit_log `+where+`
		ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*domain.AuditEntry, error) {
		var e domain.AuditEntry
		err := r.Scan(&e.ID, &e.Actor, &e.Action, &e.TargetType, &e.TargetID, &e.Details, &e.CreatedAt)
		return &e, err
	})
}

// collect scans all rows with fn and returns the values.
func collect[T any](rows pgx.Rows, fn func(pgx.Row) (*T, error)) ([]T, error) {
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := fn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}
