// Package ledger is a double-entry ledger stored in SQLite.
//
// Every movement of money is a transaction whose entries sum to zero. Account
// balances are integers in the currency's minor unit. All writes go through
// Update, which runs them in one database transaction.
package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, no cgo
)

// Ledger is safe for concurrent use.
type Ledger struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (or creates) the ledger at path. Use ":memory:" for a
// throwaway in-memory ledger.
func Open(ctx context.Context, path string) (*Ledger, error) {
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	// One connection serialises every write, which makes balance checks and
	// postings atomic without row locks. It is the honest choice for SQLite;
	// a Postgres store would use SELECT ... FOR UPDATE on the accounts touched
	// instead. It also keeps a ":memory:" database alive for the process.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &Ledger{db: db, now: func() time.Time { return time.Now().UTC() }}, nil
}

func dsn(path string) string {
	pragmas := "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	if path == ":memory:" {
		return "file::memory:?" + pragmas
	}
	return "file:" + path + "?" + pragmas + "&_pragma=journal_mode(WAL)"
}

// Close closes the database.
func (l *Ledger) Close() error { return l.db.Close() }

// querier is satisfied by both *sql.DB and *sql.Tx, so read helpers work
// inside and outside a write transaction.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Tx is a unit of work. Everything done through one Tx commits or rolls back
// together.
type Tx struct {
	l  *Ledger
	tx *sql.Tx
}

// Update runs fn in a database transaction. If fn returns an error, nothing
// it wrote is kept.
func (l *Ledger) Update(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) error {
	sqlTx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(ctx, &Tx{l: l, tx: sqlTx}); err != nil {
		_ = sqlTx.Rollback()
		return err
	}
	return sqlTx.Commit()
}

const timeLayout = time.RFC3339Nano

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func parseTime(s string) (time.Time, error) { return time.Parse(timeLayout, s) }
