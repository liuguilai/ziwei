package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	_ "modernc.org/sqlite"
)

func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	data := fs.String("data", "data", "data directory")
	out := fs.String("out", "", "output directory")
	recipient := fs.String("recipient", os.Getenv("XINGXU_BACKUP_RECIPIENT"), "age recipient; optional")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		*out = filepath.Join(*data, "backups", time.Now().UTC().Format("20060102T150405Z"))
	}
	if err := os.MkdirAll(*out, 0o750); err != nil {
		return err
	}
	dbPath := filepath.Join(*data, "xingxu.db")
	snap := filepath.Join(*out, "xingxu.db")
	src, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := src.Exec(`VACUUM INTO ?`, snap); err != nil {
		// VACUUM INTO does not accept a bound parameter on all builds; use a quoted path.
		q := "'" + escapeSQL(snap) + "'"
		if _, err2 := src.Exec(`VACUUM INTO ` + q); err2 != nil {
			return fmt.Errorf("vacuum into: %w", err2)
		}
	}
	manifest := map[string]any{
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"method":     "VACUUM INTO",
		"database":   "xingxu.db",
		"note":       "SQLite snapshot plus referenced private objects. This is not a claimed RPO.",
	}
	rows, err := src.Query(`SELECT id, path, sha256, bytes FROM objects`)
	objects := []map[string]any{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, rel, sum string
			var n int
			if err := rows.Scan(&id, &rel, &sum, &n); err != nil {
				return err
			}
			srcPath := filepath.Join(*data, rel)
			dst := filepath.Join(*out, rel)
			if err := copyFile(srcPath, dst); err != nil {
				objects = append(objects, map[string]any{"id": id, "path": rel, "error": err.Error()})
				continue
			}
			objects = append(objects, map[string]any{"id": id, "path": rel, "sha256": sum, "bytes": n})
		}
	}
	manifest["objects"] = objects
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(*out, "manifest.json"), raw, 0o640); err != nil {
		return err
	}
	if *recipient != "" {
		if err := ageEncrypt(snap, snap+".age", *recipient); err != nil {
			return err
		}
		if err := os.Remove(snap); err != nil {
			return err
		}
	}
	fmt.Println(*out)
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	h := sha256.New()
	if _, err := in.Seek(0, io.SeekStart); err == nil {
		_, _ = io.Copy(h, in)
	}
	_ = hex.EncodeToString(h.Sum(nil))
	return nil
}

func ageEncrypt(src, dst, recipient string) error {
	r, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer out.Close()
	w, err := age.Encrypt(out, r)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, in); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

func escapeSQL(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\'' {
			out = append(out, '\'', '\'')
			continue
		}
		out = append(out, r)
	}
	return string(out)
}
