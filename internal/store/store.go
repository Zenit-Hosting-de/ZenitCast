// Package store is the PostgreSQL persistence layer of ZenitCast. It maps the
// tables of the data model (docs/ARCHITECTURE.md, section 15) to the types in
// internal/domain using hand-written queries on pgx/v5. Migrations are plain
// SQL files embedded into the binary and applied with goose.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Sentinel errors. Use errors.Is to test for them.
var (
	// ErrNotFound is returned when a requested row does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrConflict is returned when a conditional update did not match the
	// current state (e.g. status changed concurrently) or a unique
	// constraint was violated.
	ErrConflict = errors.New("store: conflict")
	// ErrVersionConflict is returned when an optimistic version check fails.
	ErrVersionConflict = errors.New("store: version conflict")
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// dbtx is the subset of pgxpool.Pool and pgx.Tx used by the queries.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Store gives access to all repositories. A Store returned by Open works on
// the pool; inside WithTx the callback receives a Store bound to the
// transaction. Store is safe for concurrent use (the transaction-bound
// variant is not).
type Store struct {
	pool *pgxpool.Pool
	db   dbtx
	inTx bool
}

// Open connects to PostgreSQL. url is a libpq-style URL or DSN; extra
// runtime parameters such as search_path may be given as URL query options.
// It does not run migrations; call Migrate for that.
func Open(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("store: parse database url: %w", err)
	}
	return OpenConfig(ctx, cfg)
}

// OpenConfig is like Open but takes a prepared pool configuration.
//
// Unless the configuration sets plan_cache_mode itself, connections use
// force_custom_plan: pgx caches prepared statements per connection, and the
// generic plan PostgreSQL may switch to after five runs cannot use indexes
// behind the optional filters ("$1 IS NULL OR col = $1") of the list
// queries. The setting is applied with SET after connecting rather than as a
// startup parameter, because connection poolers such as PgBouncer reject
// unknown startup parameters; if the SET fails the connection is kept.
//
// The SET is skipped when the URL selects another default_query_exec_mode
// (exec, cache_describe, describe_exec, simple_protocol), as recommended
// behind a transaction-pooling PgBouncer: those modes use no named prepared
// statements, so PostgreSQL plans every query for its parameters anyway, and
// a session SET would only leak to whichever server connection the pooler
// picked.
func OpenConfig(ctx context.Context, cfg *pgxpool.Config) (*Store, error) {
	_, planSet := cfg.ConnConfig.RuntimeParams["plan_cache_mode"]
	if !planSet && cfg.ConnConfig.DefaultQueryExecMode == pgx.QueryExecModeCacheStatement {
		next := cfg.AfterConnect
		cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			if next != nil {
				if err := next(ctx, conn); err != nil {
					return err
				}
			}
			_, _ = conn.Exec(ctx, "SET plan_cache_mode = force_custom_plan")
			return nil
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	return &Store{pool: pool, db: pool}, nil
}

// Close releases the connection pool. Calling Close on a transaction-bound
// Store is a no-op.
func (s *Store) Close() {
	if s.inTx || s.pool == nil {
		return
	}
	s.pool.Close()
}

// Ping checks database connectivity (used by /readyz).
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// Pool exposes the underlying pool, e.g. for LISTEN/NOTIFY or diagnostics.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Migrations returns the embedded migration files (for tooling and tests).
func Migrations() fs.FS {
	sub, _ := fs.Sub(migrationsFS, "migrations")
	return sub
}

func (s *Store) provider(ctx context.Context) (*goose.Provider, func() error, error) {
	// An own schema comes from search_path in the database URL. A schema
	// that does not exist leaves current_schema() NULL; fail with a clear
	// message instead of a "no schema has been selected" error mid-migration.
	var schema *string
	if err := s.pool.QueryRow(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return nil, nil, fmt.Errorf("store: migrations: %w", err)
	}
	if schema == nil {
		return nil, nil, errors.New("store: migrations: no schema of search_path exists; create the schema first (CREATE SCHEMA ... AUTHORIZATION ...)")
	}
	// The lock is a row in goose_lock of the current schema, kept alive by
	// a heartbeat, rather than a session advisory lock: a transaction-pooling
	// PgBouncer may run the lock and unlock statements on different server
	// connections, which would leak an advisory lock. Being per schema,
	// stores in other schemas of the same database (e.g. parallel tests) do
	// not wait for each other.
	locker, err := lock.NewPostgresTableLocker(lock.WithTableLockTimeout(time.Second, 300))
	if err != nil {
		return nil, nil, fmt.Errorf("store: migrations: %w", err)
	}
	db := stdlib.OpenDBFromPool(s.pool)
	p, err := goose.NewProvider(goose.DialectPostgres, db, Migrations(), goose.WithLocker(locker))
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("store: migrations: %w", err)
	}
	return p, db.Close, nil
}

// Migrate applies all pending migrations. It is safe to call on every start;
// concurrent callers are serialised with a lock row in the goose_lock table.
func (s *Store) Migrate(ctx context.Context) error {
	if s.inTx {
		return errors.New("store: Migrate inside a transaction")
	}
	p, closeDB, err := s.provider(ctx)
	if err != nil {
		return err
	}
	defer closeDB()
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("store: migrate up: %w", err)
	}
	return nil
}

// MigrateDownAll rolls back every migration. Intended for tests only.
func (s *Store) MigrateDownAll(ctx context.Context) error {
	p, closeDB, err := s.provider(ctx)
	if err != nil {
		return err
	}
	defer closeDB()
	if _, err := p.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("store: migrate down: %w", err)
	}
	return nil
}

// MigrateTo migrates up or down to the given version. Intended for tests of
// data migrations only.
func (s *Store) MigrateTo(ctx context.Context, version int64) error {
	p, closeDB, err := s.provider(ctx)
	if err != nil {
		return err
	}
	defer closeDB()
	cur, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("store: migrate to %d: %w", version, err)
	}
	if cur < version {
		_, err = p.UpTo(ctx, version)
	} else if cur > version {
		_, err = p.DownTo(ctx, version)
	}
	if err != nil {
		return fmt.Errorf("store: migrate to %d: %w", version, err)
	}
	return nil
}

// SchemaVersion reports the current migration version.
func (s *Store) SchemaVersion(ctx context.Context) (int64, error) {
	p, closeDB, err := s.provider(ctx)
	if err != nil {
		return 0, err
	}
	defer closeDB()
	return p.GetDBVersion(ctx)
}

// WithTx runs fn inside a transaction. The Store passed to fn is bound to
// the transaction; the transaction commits when fn returns nil and rolls
// back otherwise. Nested calls create savepoints.
func (s *Store) WithTx(ctx context.Context, fn func(q *Store) error) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(rctx)
	}()
	q := &Store{pool: s.pool, db: tx, inTx: true}
	if err := fn(q); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// tx runs fn in a transaction unless s already is transaction-bound.
func (s *Store) tx(ctx context.Context, fn func(q *Store) error) error {
	if s.inTx {
		return fn(s)
	}
	return s.WithTx(ctx, fn)
}

// --- helpers ---------------------------------------------------------------

func newID(id *uuid.UUID) {
	if *id == uuid.Nil {
		*id = uuid.New()
	}
}

// tsOrNil maps the zero time to NULL so that column defaults (now()) apply
// through COALESCE.
func tsOrNil(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// mapErr translates constraint violations into sentinel errors.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
		case "23503": // foreign_key_violation
			return fmt.Errorf("%w: %s", ErrConflict, pgErr.ConstraintName)
		}
	}
	return err
}

func execOne(ctx context.Context, db dbtx, sql string, args ...any) error {
	tag, err := db.Exec(ctx, sql, args...)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func limitOr(n, def int) int {
	if n <= 0 {
		return def
	}
	return n
}

// jsonParam encodes a raw JSON value as a query parameter; empty means NULL.
func jsonParam(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// jsonParamDef is like jsonParam but substitutes def for an empty value.
func jsonParamDef(raw []byte, def string) any {
	if len(raw) == 0 {
		return def
	}
	return string(raw)
}

func strSlice(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
