package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The markers around jk's section of AGENTS.md: everything between them is jk's to rewrite, and
// everything outside is the project's.
const (
	Begin = "<!-- BEGIN:jumpkick -->"
	End   = "<!-- END:jumpkick -->"
)

// GuideFile is the guide every agent reads (CLAUDE.md and Gemini import it).
const GuideFile = "AGENTS.md"

// Change is what one step did to one file.
type Change string

// What a step did.
const (
	Created   Change = "created"
	Inserted  Change = "inserted" // jk's section went into an AGENTS.md without one
	Updated   Change = "updated"
	Unchanged Change = "unchanged"
	Removed   Change = "removed" // jk's part of the file went; the file stays
	Deleted   Change = "deleted" // the file held only jk's part
)

// block is the section between its markers, LF-terminated.
func block(section string) string {
	return Begin + "\n" + strings.TrimRight(section, "\n") + "\n" + End + "\n"
}

// eol is the file's line ending: CRLF when it holds one.
func eol(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func withEOL(text, nl string) string {
	if nl == "\n" {
		return text
	}
	return strings.ReplaceAll(text, "\n", nl)
}

// span is where jk's block is in text: from its Begin line to after its End line. ok is false
// when there is none; an error when the markers are unpaired or twice.
func span(text string) (from, to int, ok bool, err error) {
	b, e := strings.Count(text, Begin), strings.Count(text, End)
	switch {
	case b == 0 && e == 0:
		return 0, 0, false, nil
	case b != 1 || e != 1:
		return 0, 0, false, fmt.Errorf("%s holds %d %s and %d %s markers: fix them by hand", GuideFile, b, Begin, e, End)
	}
	from = strings.Index(text, Begin)
	end := strings.Index(text, End)
	if end < from {
		return 0, 0, false, fmt.Errorf("%s has %s before %s: fix it by hand", GuideFile, End, Begin)
	}
	to = end + len(End)
	if strings.HasPrefix(text[to:], "\r\n") {
		to += 2
	} else if strings.HasPrefix(text[to:], "\n") {
		to++
	}
	return from, to, true, nil
}

// SyncGuide writes section into root's AGENTS.md: a new file with a title, the section inserted
// below an existing file's title (else at its top), or the section between the markers replaced.
func SyncGuide(root, section string) (Change, error) {
	path := filepath.Join(root, GuideFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Created, writeFile(path, "# AGENTS.md\n\n"+block(section))
	}
	if err != nil {
		return "", err
	}
	text := string(data)
	nl := eol(text)
	blk := withEOL(block(section), nl)
	from, to, ok, err := span(text)
	if err != nil {
		return "", err
	}
	if ok {
		if text[from:to] == blk {
			return Unchanged, nil
		}
		return Updated, writeFile(path, text[:from]+blk+text[to:])
	}
	if strings.HasPrefix(text, "# ") {
		line := strings.Index(text, "\n")
		if line < 0 {
			return Inserted, writeFile(path, text+nl+nl+blk)
		}
		rest := strings.TrimLeft(text[line+1:], "\r\n")
		out := text[:line+1] + nl + blk
		if rest != "" {
			out += nl + rest
		}
		return Inserted, writeFile(path, out)
	}
	return Inserted, writeFile(path, blk+nl+text)
}

// RefreshGuide rewrites jk's section only where AGENTS.md already has one (what a build does);
// unpaired markers are left alone.
func RefreshGuide(root, section string) (Change, error) {
	data, err := os.ReadFile(filepath.Join(root, GuideFile))
	if err != nil {
		return Unchanged, nil
	}
	if _, _, ok, err := span(string(data)); !ok || err != nil {
		return Unchanged, nil
	}
	return SyncGuide(root, section)
}

// RemoveGuide cuts jk's section out of AGENTS.md; a file left with nothing but its title goes.
func RemoveGuide(root string) (Change, error) {
	path := filepath.Join(root, GuideFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Unchanged, nil
	}
	if err != nil {
		return "", err
	}
	text := string(data)
	from, to, ok, err := span(text)
	if err != nil {
		return "", err
	}
	if !ok {
		return Unchanged, nil
	}
	rest := text[to:]
	for i := 0; i < 2; i++ {
		switch {
		case strings.HasPrefix(rest, "\r\n"):
			rest = rest[2:]
		case strings.HasPrefix(rest, "\n"):
			rest = rest[1:]
		}
	}
	out := text[:from] + rest
	if t := strings.TrimSpace(out); t == "" || t == "# AGENTS.md" {
		return Deleted, os.Remove(path)
	}
	return Removed, writeFile(path, out)
}

// writeFile writes text atomically (a temporary beside it, then a rename), keeping the mode of a
// file it replaces.
func writeFile(path, text string) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
