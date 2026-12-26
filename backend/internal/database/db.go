// Package database provides database connection management.
package database

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	migrate "github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"

	"github.com/at-ishikawa/langner/internal/config"
)

// Open opens a PostgreSQL connection using the provided config. Every
// connection counts the bytes it receives and traces its queries, so
// QueryStatsMiddleware can report per-request database usage.
func Open(cfg config.DatabaseConfig) (*sqlx.DB, error) {
	connConfig, err := pgx.ParseConfig(buildDSN(cfg))
	if err != nil {
		return nil, fmt.Errorf("open database connection: %w", err)
	}
	dial := connConfig.DialFunc
	connConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &countingConn{Conn: conn}, nil
	}
	connConfig.Tracer = queryTracer{}
	db := sqlx.NewDb(stdlib.OpenDB(*connConfig), "pgx")

	if cfg.MaxOpenConns > 0 {
		db.SetMaxOpenConns(cfg.MaxOpenConns)
	}
	if cfg.MaxIdleConns > 0 {
		db.SetMaxIdleConns(cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(time.Duration(cfg.ConnMaxLifetime) * time.Second)
	}

	return db, nil
}

// buildDSN constructs a PostgreSQL connection URL from the configuration.
// Defaults sslmode=disable so local Docker deployments connect without
// extra setup; cfg.TLS upgrades that to sslmode=require, and any value
// in cfg.Params takes precedence so callers can override per environment.
func buildDSN(cfg config.DatabaseConfig) string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.Username, cfg.Password),
		Host:   fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		Path:   "/" + cfg.Database,
	}
	q := u.Query()
	q.Set("sslmode", "disable")
	if cfg.TLS {
		q.Set("sslmode", "require")
	}
	// Default to pgx's unnamed-prepared-statement exec mode instead of its
	// named statement cache. The cache breaks behind transaction-pooling
	// connection poolers (e.g. PgBouncer) and after pooled server-connection
	// reuse, surfacing as `prepared statement "stmtcache_..." already exists`
	// (SQLSTATE 42P05). The exec mode keeps the extended protocol (proper
	// typing / binary results) but uses no persistent server-side statements,
	// so there is nothing to collide. Overridable via
	// database.params.default_query_exec_mode (e.g. "simple_protocol").
	q.Set("default_query_exec_mode", "exec")
	for k, v := range cfg.Params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// WithServerQueryMode returns dsn with the query exec mode the server
// connects with (default_query_exec_mode=exec, see above), so integration tests
// exercise the same argument encoding as production.
func WithServerQueryMode(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	q := u.Query()
	q.Set("default_query_exec_mode", "exec")
	u.RawQuery = q.Encode()
	return u.String()
}

// RunInTx runs fn within a database transaction.
// If fn returns an error, the transaction is rolled back; otherwise, it is committed.
func RunInTx(ctx context.Context, db *sqlx.DB, fn func(ctx context.Context, tx *sqlx.Tx) error) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	if err := fn(ctx, tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return fmt.Errorf("rollback transaction: %w (original error: %v)", rbErr, err)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// Migrate runs all pending up migrations against db, sourced from the given
// embedded filesystem. dir is the path within migrationsFS that contains the
// *.up.sql / *.down.sql files (e.g. "migrations" when the embed pattern is
// "migrations/*.sql"). Returns nil when the schema is already at the latest
// version. Idempotent.
func Migrate(db *sqlx.DB, migrationsFS fs.FS, dir string) error {
	src, err := iofs.New(migrationsFS, dir)
	if err != nil {
		return fmt.Errorf("init migration source: %w", err)
	}

	driver, err := migratepgx.WithInstance(db.DB, &migratepgx.Config{})
	if err != nil {
		return fmt.Errorf("init migration driver: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", src, "pgx5", driver)
	if err != nil {
		return fmt.Errorf("create migrator: %w", err)
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// MigrateUpAllowAhead applies pending migrations like Migrate, but treats a
// database whose recorded version is at or AHEAD of the newest migration in
// migrationsFS as success (a no-op) instead of failing.
//
// This exists ONLY for the e2e preview seed, where a SINGLE preview database is
// reused across branches/PRs. A concurrent branch that adds a later migration
// advances the shared DB past an older branch's embedded migration set, and
// golang-migrate then refuses to run on that branch with "no migration found
// for version N". The newer (additive) tables are harmless to the older
// branch's e2e, so being behind the live schema is fine. Production keeps the
// strict Migrate — this tolerance must never hide a real version gap there.
func MigrateUpAllowAhead(db *sqlx.DB, migrationsFS fs.FS, dir string) error {
	src, err := iofs.New(migrationsFS, dir)
	if err != nil {
		return fmt.Errorf("init migration source: %w", err)
	}
	driver, err := migratepgx.WithInstance(db.DB, &migratepgx.Config{})
	if err != nil {
		return fmt.Errorf("init migration driver: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "pgx5", driver)
	if err != nil {
		return fmt.Errorf("create migrator: %w", err)
	}

	maxSrc, err := maxMigrationVersion(migrationsFS, dir)
	if err != nil {
		return fmt.Errorf("scan migration versions: %w", err)
	}
	// A clean DB already at/ahead of our newest migration needs nothing applied
	// (and m.Up() would error that it can't find the DB's version in our source).
	if cur, dirty, verr := m.Version(); verr == nil && !dirty && maxSrc > 0 && cur >= maxSrc {
		return nil
	}
	// A clean DB whose version this branch's set doesn't contain (another
	// branch's migration ran on the shared preview DB, e.g. this branch has 043
	// but not the 041/042 that took the DB to 42): golang-migrate can't step
	// from an unknown version, so apply this branch's newer migrations in order.
	if cur, dirty, verr := m.Version(); verr == nil && !dirty {
		versions, err := upMigrationFiles(migrationsFS, dir)
		if err != nil {
			return fmt.Errorf("scan migration files: %w", err)
		}
		if _, known := versions[cur]; !known {
			return applyNewerMigrations(db, m, migrationsFS, dir, versions, cur)
		}
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// applyNewerMigrations runs, in version order, every up file newer than cur
// and records each version after it succeeds. The first failure stops it.
func applyNewerMigrations(db *sqlx.DB, m *migrate.Migrate, migrationsFS fs.FS, dir string, versions map[uint]string, cur uint) error {
	var pending []uint
	for v := range versions {
		if v > cur {
			pending = append(pending, v)
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i] < pending[j] })
	for _, v := range pending {
		sqlText, err := fs.ReadFile(migrationsFS, path.Join(dir, versions[v]))
		if err != nil {
			return fmt.Errorf("read migration %d: %w", v, err)
		}
		if _, err := db.Exec(string(sqlText)); err != nil {
			return fmt.Errorf("apply migration %d over version %d: %w", v, cur, err)
		}
		if err := m.Force(int(v)); err != nil {
			return fmt.Errorf("record migration %d: %w", v, err)
		}
	}
	return nil
}

// upMigrationFiles maps each version to its *.up.sql file name in dir.
func upMigrationFiles(migrationsFS fs.FS, dir string) (map[uint]string, error) {
	entries, err := fs.ReadDir(migrationsFS, dir)
	if err != nil {
		return nil, err
	}
	out := make(map[uint]string)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		prefix := name
		if i := strings.IndexFunc(name, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
			prefix = name[:i]
		}
		if n, perr := strconv.ParseUint(prefix, 10, 64); perr == nil {
			out[uint(n)] = name
		}
	}
	return out, nil
}

// maxMigrationVersion returns the highest NNN numeric prefix among the
// *.up.sql files in dir of migrationsFS (0 when there are none).
func maxMigrationVersion(migrationsFS fs.FS, dir string) (uint, error) {
	entries, err := fs.ReadDir(migrationsFS, dir)
	if err != nil {
		return 0, err
	}
	var highest uint
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		prefix := name
		if i := strings.IndexFunc(name, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
			prefix = name[:i]
		}
		n, perr := strconv.ParseUint(prefix, 10, 64)
		if perr != nil {
			continue
		}
		if uint(n) > highest {
			highest = uint(n)
		}
	}
	return highest, nil
}

// Rollback reverses the most recent `steps` applied migrations by running their
// *.down.sql, sourced from the given embedded filesystem (same dir semantics as
// Migrate). steps must be >= 1. Use it to undo an edited-in-place migration: roll
// back past it, then Migrate to re-apply the current version. Returns nil when
// there is nothing to roll back.
func Rollback(db *sqlx.DB, migrationsFS fs.FS, dir string, steps int) error {
	if steps < 1 {
		return fmt.Errorf("rollback steps must be >= 1, got %d", steps)
	}

	src, err := iofs.New(migrationsFS, dir)
	if err != nil {
		return fmt.Errorf("init migration source: %w", err)
	}

	driver, err := migratepgx.WithInstance(db.DB, &migratepgx.Config{})
	if err != nil {
		return fmt.Errorf("init migration driver: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", src, "pgx5", driver)
	if err != nil {
		return fmt.Errorf("create migrator: %w", err)
	}

	if err := m.Steps(-steps); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("roll back migrations: %w", err)
	}
	return nil
}

// BuildMultiRowInsert builds a multi-row INSERT query using PostgreSQL's
// numbered placeholder syntax ($1, $2, ...).
func BuildMultiRowInsert(table string, columns []string, rowCount int) string {
	var b strings.Builder
	b.WriteString("INSERT INTO ")
	b.WriteString(table)
	b.WriteString(" (")
	b.WriteString(strings.Join(columns, ", "))
	b.WriteString(") VALUES ")
	n := 0
	for r := 0; r < rowCount; r++ {
		if r > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('(')
		for c := 0; c < len(columns); c++ {
			if c > 0 {
				b.WriteString(", ")
			}
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		}
		b.WriteByte(')')
	}
	return b.String()
}

// MigrateTo migrates db up or down to exactly version. Used by tests that
// recreate a database as an older release left it.
func MigrateTo(db *sqlx.DB, migrationsFS fs.FS, dir string, version uint) error {
	src, err := iofs.New(migrationsFS, dir)
	if err != nil {
		return fmt.Errorf("init migration source: %w", err)
	}
	driver, err := migratepgx.WithInstance(db.DB, &migratepgx.Config{})
	if err != nil {
		return fmt.Errorf("init migration driver: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "pgx5", driver)
	if err != nil {
		return fmt.Errorf("create migrator: %w", err)
	}
	if err := m.Migrate(version); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate to %d: %w", version, err)
	}
	return nil
}
