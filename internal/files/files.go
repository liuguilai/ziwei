package files

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

type Store struct {
	Root string
}

func (s *Store) Put(kind, id string, data []byte) (rel string, sum string, err error) {
	rel = filepath.Join("objects", kind, id+".bin")
	if kind == "pdf" {
		rel = filepath.Join("objects", kind, id+".pdf")
	}
	abs := filepath.Join(s.Root, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(abs, data, 0o640); err != nil {
		return "", "", err
	}
	h := sha256.Sum256(data)
	return rel, hex.EncodeToString(h[:]), nil
}

func (s *Store) Read(rel string) ([]byte, error) {
	abs := filepath.Join(s.Root, rel)
	clean := filepath.Clean(abs)
	root := filepath.Clean(s.Root) + string(os.PathSeparator)
	if clean != filepath.Clean(s.Root) && !hasPrefix(clean, root) {
		return nil, os.ErrPermission
	}
	return os.ReadFile(clean)
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
