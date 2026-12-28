package gomod

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Read is the module or workspace file at p.
func Read(p string) (*File, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return Parse(p, b)
}

// At is the directory p, as a module or workspace file in directory base writes it.
func At(base, p string) string {
	p = filepath.FromSlash(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

// Work is the workspace file the go command reads in dir under env (NAME=value lines, the last of
// a name winning): the one GOWORK names, else the nearest go.work at or above dir. "" for none.
func Work(env []string, dir string) (string, error) {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, "GOWORK="); ok {
			switch v {
			case "off":
				return "", nil
			case "":
			default:
				return v, nil
			}
			break
		}
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		f := filepath.Join(d, "go.work")
		if _, err := os.Stat(f); err == nil {
			return f, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if d == filepath.Dir(d) {
			return "", nil
		}
	}
}

// Apart is what env needs for the go command to read the module at dir: GOWORK=off where the
// workspace file it would read there does not use that module (the go command refuses its packages
// then), else nothing.
func Apart(env []string, dir string) ([]string, error) {
	w, err := Work(env, dir)
	if err != nil || w == "" {
		return nil, err
	}
	f, err := Read(w)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", w, err)
	}
	for _, u := range f.Use {
		if SameDir(At(filepath.Dir(w), u), dir) {
			return nil, nil
		}
	}
	return []string{"GOWORK=off"}, nil
}

// SameDir reports whether a and b name one directory, however each is spelled.
func SameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}
