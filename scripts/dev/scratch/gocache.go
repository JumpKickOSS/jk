package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// Go's build cache has no size limit: a go command deletes what was not used for five days, once a
// day, whatever is left (cmd/go/internal/cache, Trim). A day of test runs here writes tens of
// gigabytes, and the cache was found at 405 GB. "gocache" keeps it under a size, oldest use first.
const (
	goCacheGiB = 40
	// goCacheSpared is how recently used an entry must be to stay, whatever the size: a running go
	// command has looked it up and is about to read it. Go notes a use to the hour.
	goCacheSpared = 3 * time.Hour
)

// goCacheDir is the build cache of the go on PATH.
func goCacheDir() (string, error) {
	b, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOCACHE: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

func (h *host) goCache(args []string, out io.Writer) error {
	f := flag.NewFlagSet("gocache", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	gib := f.Int64("max", goCacheGiB, "")
	if err := f.Parse(args); err != nil || f.NArg() > 0 || *gib < 1 {
		return errors.New(usage)
	}
	dir, err := goCacheDir()
	if err != nil {
		return err
	}
	return h.trimGoCache(dir, *gib<<30, out)
}

// trimGoCache deletes the entries of the Go build cache dir longest without use until the rest
// takes limit bytes or less. Only what Go itself names an entry is looked at: <2 hex>/<64 hex>-a or
// -d. An entry whose other half went is a miss to Go, which builds it again.
func (h *host) trimGoCache(dir string, limit int64, out io.Writer) error {
	if _, err := os.Stat(filepath.Join(dir, "trim.txt")); err != nil {
		if entries, rerr := os.ReadDir(dir); errors.Is(rerr, fs.ErrNotExist) || rerr == nil && len(entries) == 0 {
			fmt.Fprintf(out, "%s is empty\n", dir)
			return nil
		}
		return fmt.Errorf("%s is no Go build cache (no trim.txt): nothing is deleted", dir)
	}
	type entry struct {
		path string
		size int64
		used time.Time
	}
	var entries []entry
	var total int64
	for i := range 256 {
		sub := filepath.Join(dir, fmt.Sprintf("%02x", i))
		if fi, err := os.Lstat(sub); err != nil || !fi.IsDir() {
			continue
		}
		list, err := os.ReadDir(sub)
		if err != nil {
			return err
		}
		for _, d := range list {
			if !goCacheEntry(d.Name()) {
				continue
			}
			fi, err := d.Info()
			if err != nil || !fi.Mode().IsRegular() {
				continue // gone meanwhile, or no file of Go's
			}
			e := entry{filepath.Join(sub, d.Name()), osfile.DiskBytes(fi), fi.ModTime()}
			entries, total = append(entries, e), total+e.size
		}
	}
	before := total
	slices.SortFunc(entries, func(a, b entry) int { return a.used.Compare(b.used) })
	spared := h.now().Add(-goCacheSpared)
	gone := 0
	for _, e := range entries {
		if total <= limit || e.used.After(spared) {
			break
		}
		if err := os.Remove(e.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			continue // Windows refuses a file that is open; the next one will do
		}
		total -= e.size
		gone++
	}
	fmt.Fprintf(out, "%s: %s, limit %s, %d entries deleted, %s left\n", dir, size(before), size(limit), gone, size(total))
	if total > limit {
		fmt.Fprintf(out, "the rest was used in the last %s and stays\n", ago(goCacheSpared))
	}
	return nil
}

func goCacheEntry(name string) bool {
	id, kind, ok := strings.Cut(name, "-")
	return ok && (kind == "a" || kind == "d") && len(id) == 64 && strings.Trim(id, "0123456789abcdef") == ""
}
