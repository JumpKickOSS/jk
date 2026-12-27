package trust

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
)

// list is one trust file: a `<key> = [ "…", … ]` array of quoted strings, one or more per line,
// # comments. head is the comment jk writes above it.
type list struct {
	file, key, head string
	entries         []string
}

// load reads the list's file (empty when there is none).
func (l *list) load() error {
	b, err := readPrivate(l.file)
	if err != nil {
		return err
	}
	l.entries = nil
	in := false
	for _, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !in {
			if !strings.HasPrefix(line, l.key) {
				continue
			}
			_, rest, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			line = strings.TrimPrefix(strings.TrimSpace(rest), "[")
			in = true
		}
		// The array closes at a ] outside quotes (an IPv6 prefix carries one inside).
		last := strings.LastIndexByte(line, '"')
		closes := strings.IndexByte(line[last+1:], ']') >= 0
		for _, m := range quoted().FindAllStringSubmatch(line, -1) {
			l.entries = append(l.entries, strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(m[1]))
		}
		if closes {
			break
		}
	}
	return nil
}

// List is the entries as stored.
func (l *list) List() []string { return slices.Clone(l.entries) }

// edit replaces the entries by what change makes of those in the file now, and writes the file when
// change says it changed them. A lock is held from the read to the write, so of two processes
// that edit at once neither brings back what the other took out, nor drops what it added.
func (l *list) edit(change func([]string) ([]string, bool)) (bool, error) {
	if err := osfile.MkdirPrivate(filepath.Dir(l.file)); err != nil {
		return false, err
	}
	unlock, err := cas.LockFile(l.file + ".lock")
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := l.load(); err != nil {
		return false, err
	}
	next, changed := change(slices.Clone(l.entries))
	if !changed {
		return false, nil
	}
	var b strings.Builder
	b.WriteString(l.head + l.key + " = [\n")
	for _, e := range next {
		b.WriteString("  " + strconv.Quote(e) + ",\n")
	}
	b.WriteString("]\n")
	if err := cas.WriteFileAtomic(l.file, []byte(b.String()), 0o600); err != nil {
		return false, err
	}
	l.entries = next
	return true, nil
}
