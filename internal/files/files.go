// Package files keeps evidence on the disk under their SHA-256, so that
// equal files are stored once and damage can be found.
package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// Store is a folder with files.
type Store struct{ dir string }

// New names the folder. It is created with the first file.
func New(dir string) *Store { return &Store{dir} }

func (s *Store) path(sha string) string {
	if len(sha) != 64 {
		return filepath.Join(s.dir, "none")
	}
	return filepath.Join(s.dir, sha[:2], sha)
}

func sum(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// Put stores the content and waits until it is on the disk.
func (s *Store) Put(raw []byte) (sha string, err error) {
	sha = sum(raw)
	if _, err := s.Read(sha); err == nil {
		return sha, nil // already here and intact
	}
	target := s.path(sha)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), "new-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // does nothing after the rename
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return sha, os.Rename(tmp.Name(), target)
}

// ErrDamaged is returned when a file does not match its fingerprint.
var ErrDamaged = errors.New("the stored file is damaged")

// Read returns the content of a file and checks it.
func (s *Store) Read(sha string) ([]byte, error) {
	raw, err := os.ReadFile(s.path(sha))
	if err != nil {
		return nil, err
	}
	if sum(raw) != sha {
		return nil, ErrDamaged
	}
	return raw, nil
}
