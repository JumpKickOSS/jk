package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// Lock is jk-lock.toml: the toolchain pins, keyed by kind, and one section per pack that jkd
// stores and writes back without reading. Its encoding is deterministic: the same Lock always
// gives the same bytes, keys sorted, one table per row, so two branches that each add a row merge
// line by line.
type Lock struct {
	// Form is the project's form (docs/design/project-form.md): the shape of what the jk that wrote
	// the lock writes into projects; 0 when the file names none.
	Form int
	// Inputs is the digest of the manifest inputs each part was produced from, by pack id, and
	// "core" for the toolchain requests (see Workspace.LockInputs).
	Inputs map[string]string
	// Toolchains are the pins.
	Toolchains []ToolchainPin
	// Packs are the packs' sections as deps/resolve returned them: JSON objects.
	Packs map[string]json.RawMessage
	// Sources are the git repositories members build projects from ([[source]]): each
	// reference pinned to a commit.
	Sources []SourcePin
}

// SourcePin is one included project from a git repository (protocol.Include with Git), pinned:
// the commit its reference named when it was locked and that commit's tree id. A build includes
// that commit's tree whatever the reference names now; jk update moves it.
type SourcePin struct {
	Name, Git, Ref, Path string
	Commit, Tree         string
}

// Matches reports whether p pins in.
func (p SourcePin) Matches(in protocol.Include) bool {
	return p.Name == in.Name && p.Git == in.Git && p.Ref == in.Ref && p.Path == in.Path
}

// Source is the pin of in, or false.
func (l *Lock) Source(in protocol.Include) (SourcePin, bool) {
	if l == nil {
		return SourcePin{}, false
	}
	for _, p := range l.Sources {
		if p.Matches(in) {
			return p, true
		}
	}
	return SourcePin{}, false
}

// ToolchainPin is one pinned toolchain: the protocol's ToolchainPin (see Protocol) plus the
// members it is for and where each platform's archive comes from.
type ToolchainPin struct {
	Kind string
	// Toolchain is the token, toolchain:<kind>:<identity>.
	Toolchain string
	Vendor    string
	Version   string
	// Request is what the members asked for (25, "1.25", "lts").
	Request string
	// Exact pins bind: the identity, and nothing else, builds. A soft pin is a preference.
	Exact bool
	// Members are the members the pin is for; empty means every member that asks for the kind.
	Members []string
	// Downloads are where the pinned toolchain comes from on each platform.
	Downloads []ToolchainDownload
}

// Protocol is the row as the protocol's pin: the token's identity, and the sha256 digests of the
// downloads keyed by platform key (os-arch[-variant]).
func (p ToolchainPin) Protocol() protocol.ToolchainPin {
	_, identity, _ := strings.Cut(strings.TrimPrefix(p.Toolchain, "toolchain:"), ":")
	out := protocol.ToolchainPin{Kind: p.Kind, Identity: identity, Vendor: p.Vendor, Version: p.Version,
		Request: p.Request, Exact: p.Exact}
	for _, d := range p.Downloads {
		if hexd, ok := strings.CutPrefix(d.Digest, "sha256:"); ok && len(hexd) == 64 {
			if out.SHA256 == nil {
				out.SHA256 = map[string]string{}
			}
			out.SHA256[strings.ReplaceAll(d.Platform, "/", "-")] = hexd
		}
	}
	return out
}

// ToolchainDownload is one platform's archive of a pinned toolchain.
type ToolchainDownload struct {
	// Platform is os/arch[/variant] in Go's spellings.
	Platform string
	URL      string
	Digest   string
	Archive  string
}

const lockHeader = "# jk-lock.toml: written by jk. Edit jk.toml and run jk lock instead of editing this file.\n"

var (
	toolchainRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^toolchain:[a-z][a-z0-9-]*:[^\s:][^\s]*$`) })
	kindRE      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9-]*$`) })
	digestRE    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9]+:[0-9a-f]{16,}$`) })
)

// FormKey is the lock's first key: the project's form (docs/design/project-form.md).
const FormKey = "form"

// formHead is how much of a lock ReadForm reads: the header and the keys above the first table.
const formHead = 1024

// ReadForm reads a lock's form without parsing the lock: the check every invocation makes
// (docs/design/project-form.md). It scans the lines before the first table for `form = <N>`, in
// the head of file (formHead bytes) when that settles it, else in the whole file (a head of comments
// longer than formHead). form is 0 when there is none, or its value is no whole number from 1 (a
// lock that parses has none then: ParseLock refuses such a value); exists is false when there is no
// file.
func ReadForm(file string) (form int, exists bool, err error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	var buf [formHead]byte
	n, err := io.ReadFull(f, buf[:])
	whole := err != nil // the file ended inside the head
	if whole && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return 0, true, err
	}
	if form, decided := FormOf(buf[:n], whole); decided || whole {
		return form, true, nil
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return 0, true, err
	}
	form, _ = FormOf(append(buf[:n:n], rest...), true)
	return form, true, nil
}

// FormOf is the form a lock's text names (ReadForm), 0 when it names none; decided reports that
// the text settles it (the form line, or the first table, was reached). complete says text is the
// whole file: else a last line without its newline is not read, as the rest of it is unseen.
func FormOf(text []byte, complete bool) (form int, decided bool) {
	for len(text) > 0 {
		line := text
		if i := bytes.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else if !complete {
			return 0, false
		} else {
			text = nil
		}
		if conflictMarker(line) {
			return 0, true // a merge's conflict: the lock names no form until it is resolved
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 && line[0] == '[' {
			return 0, true
		}
		k, v, ok := bytes.Cut(line, []byte("="))
		if !ok || string(bytes.TrimSpace(k)) != FormKey {
			continue
		}
		n, err := strconv.Atoi(string(bytes.TrimSpace(v)))
		if err != nil || n < 1 {
			return 0, true
		}
		return n, true
	}
	return 0, complete
}

// conflictMarker reports whether line opens or closes a merge's conflict (git's markers).
func conflictMarker(line []byte) bool {
	line = bytes.TrimRight(line, "\r")
	for _, m := range []string{"<<<<<<<", ">>>>>>>", "|||||||"} {
		if bytes.HasPrefix(line, []byte(m)) && (len(line) == len(m) || line[len(m)] == ' ') {
			return true
		}
	}
	return false
}

// LockProblem is why a lock that does not parse does not: the parse error, and the first line it
// names (the line of the first conflict marker of an unresolved merge, else the parse error's), 0
// when none.
func LockProblem(data []byte, err error) (line int, text string) {
	for i, l := range bytes.Split(data, []byte("\n")) {
		if conflictMarker(l) {
			return i + 1, string(bytes.TrimSpace(l))
		}
	}
	var we *Error
	if errors.As(err, &we) && we.Pos.Line > 0 {
		if ls := bytes.Split(data, []byte("\n")); we.Pos.Line <= len(ls) {
			return we.Pos.Line, string(bytes.TrimSpace(ls[we.Pos.Line-1]))
		}
		return we.Pos.Line, ""
	}
	return 0, ""
}

// DocumentForm is the form a lock names as a TOML document, its top-level form key (0 when it
// names none, or not as a whole number from 1), for a lock ParseLock refuses (a newer or an older
// layout); err is its syntax error when it is not TOML (an unresolved merge's conflict markers),
// and then it names no form: a form is trusted only from a lock that parses.
func DocumentForm(file string, data []byte) (int, error) {
	doc, err := parseDocument(file, data)
	if err != nil {
		return 0, err
	}
	if n, ok := doc.root[FormKey].(int64); ok && n >= 1 {
		return int(n), nil
	}
	return 0, nil
}

// ReadLock reads the lock at file; a missing file is (nil, nil).
func ReadLock(file string) (*Lock, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseLock(file, data)
}

// ParseLock parses a lock. An unknown key is refused with its position: the lock is written by
// jk alone, and a key this version does not know is a lock from another version.
func ParseLock(file string, data []byte) (*Lock, error) {
	doc, err := decodeDocument(file, lineEndings(data))
	if err != nil {
		return nil, err
	}
	l, err := lockOf(doc)
	if err == nil {
		return l, nil
	}
	// Refused: again with the document's positions, to say where.
	if doc, err = parseDocument(file, data); err != nil {
		return nil, err
	}
	return lockOf(doc)
}

// lockOf is the lock doc holds.
func lockOf(doc *document) (*Lock, error) {
	l := &Lock{}
	for _, key := range doc.orderedKeys(nil, doc.root) {
		v := doc.root[key]
		switch key {
		case FormKey:
			n, ok := v.(int64)
			if !ok || n < 1 {
				return nil, errorf(doc.at(key), "`form` must be a whole number from 1")
			}
			l.Form = int(n)
		case "inputs":
			t, ok := v.(map[string]any)
			if !ok {
				return nil, errorf(doc.at(key), "`inputs` must be a table of digests")
			}
			l.Inputs = map[string]string{}
			for k, d := range t {
				s, ok := d.(string)
				if !ok || !digestRE().MatchString(s) {
					return nil, errorf(doc.at(key, k), "inputs.%s must be a digest (sha256:<hex>)", k)
				}
				l.Inputs[k] = s
			}
		case "toolchain":
			arr, ok := v.([]any)
			if !ok {
				return nil, errorf(doc.at(key), "`toolchain` must be an array of tables: [[toolchain]]")
			}
			for i, e := range arr {
				p, err := parsePin(doc, e, i)
				if err != nil {
					return nil, err
				}
				l.Toolchains = append(l.Toolchains, p)
			}
		case "pack":
			t, ok := v.(map[string]any)
			if !ok {
				return nil, errorf(doc.at(key), "`pack` must be a table of pack sections: [pack.<id>]")
			}
			l.Packs = map[string]json.RawMessage{}
			for id, sec := range t {
				if _, ok := sec.(map[string]any); !ok {
					return nil, errorf(doc.at(key, id), "[pack.%s] must be a table", id)
				}
				b, err := json.Marshal(sec)
				if err != nil {
					return nil, errorf(doc.at(key, id), "[pack.%s]: %v", id, err)
				}
				l.Packs[id] = b
			}
		case "source":
			arr, ok := v.([]any)
			if !ok {
				return nil, errorf(doc.at(key), "`source` must be an array of tables: [[source]]")
			}
			for i, e := range arr {
				p, err := parseSource(doc, e, i)
				if err != nil {
					return nil, err
				}
				l.Sources = append(l.Sources, p)
			}
		default:
			return nil, errorf(doc.at(key), "unknown top-level key `%s` in %s (expected form, inputs, toolchain, source, pack); it was written by another version of jk: run jk lock", key, LockName)
		}
	}
	return l, nil
}

var commitRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`) })

func parseSource(doc *document, e any, i int) (SourcePin, error) {
	at := func(k ...string) Pos { return doc.at(append([]string{"source", strconv.Itoa(i)}, k...)...) }
	t, ok := e.(map[string]any)
	if !ok {
		return SourcePin{}, errorf(at(), "`source` must be an array of tables: [[source]]")
	}
	var p SourcePin
	fields := map[string]*string{"name": &p.Name, "git": &p.Git, "ref": &p.Ref, "path": &p.Path, "commit": &p.Commit, "tree": &p.Tree}
	for k, v := range t {
		dst, ok := fields[k]
		if !ok {
			return p, errorf(at(k), "[[source]] unknown key `%s` — expected one of: name, git, ref, path, commit, tree", k)
		}
		if *dst, ok = v.(string); !ok {
			return p, errorf(at(k), "[[source]] %s must be a string", k)
		}
	}
	for _, k := range []string{"name", "git", "ref", "commit", "tree"} {
		if *fields[k] == "" {
			return p, errorf(at(), "[[source]] is missing required key `%s`", k)
		}
	}
	if !commitRE().MatchString(p.Commit) || !commitRE().MatchString(p.Tree) {
		return p, errorf(at("commit"), "[[source]] %s: commit and tree are full git object ids", p.Name)
	}
	return p, nil
}

func parsePin(doc *document, e any, i int) (ToolchainPin, error) {
	at := func(k ...string) Pos { return doc.at(append([]string{"toolchain", strconv.Itoa(i)}, k...)...) }
	t, ok := e.(map[string]any)
	if !ok {
		return ToolchainPin{}, errorf(at(), "`toolchain` must be an array of tables: [[toolchain]]")
	}
	var p ToolchainPin
	str := func(k string, required bool) (string, error) {
		v, ok := t[k]
		if !ok {
			if required {
				return "", errorf(at(), "[[toolchain]] is missing required key `%s`", k)
			}
			return "", nil
		}
		s, ok := v.(string)
		if !ok {
			return "", errorf(at(k), "[[toolchain]] %s must be a string", k)
		}
		return s, nil
	}
	for k := range t {
		switch k {
		case "kind", "toolchain", "vendor", "version", "request", "exact", "members", "download":
		default:
			return p, errorf(at(k), "[[toolchain]] unknown key `%s` — expected one of: kind, toolchain, vendor, version, request, exact, members, download", k)
		}
	}
	var err error
	if p.Kind, err = str("kind", true); err != nil {
		return p, err
	}
	if p.Toolchain, err = str("toolchain", true); err != nil {
		return p, err
	}
	if !kindRE().MatchString(p.Kind) {
		return p, errorf(at("kind"), "[[toolchain]] kind %q is not a toolchain kind", p.Kind)
	}
	if !toolchainRE().MatchString(p.Toolchain) || !strings.HasPrefix(p.Toolchain, "toolchain:"+p.Kind+":") {
		return p, errorf(at("toolchain"), "[[toolchain]] toolchain %q is not a toolchain:%s:<identity> token", p.Toolchain, p.Kind)
	}
	if p.Version, err = str("version", false); err != nil {
		return p, err
	}
	if p.Request, err = str("request", false); err != nil {
		return p, err
	}
	if p.Vendor, err = str("vendor", false); err != nil {
		return p, err
	}
	if raw, ok := t["exact"]; ok {
		b, ok := raw.(bool)
		if !ok {
			return p, errorf(at("exact"), "[[toolchain]] exact must be a boolean")
		}
		p.Exact = b
	}
	if raw, ok := t["members"]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return p, errorf(at("members"), "[[toolchain]] members must be an array of member ids")
		}
		for j, m := range arr {
			s, ok := m.(string)
			if !ok || s == "" {
				return p, errorf(at("members", strconv.Itoa(j)), "[[toolchain]] members must be an array of member ids")
			}
			p.Members = append(p.Members, s)
		}
	}
	if raw, ok := t["download"]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return p, errorf(at("download"), "[[toolchain.download]] must be an array of tables")
		}
		for j, d := range arr {
			dat := func(k ...string) Pos { return at(append([]string{"download", strconv.Itoa(j)}, k...)...) }
			dt, ok := d.(map[string]any)
			if !ok {
				return p, errorf(dat(), "[[toolchain.download]] must be an array of tables")
			}
			var dl ToolchainDownload
			for k, v := range dt {
				s, ok := v.(string)
				if !ok {
					return p, errorf(dat(k), "[[toolchain.download]] %s must be a string", k)
				}
				switch k {
				case "platform":
					dl.Platform = s
				case "url":
					dl.URL = s
				case "digest":
					dl.Digest = s
				case "archive":
					dl.Archive = s
				default:
					return p, errorf(dat(k), "[[toolchain.download]] unknown key `%s` — expected one of: platform, url, digest, archive", k)
				}
			}
			if dl.Platform == "" || dl.URL == "" || dl.Digest == "" {
				return p, errorf(dat(), "[[toolchain.download]] needs platform, url and digest")
			}
			if !digestRE().MatchString(dl.Digest) {
				return p, errorf(dat("digest"), "[[toolchain.download]] digest %q is not <algorithm>:<hex>", dl.Digest)
			}
			p.Downloads = append(p.Downloads, dl)
		}
	}
	return p, nil
}

// Encode is the lock's deterministic TOML. Rows are sorted (pins by kind, members, token;
// downloads by platform; keys everywhere), so the bytes are a function of the content. A pack
// section must be a JSON object without nulls (the protocol omits optional fields rather than
// sending null); TOML cannot hold a null.
func (l *Lock) Encode() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(lockHeader)
	if l.Form > 0 {
		fmt.Fprintf(&b, "%s = %d\n", FormKey, l.Form)
	}
	if len(l.Inputs) > 0 {
		b.WriteString("\n[inputs]\n")
		for _, k := range sortedKeys(l.Inputs) {
			fmt.Fprintf(&b, "%s = %s\n", tomlKey(k), tomlString(l.Inputs[k]))
		}
	}
	pins := slices.Clone(l.Toolchains)
	sort.SliceStable(pins, func(i, j int) bool {
		a, c := pins[i], pins[j]
		if a.Kind != c.Kind {
			return a.Kind < c.Kind
		}
		if am, cm := strings.Join(sortedCopy(a.Members), "\x00"), strings.Join(sortedCopy(c.Members), "\x00"); am != cm {
			return am < cm
		}
		return a.Toolchain < c.Toolchain
	})
	for _, p := range pins {
		if !kindRE().MatchString(p.Kind) || !toolchainRE().MatchString(p.Toolchain) || !strings.HasPrefix(p.Toolchain, "toolchain:"+p.Kind+":") {
			return nil, fmt.Errorf("toolchain pin %q of kind %q is not a toolchain:<kind>:<identity> token", p.Toolchain, p.Kind)
		}
		b.WriteString("\n[[toolchain]]\n")
		fmt.Fprintf(&b, "kind = %s\n", tomlString(p.Kind))
		if p.Exact {
			b.WriteString("exact = true\n")
		}
		if len(p.Members) > 0 {
			writeKV(&b, "members", stringsAny(sortedCopy(p.Members)), "")
		}
		if p.Request != "" {
			fmt.Fprintf(&b, "request = %s\n", tomlString(p.Request))
		}
		fmt.Fprintf(&b, "toolchain = %s\n", tomlString(p.Toolchain))
		if p.Vendor != "" {
			fmt.Fprintf(&b, "vendor = %s\n", tomlString(p.Vendor))
		}
		if p.Version != "" {
			fmt.Fprintf(&b, "version = %s\n", tomlString(p.Version))
		}
		dls := slices.Clone(p.Downloads)
		sort.SliceStable(dls, func(i, j int) bool { return dls[i].Platform < dls[j].Platform })
		for _, d := range dls {
			b.WriteString("\n[[toolchain.download]]\n")
			if d.Archive != "" {
				fmt.Fprintf(&b, "archive = %s\n", tomlString(d.Archive))
			}
			fmt.Fprintf(&b, "digest = %s\n", tomlString(d.Digest))
			fmt.Fprintf(&b, "platform = %s\n", tomlString(d.Platform))
			fmt.Fprintf(&b, "url = %s\n", tomlString(d.URL))
		}
	}
	srcs := slices.Clone(l.Sources)
	sort.SliceStable(srcs, func(i, j int) bool { return srcs[i].Name < srcs[j].Name })
	for _, p := range srcs {
		b.WriteString("\n[[source]]\n")
		fmt.Fprintf(&b, "name = %s\n", tomlString(p.Name))
		fmt.Fprintf(&b, "git = %s\n", tomlString(p.Git))
		fmt.Fprintf(&b, "ref = %s\n", tomlString(p.Ref))
		if p.Path != "" {
			fmt.Fprintf(&b, "path = %s\n", tomlString(p.Path))
		}
		fmt.Fprintf(&b, "commit = %s\n", tomlString(p.Commit))
		fmt.Fprintf(&b, "tree = %s\n", tomlString(p.Tree))
	}
	for _, id := range sortedKeys(l.Packs) {
		dec := json.NewDecoder(bytes.NewReader(l.Packs[id]))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("pack section %s: %v", id, err)
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("pack section %s is not a JSON object", id)
		}
		if err := writeTable(&b, []string{"pack", id}, obj, false); err != nil {
			return nil, fmt.Errorf("pack section %s: %v", id, err)
		}
	}
	return b.Bytes(), nil
}

// WriteLock writes the lock to file atomically: a reader never sees half a lock.
func WriteLock(file string, l *Lock) error {
	data, err := l.Encode()
	if err != nil {
		return err
	}
	return cas.WriteFileDurable(file, data, 0o644)
}

// Stale is the parts of the lock whose inputs differ from current (Workspace.LockInputs): a key
// whose digest moved, appeared or went away. Sorted; empty when the lock is fresh.
func (l *Lock) Stale(current map[string]string) []string {
	var out []string
	for k, d := range current {
		if l.Inputs[k] != d {
			out = append(out, k)
		}
	}
	for k := range l.Inputs {
		if _, ok := current[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// LockInputs is the digest of what each part of the lock is produced from: per pack, the manifest
// subtrees the pack is handed for each of its members (and the workspace root's, which the pack
// may inherit) and the contents of the members' truth and lock files, with the lock files of a
// root that is no member; under "core", every member's toolchain requests. Comments, formatting
// and tables of other packs do not count, so an edit to a Go member never stales the Java section.
func (w *Workspace) LockInputs() map[string]string {
	hashes := map[string]*lockHasher{}
	get := func(k string) *lockHasher {
		if h, ok := hashes[k]; ok {
			return h
		}
		h := &lockHasher{}
		hashes[k] = h
		return h
	}
	core := get("core")
	for _, m := range w.members {
		for _, t := range m.Toolchains {
			core.add("member", m.ID, t.Kind, t.Request)
		}
		for _, p := range m.Packs {
			h := get(p)
			h.add("member", m.ID)
			if m.Manifest != nil {
				h.addJSON(m.Manifest.PackTables(p))
			}
			if f := m.From; f != nil && f.Manifest != nil && f.Manifest != m.Manifest {
				// An included member inherits from its own root, which no other entry covers.
				h.add("included-root")
				h.addJSON(f.Manifest.PackTables(p))
			}
			for _, n := range m.Native {
				if n.Pack == p && n.Digest != "" {
					h.add("native", n.File, n.Role, n.Digest)
				}
			}
		}
	}
	if w.Manifest != nil && w.Member(".") == nil {
		for p, h := range hashes {
			if p != "core" {
				h.add("root")
				h.addJSON(w.Manifest.PackTables(p))
			}
		}
	}
	for _, n := range w.rootNative {
		if h := hashes[n.Pack]; h != nil && n.Role == RoleLock && n.Digest != "" {
			h.add("root-native", n.File, n.Digest)
		}
	}
	out := map[string]string{}
	for k, h := range hashes {
		out[k] = "sha256:" + hex.EncodeToString(h.sum())
	}
	return out
}

type lockHasher struct{ b bytes.Buffer }

func (h *lockHasher) add(parts ...string) {
	for _, p := range parts {
		h.b.WriteString(strconv.Itoa(len(p)))
		h.b.WriteByte(':')
		h.b.WriteString(p)
	}
	h.b.WriteByte('\n')
}

func (h *lockHasher) addJSON(v map[string]any) {
	b, _ := json.Marshal(v) // map keys sorted: canonical
	h.add(string(b))
}

func (h *lockHasher) sum() []byte {
	s := sha256.Sum256(h.b.Bytes())
	return s[:]
}

// ---- deterministic TOML writer for pack sections ----

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	sort.Strings(c)
	return c
}

func stringsAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// isTableArray reports whether v is a non-empty array of objects, written as [[…]] rows.
func isTableArray(v any) bool {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return false
	}
	for _, e := range arr {
		if _, ok := e.(map[string]any); !ok {
			return false
		}
	}
	return true
}

// writeTable writes obj as the table at path ([path], or [[path]] for a row of an array of
// tables): its plain keys, then its sub-tables and arrays of tables, each group sorted by key. A
// row leads with its name and version: what it is, on the lines beside its header.
func writeTable(b *bytes.Buffer, path []string, obj map[string]any, isRow bool) error {
	keys := sortedKeys(obj)
	if isRow {
		slices.SortStableFunc(keys, func(x, y string) int { return leading(x) - leading(y) })
		fmt.Fprintf(b, "\n[[%s]]\n", dotted(path))
	} else {
		fmt.Fprintf(b, "\n[%s]\n", dotted(path))
	}
	var nested []string
	for _, k := range keys {
		v := obj[k]
		if _, ok := v.(map[string]any); ok || isTableArray(v) {
			nested = append(nested, k)
			continue
		}
		if err := writeKV(b, k, v, relPath(append(slices.Clone(path[2:]), k))); err != nil {
			return err
		}
	}
	for _, k := range nested {
		sub := append(slices.Clone(path), k)
		switch v := obj[k].(type) {
		case map[string]any:
			if err := writeTable(b, sub, v, false); err != nil {
				return err
			}
		case []any:
			for _, e := range v {
				if err := writeTable(b, sub, e.(map[string]any), true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// leading is a row key's place before the sorted ones.
func leading(key string) int {
	switch key {
	case "name":
		return 0
	case "version":
		return 1
	}
	return 2
}

func dotted(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = tomlKey(p)
	}
	return strings.Join(parts, ".")
}

// writeKV writes key = value; an array of scalars that would pass 100 columns goes one element per
// line, so adding an element is a one-line change.
func writeKV(b *bytes.Buffer, key string, v any, where string) error {
	s, err := inlineValue(v, where)
	if err != nil {
		return err
	}
	line := tomlKey(key) + " = " + s
	if arr, ok := v.([]any); ok && len(line) > 100 && len(arr) > 1 {
		b.WriteString(tomlKey(key) + " = [\n")
		for i, e := range arr {
			es, err := inlineValue(e, fmt.Sprintf("%s[%d]", where, i))
			if err != nil {
				return err
			}
			b.WriteString("  " + es + ",\n")
		}
		b.WriteString("]\n")
		return nil
	}
	b.WriteString(line + "\n")
	return nil
}

func inlineValue(v any, where string) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", fmt.Errorf("%s is null, which TOML cannot hold; omit the field", where)
	case string:
		return tomlString(t), nil
	case bool:
		return strconv.FormatBool(t), nil
	case json.Number:
		s := t.String()
		if strings.ContainsAny(s, ".eE") {
			return s, nil
		}
		if _, err := strconv.ParseInt(s, 10, 64); err != nil {
			return "", fmt.Errorf("%s: %s does not fit a TOML integer", where, s)
		}
		return s, nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case float64:
		s := strconv.FormatFloat(t, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return s, nil
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			s, err := inlineValue(e, fmt.Sprintf("%s[%d]", where, i))
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case map[string]any:
		keys := sortedKeys(t)
		parts := make([]string, len(keys))
		for i, k := range keys {
			s, err := inlineValue(t[k], where+"."+k)
			if err != nil {
				return "", err
			}
			parts[i] = tomlKey(k) + " = " + s
		}
		if len(parts) == 0 {
			return "{}", nil
		}
		return "{ " + strings.Join(parts, ", ") + " }", nil
	default:
		return "", fmt.Errorf("%s: %T is not a JSON value", where, v)
	}
}

// tomlKey is k as one TOML key: bare when it can be, else quoted.
func tomlKey(k string) string {
	for i := range len(k) {
		if c := k[i]; (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return tomlString(k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}

// tomlString is s as a TOML basic string.
func tomlString(s string) string {
	plain := func(r rune) bool { return r >= 0x20 && r < 0x7f && r != '"' && r != '\\' }
	if strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return `"` + s + `"` // what nearly every value of a lock is
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
