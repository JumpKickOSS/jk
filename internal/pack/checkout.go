package pack

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// A report names files by their absolute path, and one kept result answers every checkout of the same
// inputs. So what the cache keeps of a report holds a mark where the checkout's own directory was
// (portable), and a report laid down from it names the checkout it is laid down in (local). On disk a
// report reads as its tool wrote it.
//
// An output's digest is of the kept form: one run's report has one digest in every checkout, and a
// report an earlier directory left (a copied output tree) is not the one its record holds.

// rootMark is what a mark starts and ends with: no text a tool prints holds it.
const rootMark = '\x00'

// checkout is where a manager's workspace is, as a report may spell it.
type checkout struct {
	plain, json, markup []spelling
}

// spelling is one way a report writes a directory of the checkout, and the mark that stands for it.
type spelling struct {
	text, mark []byte
	// short says the directory is of one or two names (/app), which other paths end in: it is one
	// only where no name stands before it.
	short bool
	// known says a spelling before it reads the same, or its directory is below the checkout's: it
	// is not looked for, though a report another checkout kept may hold its mark.
	known bool
}

// newCheckout is the checkout at root whose outputs are under out (its own directory when that is
// outside root).
func newCheckout(root, out string) *checkout {
	c := &checkout{}
	add := func(id, dir string, known bool) {
		if dir == "" || !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
			return
		}
		slash := filepath.ToSlash(dir)
		short := strings.Count(strings.Trim(slash, "/"), "/") < 2
		uri := (&url.URL{Path: "/" + strings.TrimPrefix(slash, "/")}).EscapedPath()
		for _, s := range []struct{ form, text string }{
			{"n", dir}, {"s", slash}, {"u", "file:" + uri}, {"v", "file://" + uri},
		} {
			mark := string(rootMark) + id + s.form + string(rootMark)
			put := func(to *[]spelling, text, mark string) {
				*to = append(*to, spelling{text: []byte(text), mark: []byte(mark),
					short: short && s.form != "u" && s.form != "v",
					known: known || slices.ContainsFunc(*to, func(o spelling) bool { return !o.known && string(o.text) == text })})
			}
			put(&c.plain, s.text, mark)
			put(&c.json, inJSON(s.text, false), mark)
			put(&c.json, inJSON(s.text, true), string(rootMark)+id+s.form+"h"+string(rootMark))
			put(&c.markup, inMarkup.Replace(s.text), mark)
		}
	}
	root = filepath.Clean(root)
	add("r", root, false)
	add("l", osfile.RealPath(root), false)
	add("o", filepath.Clean(out), osfile.Holds(root, out))
	for _, s := range [][]spelling{c.plain, c.json, c.markup} {
		slices.SortStableFunc(s, func(a, b spelling) int { return len(b.text) - len(a.text) })
	}
	return c
}

// inJSON is s as a JSON text holds it; html, as an encoder that escapes markup does.
func inJSON(s string, html bool) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(html)
	_ = e.Encode(s)
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(b.String()), `"`), `"`)
}

var inMarkup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")

// spellings are the checkout's in a text that starts with head.
func (c *checkout) spellings(head []byte) []spelling {
	switch head = bytes.TrimSpace(head); {
	case len(head) == 0:
	case head[0] == '<':
		return c.markup
	case head[0] == '{' || head[0] == '[':
		return c.json
	}
	return c.plain
}

// portable is line with the checkout's directories marked; line itself when it names none.
func portable(line []byte, as []spelling) []byte {
	for _, s := range as {
		if s.known {
			continue
		}
		at := 0
		var out []byte
		for from := 0; ; {
			i := bytes.Index(line[from:], s.text)
			if i < 0 {
				break
			}
			i += from
			end := i + len(s.text)
			from = end
			if s.short && nameBefore(line[:i]) || nameGoesOn(line[end:]) {
				continue
			}
			out = append(append(out, line[at:i]...), s.mark...)
			at = end
		}
		if at > 0 {
			line = append(out, line[at:]...)
		}
	}
	return line
}

// local is a portable line as this checkout reads.
func local(line []byte, as []spelling) []byte {
	if bytes.IndexByte(line, rootMark) < 0 {
		return line
	}
	for _, s := range as {
		line = bytes.ReplaceAll(line, s.mark, s.text)
	}
	return line
}

// nameGoesOn reports whether the text after a directory's name continues it (c1 in c10 and c1.old),
// where a sentence's full stop does not.
func nameGoesOn(after []byte) bool {
	if len(after) == 0 {
		return false
	}
	return nameByte(after[0]) || after[0] == '.' && len(after) > 1 && nameByte(after[1])
}

// nameBefore reports whether a name or a separator stands right before a directory's leading one, so
// it is a later part of another path. The letter of an escape (\n) is no name.
func nameBefore(before []byte) bool {
	n := len(before)
	if n == 0 || n > 1 && before[n-2] == '\\' && strings.IndexByte("nrt", before[n-1]) >= 0 {
		return false
	}
	return nameByte(before[n-1]) || strings.IndexByte("./\\", before[n-1]) >= 0
}

func nameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80 || strings.IndexByte("_-+~%@$#", b) >= 0
}

// eachLine calls each with every line of f, its newline with it. text says f's first bytes are text's.
func (c *checkout) eachLine(f io.Reader, each func(line []byte, as []spelling, text bool) error) error {
	br := bufio.NewReaderSize(f, 64<<10)
	head, err := br.Peek(8 << 10)
	if err != nil && err != io.EOF {
		return err
	}
	as, text := c.spellings(head), bytes.IndexByte(head, 0) < 0
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if err := each(line, as, text); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// writePortable writes the file at path to w as the cache keeps it, and says whether it names the
// checkout. A file that is not text is written as it is.
func (c *checkout) writePortable(w io.Writer, path string) (names bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = c.eachLine(f, func(line []byte, as []spelling, text bool) error {
		if text {
			kept := portable(line, as)
			names = names || !bytes.Equal(kept, line)
			line = kept
		}
		_, err := w.Write(line)
		return err
	})
	return names, err
}

// digestReport is digestTree of a report, of its files as the cache keeps them; names are those,
// by path, that name the checkout.
func (c *checkout) digestReport(path string) (digest string, files map[string]cas.Digest, err error) {
	digest, all, links, err := digestTree(path)
	if err != nil {
		return "", nil, err
	}
	sums := map[string]string{}
	for _, f := range all {
		h := sha256.New()
		names, err := c.writePortable(h, f.Path)
		if err != nil {
			return "", nil, err
		}
		sum := f.Sum
		if names {
			sum = cas.Digest(h.Sum(nil))
			if files == nil {
				files = map[string]cas.Digest{}
			}
			files[f.Path] = sum
		}
		rel, err := filepath.Rel(path, f.Path)
		if err != nil {
			return "", nil, err
		}
		sums[filepath.ToSlash(rel)] = sum.String()
	}
	if len(files) == 0 {
		return digest, nil, nil
	}
	if sum, ok := sums["."]; ok { // the report is one file
		return sum, files, nil
	}
	for _, l := range links {
		rel, target, _ := strings.Cut(l, "\x00")
		sums[rel] = "link:" + target
	}
	return treeDigest(sums), files, nil
}

// localize makes the report at path, laid down as the cache keeps it, name this checkout. A file laid
// down may be the store's own (a link to it), so one that changes is replaced, never written into.
func (c *checkout) localize(path string) error {
	return filepath.WalkDir(path, func(p string, de fs.DirEntry, err error) error {
		if err != nil || !de.Type().IsRegular() {
			return err
		}
		return c.localizeFile(p)
	})
}

func (c *checkout) localizeFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	marked := false
	err = c.eachLine(f, func(line []byte, as []spelling, _ bool) error {
		if marked = !bytes.Equal(local(line, as), line); marked {
			return errStop
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) || !marked {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return cas.WriteFileFunc(path, fi.Mode().Perm()|0o200, func(out *os.File) error {
		w := bufio.NewWriterSize(out, 256<<10)
		if err := c.eachLine(f, func(line []byte, as []spelling, _ bool) error {
			_, err := w.Write(local(line, as))
			return err
		}); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		return f.Close() // Windows replaces no file that is open
	})
}

// current reports whether the report o is on disk as its record holds it: naming this checkout.
func (c *checkout) current(o OutputInfo) bool {
	d, _, err := c.digestReport(o.Path)
	return err == nil && d == o.Content
}

// isReport reports whether pa's output name is a report its processes wrote (not a graph report, which
// is kept apart).
func (pa *PlannedAction) isReport(name string) bool {
	return slices.ContainsFunc(pa.Reports, func(r protocol.Report) bool {
		return r.Output == name && r.Format != protocol.ReportGraph
	})
}
