package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/release"
)

// The markers around jk's section of AGENTS.md: everything between them is jk's to rewrite, and
// everything outside is the project's. The begin marker names the form the section and the files jk
// agents wrote beside it were written in (docs/design/project-form.md): `<!-- BEGIN:jumpkick
// form=1 -->`. BeginPrefix finds a begin marker of any form; one without a form is of none (0).
const (
	BeginPrefix = "<!-- BEGIN:jumpkick"
	End         = "<!-- END:jumpkick -->"
)

// Begin is the begin marker this jk writes.
var Begin = BeginAt(release.Form)

// BeginAt is the begin marker of form.
func BeginAt(form int) string { return BeginPrefix + " form=" + strconv.Itoa(form) + " -->" }

// GuideForm is the form the begin marker in text names: wired reports a marker, form is 0 when it
// names none, and -1 when its form is not a non-negative integer (form=abc, form=, form=-3,
// form=2.1: no form jk reads, so never taken for an older one). The marker is BeginPrefix, then
// attributes, to the first "-->" on its line.
func GuideForm(text string) (form int, wired bool) {
	form, _, wired = markerForm(text)
	return form, wired
}

// markerForm is GuideForm and the form attribute's text as written ("" when there is none).
func markerForm(text string) (form int, raw string, wired bool) {
	i := strings.Index(text, BeginPrefix)
	if i < 0 {
		return 0, "", false
	}
	rest := text[i+len(BeginPrefix):]
	if j := strings.IndexAny(rest, "\r\n"); j >= 0 {
		rest = rest[:j]
	}
	attrs, _, ok := strings.Cut(rest, "-->")
	if !ok || attrs != "" && attrs[0] != ' ' {
		return 0, "", false
	}
	for _, f := range strings.Fields(attrs) {
		if v, ok := strings.CutPrefix(f, "form="); ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || v != strconv.Itoa(n) {
				return -1, v, true
			}
			return n, v, true
		}
	}
	return 0, "", true
}

// ReadGuideForm is GuideForm of root's AGENTS.md; a file that does not read is not wired.
func ReadGuideForm(root string) (form int, wired bool) {
	b, err := os.ReadFile(filepath.Join(root, GuideFile))
	if err != nil {
		return 0, false
	}
	return GuideForm(string(b))
}

// Marker is what root's AGENTS.md says of the wiring jk agents wrote there.
type Marker struct {
	Form  int  // the begin marker's form: 0 when it names none, -1 when it is not one jk reads
	Wired bool // AGENTS.md holds jk's begin marker
	// Fault is why jk may not rewrite the wiring by itself, "" when it may: markers that are not
	// one begin and one end, each at a line's start outside a code block, or a form that is not
	// a non-negative integer. A job leaves such a wiring and says so as a fact; jk agents, asked,
	// reports the markers' fault (SyncGuide).
	Fault string
}

// Older reports a well-formed wiring of a form older than this jk's: the one a job regenerates.
func (w Marker) Older() bool { return w.Wired && w.Fault == "" && w.Form >= 0 && w.Form < release.Form }

// MarkerOf is the Marker text says.
func MarkerOf(text string) Marker {
	form, raw, wired := markerForm(text)
	w := Marker{Form: form, Wired: wired}
	if !wired {
		return w
	}
	if _, _, _, err := span(text); err != nil {
		w.Fault = err.Error() + ", and jk leaves the wiring as it is"
	} else if form < 0 {
		w.Fault = fmt.Sprintf("%s's begin marker names form %q, which no jk writes, and jk leaves the wiring as it is", GuideFile, raw)
	}
	return w
}

// ReadMarker is MarkerOf root's AGENTS.md; a file that does not read is not wired.
func ReadMarker(root string) Marker {
	b, err := os.ReadFile(filepath.Join(root, GuideFile))
	if err != nil {
		return Marker{}
	}
	return MarkerOf(string(b))
}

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
// when there is none; an error when the markers are unpaired or twice, or one is quoted: in a code
// block (a fence of ``` or ~~~) or not at its line's start, where it is text about jk's section,
// not the section.
func span(text string) (from, to int, ok bool, err error) {
	b, e := strings.Count(text, BeginPrefix), strings.Count(text, End)
	if b == 0 && e == 0 {
		return 0, 0, false, nil
	}
	if line := quotedMarker(text); line > 0 {
		return 0, 0, false, fmt.Errorf("%s quotes jk's marker at line %d, in a code block or inside a line: fix it by hand", GuideFile, line)
	}
	if b != 1 || e != 1 {
		return 0, 0, false, fmt.Errorf("%s holds %d %s and %d %s markers: fix them by hand", GuideFile, b, BeginPrefix+" -->", e, End)
	}
	from = strings.Index(text, BeginPrefix)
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

// quotedMarker is the first line (from 1) holding a marker of jk's that is not at the line's start
// outside a code block, 0 when none is.
func quotedMarker(text string) int {
	code := false
	for i, line := range strings.Split(text, "\n") {
		t := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			code = !code
		}
		for _, m := range []string{BeginPrefix, End} {
			if n := strings.Count(line, m); n > 0 && (code || n > 1 || !strings.HasPrefix(line, m)) {
				return i + 1
			}
		}
	}
	return 0
}

// SyncGuide writes section into root's AGENTS.md: a new file with a title, the section inserted
// below an existing file's title (else at its top), or the section between the markers replaced.
func SyncGuide(root, section string) (Change, error) { return syncGuide(writer{}, root, section) }

func syncGuide(w writer, root, section string) (Change, error) {
	path := filepath.Join(root, GuideFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Created, w.write(path, "# AGENTS.md\n\n"+block(section))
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
		return Updated, w.write(path, text[:from]+blk+text[to:])
	}
	if strings.HasPrefix(text, "# ") {
		line := strings.Index(text, "\n")
		if line < 0 {
			return Inserted, w.write(path, text+nl+nl+blk)
		}
		rest := strings.TrimLeft(text[line+1:], "\r\n")
		out := text[:line+1] + nl + blk
		if rest != "" {
			out += nl + rest
		}
		return Inserted, w.write(path, out)
	}
	return Inserted, w.write(path, blk+nl+text)
}

// HasGuide reports whether root's AGENTS.md holds jk's section: an agent working there reads the
// playbook in it, so an MCP server need not send it again.
func HasGuide(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, GuideFile))
	if err != nil {
		return false
	}
	_, _, ok, err := span(string(data))
	return ok && err == nil
}

// RefreshGuide rewrites jk's section only where AGENTS.md already has one of this jk's form (what
// a build does); unpaired markers are left alone, and so is a section of another form: an older
// one is regenerated with every file jk agents wrote beside it (by the next job: beside the lock it
// writes at this form, or alone in a root with no lock), never restamped alone, and a newer one is
// not this jk's to write.
func RefreshGuide(root, section string) (Change, error) {
	data, err := os.ReadFile(filepath.Join(root, GuideFile))
	if err != nil {
		return Unchanged, nil
	}
	if _, _, ok, err := span(string(data)); !ok || err != nil {
		return Unchanged, nil
	}
	if form, _ := GuideForm(string(data)); form != release.Form {
		return Unchanged, nil
	}
	c, err := syncGuide(writer{guard: refreshGuard(root)}, root, section)
	var left *leftError
	if errors.As(err, &left) {
		return Unchanged, nil // the section moved meanwhile: not this refresh's to write
	}
	return c, err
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
		return dropFile(writer{}, path, "")
	}
	return Removed, writeFile(path, out)
}

// writeFile writes text atomically (a temporary beside it, then a rename), keeping the mode of a
// file it replaces.
// A symlink at path is written through: the file it names gets the text and the link stays (a
// repository that links CLAUDE.md to AGENTS.md, a dotfiles checkout's linked settings).
func writeFile(path, text string) error { return writer{}.write(path, text) }

// writer writes this package's files. guard, when set, is asked with the file's path right before
// each write lands (the rename, cas.WriteFileAtomicIf): an error leaves the file as it was. A job's
// regeneration guards every write with the marker read again (regenGuard), so two jks meeting one
// project never leave an older form over a newer one.
type writer struct{ guard func(path string) error }

func (w writer) write(file, text string) error {
	path, _, err := resolve(file)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if note := beforeWrite.Load(); note != nil {
		if err := (*note)(path, []byte(text)); err != nil {
			return err
		}
	}
	// Staged under the store's staging names, which no watch of the tree ever reports
	// (fswatch.Skipped): the write is one rename, and its temp is no change.
	var ok func() error
	if w.guard != nil {
		ok = func() error { return w.guard(file) }
	}
	if err := cas.WriteFileAtomicIf(path, []byte(text), mode, ok); err != nil {
		return err
	}
	return os.Chmod(path, mode) // the umask may have narrowed it
}

// beforeWrite, when set (SetBeforeWrite), is told of every project file this package is about to
// write, with its bytes.
var beforeWrite atomic.Pointer[func(path string, data []byte) error]

// SetBeforeWrite has f told of every project file the package writes, before it is written: jkd
// notes them as its own (ownwrite), so a watch of the tree is not woken by them. nil stops it.
func SetBeforeWrite(f func(path string, data []byte) error) {
	if f == nil {
		beforeWrite.Store(nil)
		return
	}
	beforeWrite.Store(&f)
}

// resolve is where a write to path lands: path itself, or the file a symlink at path names (the
// chain followed to its end); linked reports the symlink.
func resolve(path string) (target string, linked bool, err error) {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return path, false, nil
	}
	target, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", true, fmt.Errorf("it is a symlink to a missing file")
	}
	return target, true, nil
}

// isSymlink reports whether path is a symlink.
func isSymlink(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// sameFile reports whether root/a and root/b are one file (one links to the other, or both to a
// third).
func sameFile(root, a, b string) bool {
	fa, err := os.Stat(filepath.Join(root, filepath.FromSlash(a)))
	if err != nil {
		return false
	}
	fb, err := os.Stat(filepath.Join(root, filepath.FromSlash(b)))
	return err == nil && os.SameFile(fa, fb)
}

// dropFile takes out a file left with nothing of the project's: a regular file goes (Deleted); a
// symlink stays, its target emptied to empty (Removed), so the link is never broken.
func dropFile(w writer, path, empty string) (Change, error) {
	if isSymlink(path) {
		return Removed, w.write(path, empty)
	}
	return Deleted, os.Remove(path)
}
