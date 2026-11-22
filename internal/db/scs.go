package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SessionStore implements alexedwards/scs Store on the same SQLite file.
// It does not use mattn/go-sqlite3.
type SessionStore struct {
	DB *DB
}

func (s *SessionStore) Find(token string) ([]byte, bool, error) {
	var data []byte
	var exp int64
	err := s.DB.Read().QueryRow(`SELECT data, expiry FROM sessions WHERE token = ?`, token).Scan(&data, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if time.Now().Unix() > exp {
		return nil, false, nil
	}
	return data, true, nil
}

func (s *SessionStore) Commit(token string, b []byte, expiry time.Time) error {
	return s.DB.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`
INSERT INTO sessions(token, data, expiry) VALUES(?, ?, ?)
ON CONFLICT(token) DO UPDATE SET data = excluded.data, expiry = excluded.expiry`,
			token, b, expiry.Unix())
		return err
	})
}

func (s *SessionStore) Delete(token string) error {
	return s.DB.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions WHERE token = ?`, token)
		return err
	})
}

func (s *SessionStore) DeleteExpired() error {
	return s.DB.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions WHERE expiry < ?`, time.Now().Unix())
		return err
	})
}
