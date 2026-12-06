// Package store freezes directories. No git, no external tools.
//
// Freeze walks a directory (honouring .gitignore files), stores each file once under
// objects/<sha256>, and writes a manifest (path -> hash, mode). The manifest is stored as
// an object too; its hash is the version. A version can never change, and the same
// content always yields the same version.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
)

type Entry struct {
	Path string      `json:"path"`
	Hash string      `json:"hash"`
	Mode fs.FileMode `json:"mode"`
}

type Manifest struct {
	Entries []Entry `json:"entries"`
}

// Store is a content-addressed object directory. The zero value Store{} only computes versions.
type Store struct{ Dir string }

// Freeze stores src and returns its version. Symlinks and ignored paths are skipped.
func (s Store) Freeze(src string) (string, Manifest, error) {
	var m Manifest
	ig := &ignorer{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			ig.load(src, "")
			return nil
		}
		if ig.ignored(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			ig.load(src, rel)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // a snapshot must not point outside itself
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h, err := s.put(p)
		if err != nil {
			return err
		}
		m.Entries = append(m.Entries, Entry{Path: rel, Hash: h, Mode: info.Mode().Perm()})
		return nil
	})
	if err != nil {
		return "", m, err
	}
	sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Path < m.Entries[j].Path })
	raw, _ := json.Marshal(m)
	sum := sha256.Sum256(raw)
	v := hex.EncodeToString(sum[:])
	if s.Dir != "" {
		if err := s.write(v, raw); err != nil {
			return "", m, err
		}
	}
	return v, m, nil
}

// Version computes the version of src without storing anything (used by the Stop hook).
func Version(src string) (string, error) {
	v, _, err := Store{}.Freeze(src)
	return v, err
}

func (s Store) Manifest(version string) (Manifest, error) {
	var m Manifest
	raw, err := os.ReadFile(s.obj(version))
	if err != nil {
		return m, fmt.Errorf("unknown version %.12s", version)
	}
	return m, json.Unmarshal(raw, &m)
}

// Materialize writes a fresh copy of version into dst.
func (s Store) Materialize(version, dst string) error {
	m, err := s.Manifest(version)
	if err != nil {
		return err
	}
	for _, e := range m.Entries {
		target := filepath.Join(dst, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := copyFile(s.obj(e.Hash), target, e.Mode|0o200); err != nil {
			return err
		}
	}
	return os.MkdirAll(dst, 0o755)
}

func (s Store) obj(h string) string { return filepath.Join(s.Dir, "objects", h[:2], h[2:]) }

func (s Store) put(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if s.Dir == "" {
		return sum, nil
	}
	if _, err := os.Stat(s.obj(sum)); err == nil {
		return sum, nil // already stored
	}
	if err := os.MkdirAll(filepath.Dir(s.obj(sum)), 0o700); err != nil {
		return "", err
	}
	tmp := s.obj(sum) + ".tmp"
	if err := copyFile(p, tmp, 0o400); err != nil {
		return "", err
	}
	return sum, os.Rename(tmp, s.obj(sum))
}

func (s Store) write(h string, raw []byte) error {
	if _, err := os.Stat(s.obj(h)); err == nil {
		return nil // same content, same version: already stored
	}
	if err := os.MkdirAll(filepath.Dir(s.obj(h)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.obj(h), raw, 0o400)
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Hash of one file inside a manifest ("" if absent).
func (m Manifest) Hash(p string) string {
	p = path.Clean(filepath.ToSlash(p))
	for _, e := range m.Entries {
		if e.Path == p {
			return e.Hash
		}
	}
	return ""
}
