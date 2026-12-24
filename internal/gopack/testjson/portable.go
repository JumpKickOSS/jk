package testjson

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
)

// A go test -fullpath run names files where its machine and checkout have them, and its stream is
// kept: a passed run's is replayed for another checkout of the same content, or on another machine.
// So the stream is written portable (Portable) and read back for the reader's checkout (Event.local).
// Only the line a testing.T message starts with is touched, four spaces, a file and a line number,
// and only when the file is there:
//
//   - under GOROOT or the module cache its root is written $GOROOT or $GOMODCACHE, and stays so;
//   - any other is written relative to the member's directory, the run's, with FromMember on the
//     event: an addition of jk's, so that no text of a test's can be taken for it.
//
// go marks an error's lines (OutputType) but not a log's, so a line a test printed itself in
// exactly this form, naming a file that exists, cannot be told from testing.T's. In the same
// checkout it reads back as it was printed, but for the name of one of the two roots. Other paths in
// what a test prints, a panic's stack among them, are its own text and stay as printed.
type Dirs struct {
	member []string // the member's directory, as asked for and by its real path
	named  [][2]string
}

// NewDirs are the places of a run in directory member; goroot and modcache may be "".
func NewDirs(member, goroot, modcache string) *Dirs {
	d := &Dirs{member: spellings(member)}
	for _, n := range [][2]string{{"$GOMODCACHE", modcache}, {"$GOROOT", goroot}} {
		if n[1] == "" {
			continue
		}
		for _, dir := range spellings(n[1]) {
			d.named = append(d.named, [2]string{n[0], dir})
		}
	}
	return d
}

func spellings(dir string) []string {
	out := []string{filepath.Clean(dir)}
	if real, err := osfile.EvalLinks(dir); err == nil && real != out[0] {
		out = append(out, real)
	}
	return out
}

// tLine is the first line of a testing.T message, its file a path.
var tLine = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?s)^    ((?:[A-Za-z]:)?/.*?\.go)(:\d+: .*)$`)
})

// memberLine is such a line as Portable writes it, its file relative to the member's directory.
var memberLine = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?s)^    (.*?\.go)(:\d+: .*)$`) })

// Portable is line, one of a go test -json stream, as it is kept.
func (d *Dirs) Portable(line []byte) []byte {
	if d == nil || !bytes.Contains(line, []byte(`.go:`)) || !bytes.Contains(line, []byte(`"Output":"    `)) {
		return line
	}
	var ev Event
	if json.Unmarshal(line, &ev) != nil || ev.Action != "output" || ev.Test == "" {
		return line
	}
	m := tLine().FindStringSubmatch(ev.Output)
	if m == nil {
		return line
	}
	abs := filepath.FromSlash(m[1])
	if filepath.ToSlash(filepath.Clean(abs)) != m[1] || !isFile(abs) {
		return line
	}
	file := d.portable(abs)
	ev.Output, ev.FromMember = "    "+file+m[2], !strings.HasPrefix(file, "$")
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(ev) != nil {
		return line
	}
	return b.Bytes()
}

// portable names abs without this machine's or checkout's directories.
func (d *Dirs) portable(abs string) string {
	for _, n := range d.named {
		if r, err := filepath.Rel(n[1], abs); err == nil && filepath.IsLocal(r) {
			return n[0] + "/" + filepath.ToSlash(r)
		}
	}
	outside := ""
	for _, dir := range d.member {
		r, err := filepath.Rel(dir, abs)
		if err != nil {
			continue
		}
		if r = filepath.ToSlash(r); filepath.IsLocal(r) {
			return r
		}
		if outside == "" || len(r) < len(outside) {
			outside = r
		}
	}
	if outside == "" { // another drive
		return path.Base(filepath.ToSlash(abs))
	}
	return outside
}

// local is the event's output for a reader whose member's directory is member: a file relative to it
// by its path there, or by its base name when it is not there.
func (ev *Event) local(member string) string {
	if !ev.FromMember {
		return ev.Output
	}
	m := memberLine().FindStringSubmatch(ev.Output)
	if m == nil {
		return ev.Output
	}
	rel, rest := m[1], m[2]
	abs := filepath.Join(member, filepath.FromSlash(rel))
	if member == "" || !isFile(abs) {
		return "    " + path.Base(rel) + rest
	}
	return "    " + filepath.ToSlash(abs) + rest
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
