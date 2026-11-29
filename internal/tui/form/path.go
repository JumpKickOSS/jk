package form

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"jumpkick.build/jk/internal/term"
)

// Completer is what a partly typed path could become: whole candidates, each ending in "/".
type Completer func(partial string) []string

// Directories completes directories on this machine: a relative path against base, "~/" against
// home (the user's home directory when home is empty). Paths are typed with "/" on every
// platform. Dot-directories are offered only once a dot is typed.
func Directories(base, home string) Completer {
	return func(partial string) []string {
		slash := strings.LastIndexByte(partial, '/')
		parent, prefix := partial[:slash+1], partial[slash+1:]
		var dir string
		if parent == "~/" || strings.HasPrefix(parent, "~/") {
			h := home
			if h == "" {
				var err error
				if h, err = os.UserHomeDir(); err != nil {
					return nil
				}
			}
			dir = filepath.Join(h, filepath.FromSlash(parent[2:]))
		} else if filepath.IsAbs(filepath.FromSlash(parent)) || strings.HasPrefix(parent, "/") {
			dir = filepath.FromSlash(parent)
		} else {
			dir = filepath.Join(base, filepath.FromSlash(parent))
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		var out []string
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") {
				continue
			}
			if !strings.HasPrefix(name, prefix) || !isDir(dir, e) {
				continue
			}
			out = append(out, parent+name+"/")
		}
		slices.Sort(out)
		return out
	}
}

// isDir reports whether e is a directory, following a symbolic link.
func isDir(dir string, e os.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&os.ModeSymlink == 0 {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, e.Name()))
	return err == nil && fi.IsDir()
}

type pathPrompt struct {
	lbl, hlp, def string
	required      bool
	complete      Completer
	typed         []rune
	listed        []string
	note          string
}

func (q *pathPrompt) label() string { return q.lbl }
func (q *pathPrompt) help() string  { return q.hlp }

func (q *pathPrompt) body(l look, _ int) []string {
	rows := []string{l.input(string(q.typed), q.def)}
	if len(q.listed) > 0 {
		shown := strings.Join(q.listed[:min(listedPath, len(q.listed))], "  ")
		if len(q.listed) > listedPath {
			shown += "  … +" + strconv.Itoa(len(q.listed)-listedPath)
		}
		rows = append(rows, l.hint(shown))
	}
	if q.note != "" {
		rows = append(rows, l.errorRow(q.note))
	}
	return rows
}

func (q *pathPrompt) key(k term.Key) reply[string] {
	q.listed, q.note = nil, ""
	switch k.Kind {
	case term.KeyTab:
		q.tab()
	case term.KeyEnter:
		r := q.line(string(q.typed))
		if r.state == done {
			return r
		}
		if r.state == retry {
			q.note = r.lines[0]
		}
	case term.KeyEscape:
		return backOut[string]()
	case term.KeyBackspace:
		q.typed = dropLast(q.typed)
	case term.KeyRight:
		if len(q.typed) == 0 {
			q.typed = []rune(q.def)
		}
	case term.KeySpace:
		q.typed = append(q.typed, ' ')
	case term.KeyChar:
		q.typed = append(q.typed, k.Rune)
	}
	return keepAsking[string]()
}

// tab fills in the one candidate, or the common prefix of several and lists them.
func (q *pathPrompt) tab() {
	candidates := q.complete(string(q.typed))
	if len(candidates) == 0 {
		q.note = "No directory starts with '" + string(q.typed) + "'."
		return
	}
	common := candidates[0]
	for _, c := range candidates[1:] {
		n := 0
		for n < len(common) && n < len(c) && common[n] == c[n] {
			n++
		}
		for n > 0 && n < len(common) && !utf8.RuneStart(common[n]) {
			n-- // never split a character
		}
		common = common[:n]
	}
	q.typed = []rune(common)
	if len(candidates) > 1 {
		q.listed = candidates
	}
}

func (q *pathPrompt) menu() []string { return nil }

func (q *pathPrompt) cue() string {
	if q.def == "" {
		return ""
	}
	return "[" + q.def + "]"
}

func (q *pathPrompt) line(s string) reply[string] {
	value := s
	if value == "" {
		value = q.def
	}
	if value == "" && q.required {
		return again[string]("A directory is needed.")
	}
	return answer(value)
}

func (q *pathPrompt) settled(v string) string { return orNone(v) }
