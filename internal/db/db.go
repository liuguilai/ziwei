package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
	_ "modernc.org/sqlite/vec"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB keeps one writer connection and a read-only pool on the same SQLite file.
// Writers queue on the single connection. Transactions are short and use BEGIN IMMEDIATE
// via the modernc _txlock=immediate DSN parameter.
type DB struct {
	write *sql.DB
	read  *sql.DB
	path  string
}

func Open(path string) (*DB, error) {
	writeDSN := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate", path)
	readDSN := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)", path)
	write, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)
	write.SetMaxIdleConns(1)
	write.SetConnMaxLifetime(0)
	if _, err := write.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		write.Close()
		return nil, fmt.Errorf("wal: %w", err)
	}
	if _, err := write.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		write.Close()
		return nil, err
	}
	if _, err := write.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		write.Close()
		return nil, err
	}
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		write.Close()
		return nil, err
	}
	if err := goose.Up(write, "migrations"); err != nil {
		write.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	read, err := sql.Open("sqlite", readDSN)
	if err != nil {
		write.Close()
		return nil, err
	}
	read.SetMaxOpenConns(8)
	read.SetMaxIdleConns(8)
	return &DB{write: write, read: read, path: path}, nil
}

func (d *DB) Close() error {
	err1 := d.read.Close()
	err2 := d.write.Close()
	return errors.Join(err1, err2)
}

func (d *DB) Path() string { return d.path }

func (d *DB) Read() *sql.DB { return d.read }

func (d *DB) Write() *sql.DB { return d.write }

// WithWrite runs fn inside a short BEGIN IMMEDIATE transaction.
// SQLITE_BUSY is retried. Callers must not do network, PDF, or model work inside fn.
func (d *DB) WithWrite(ctx context.Context, fn func(*sql.Tx) error) error {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		err = d.withWriteOnce(ctx, fn)
		if err == nil || !IsBusy(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(15*(attempt+1)) * time.Millisecond):
		}
	}
	return err
}

func (d *DB) withWriteOnce(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "SQLITE_BUSY") || strings.Contains(s, "database is locked")
}

func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }
