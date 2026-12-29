package action

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"jumpkick.build/jk/internal/cas"
)

// Format is the record format this package writes. Parse refuses every other: formats change
// freely before 1.0 and nothing reads an old one.
const Format = 3

// MaxRecordBytes caps what a reader takes as one record; a larger file is not one this package
// wrote.
const MaxRecordBytes = 16 << 20

// Writes says what a record holds, which decides what a second write under its key means. It is
// a closed, language-neutral set beside the open step kind.
type Writes string

const (
	// WritesOutputs: a step's output files, by digest.
	WritesOutputs Writes = "outputs"
	// WritesVerdict: a check that passed and produced nothing; the record is the result.
	WritesVerdict Writes = "verdict"
	// WritesTestMarker: a suite's counts under its stamp, red or green.
	WritesTestMarker Writes = "test-marker"
	// WritesLedger: per-container test outcomes under a suite's stamp, or none when cleared.
	WritesLedger Writes = "ledger"
	// WritesAlias: another key's outputs stored again under this key.
	WritesAlias Writes = "alias"
	// WritesReadSet: one read set of a stable key, as a remote tier keeps it (remotereads.go): a
	// record of the protocol so a store needs nothing new, never a result, never replayed.
	WritesReadSet Writes = "read-set"
)

func writesOf(word string) Writes {
	switch w := Writes(word); w {
	case WritesOutputs, WritesVerdict, WritesTestMarker, WritesLedger, WritesAlias, WritesReadSet:
		return w
	}
	return ""
}

// Once reports whether a store shared by several writers keeps the first record under a key: a
// different second result is a reproducibility finding, not an update.
func (w Writes) Once() bool {
	return w == WritesOutputs || w == WritesVerdict || w == WritesAlias
}

// Derived-token roles: tokens a record's consumers key on, so a reader without the blobs can
// still compute the keys downstream.
const (
	// RoleInterface: the interface consumers build against (a pack computes it).
	RoleInterface = "interface"
	// RoleContent: the content identity of the outputs as a whole.
	RoleContent = "content"
	// RolePayload: the digest of the one artifact the record restores.
	RolePayload = "payload"
)

// Output is one recorded output: a blob, or a marker scalar (a count, a short status) that
// names no file.
type Output struct {
	Blob   cas.Digest
	Size   int64 // bytes of the blob; -1 when the record does not say
	Marker string
}

// BlobOutput is an output that is a blob of size bytes (-1: not known).
func BlobOutput(d cas.Digest, size int64) Output { return Output{Blob: d, Size: size} }

// MarkerOutput is an output that is a marker scalar.
func MarkerOutput(v string) Output { return Output{Marker: v, Size: -1} }

// IsBlob reports whether o names a blob.
func (o Output) IsBlob() bool { return o.Marker == "" }

// Record is one action-cache record. See the package doc for its text form.
type Record struct {
	Task       string
	Key        Key
	Kind       string
	Writes     Writes
	Created    time.Time // zero when not recorded
	Producer   string
	Host       string
	Toolchains []Toolchain
	Target     string
	Wall       int64 // milliseconds; negative when not recorded
	HostOnly   bool
	// ReadsOf is the stable key whose read set keyed this record (Spec.WithReads); zero for a
	// record under its stable key. The prune keeps a stable key's read sets while a record
	// names it.
	ReadsOf Key
	Derived map[string]string
	Inputs  map[string]string
	Env     map[string]string
	Outputs map[string]Output
	Exec    []string // outputs restored executable, sorted
	Said    []string
}

// Blobs returns the distinct blobs the record names, with the largest size it records for each.
func (r *Record) Blobs() map[cas.Digest]int64 {
	out := map[cas.Digest]int64{}
	for _, o := range r.Outputs {
		if o.IsBlob() {
			if s, ok := out[o.Blob]; !ok || o.Size > s {
				out[o.Blob] = o.Size
			}
		}
	}
	return out
}

// TotalBytes is the bytes of every distinct blob the record names, from its recorded sizes.
func (r *Record) TotalBytes() int64 {
	var n int64
	for _, s := range r.Blobs() {
		if s > 0 {
			n += s
		}
	}
	return n
}

// IsExec reports whether output rel is restored executable.
func (r *Record) IsExec(rel string) bool {
	_, ok := slices.BinarySearch(r.Exec, rel)
	return ok
}

// ErrTorn is wrapped by Parse's error for a record cut short: no END line, an END that
// disagrees with the OUTPUT lines, a line after END, a missing TASK or KEY, or a line whose
// value does not read. Every reader takes it as a miss.
var ErrTorn = errors.New("action record torn")

// ErrRefused is wrapped by Parse's error for a record that is whole but not safe to trust.
var ErrRefused = errors.New("action record refused")

func torn(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrTorn}, args...)...)
}

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// Parse reads a record stored under want. The record is untrusted input: it may come from a
// restored CI cache or another machine. Lines it does not know are skipped.
func Parse(data []byte, want Key) (*Record, error) {
	if len(data) > MaxRecordBytes {
		return nil, refused("%d bytes is larger than any record", len(data))
	}
	r := &Record{
		Wall:    -1,
		Derived: map[string]string{},
		Inputs:  map[string]string{},
		Env:     map[string]string{},
		Outputs: map[string]Output{},
	}
	var (
		haveTask, haveKey bool
		format            = 0
		declared          = -1
		toolchains        = map[Toolchain]bool{}
		exec              = map[string]bool{}
	)
	for len(data) > 0 {
		var line []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			line, data = data, nil
		}
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(bytes.TrimLeft(line, " \t")) == 0 {
			continue
		}
		if declared >= 0 {
			return nil, torn("record continues past its END line")
		}
		tag, body, found := strings.Cut(string(line), " ")
		if !found {
			continue // not a line this reader knows
		}
		switch tag {
		case "END":
			n, err := strconv.Atoi(body)
			if err != nil || n < 0 {
				return nil, torn("END %q", body)
			}
			declared = n
		case "TASK":
			if haveTask {
				return nil, refused("two TASK lines")
			}
			task := decodeValue(body)
			if !isTask(task) {
				return nil, torn("TASK %q", body)
			}
			r.Task, haveTask = task, true
		case "KEY":
			if haveKey {
				return nil, refused("two KEY lines")
			}
			k, err := ParseKey(body)
			if err != nil {
				return nil, torn("KEY %q", body)
			}
			r.Key, haveKey = k, true
		case "FORMAT":
			n, err := strconv.Atoi(body)
			if err != nil {
				return nil, torn("FORMAT %q", body)
			}
			format = n
		case "KIND", "PRODUCER", "HOST", "TARGET":
			if !isWord(body) {
				return nil, torn("%s %q", tag, body)
			}
			switch tag {
			case "KIND":
				r.Kind = body
			case "PRODUCER":
				r.Producer = body
			case "HOST":
				r.Host = body
			default:
				r.Target = body
			}
		case "WRITES":
			r.Writes = writesOf(body)
		case "CREATED":
			t, err := time.Parse(time.RFC3339Nano, body)
			if err != nil {
				return nil, torn("CREATED %q", body)
			}
			r.Created = t.UTC()
		case "TOOLCHAIN":
			t, err := ParseToolchain(body)
			if err != nil {
				return nil, torn("TOOLCHAIN: %v", err)
			}
			toolchains[t] = true
		case "WALL":
			n, err := strconv.ParseInt(body, 10, 64)
			if err != nil || n < 0 {
				return nil, torn("WALL %q", body)
			}
			r.Wall = n
		case "SCOPE":
			if body == "host" {
				r.HostOnly = true
			}
		case "READS":
			k, err := ParseKey(body)
			if err != nil {
				return nil, torn("READS %q", body)
			}
			r.ReadsOf = k
		case "DERIVED":
			role, token, ok := strings.Cut(body, " ")
			if ok && isWord(role) && isWord(token) {
				r.Derived[role] = token
			}
		case "INPUT":
			value, name, ok := strings.Cut(body, " ")
			if !ok || !validName(name) {
				return nil, torn("INPUT %q", body)
			}
			r.Inputs[name] = decodeValue(value)
		case "ENV":
			value, name, ok := strings.Cut(body, " ")
			if !ok || !IsEnvName(name) || !isWord(value) {
				return nil, torn("ENV %q", body)
			}
			r.Env[name] = value
		case "OUTPUT":
			value, path, ok := strings.Cut(body, " ")
			if !ok {
				return nil, torn("OUTPUT %q", body)
			}
			if !IsSafeRelative(path) {
				return nil, refused("OUTPUT path is not a plain relative path: %q", path)
			}
			if _, dup := r.Outputs[path]; dup {
				return nil, refused("two OUTPUT lines for %q", path)
			}
			o, err := parseOutputValue(decodeValue(value))
			if err != nil {
				return nil, err
			}
			r.Outputs[path] = o
		case "EXEC":
			if !IsSafeRelative(body) {
				return nil, refused("EXEC path is not a plain relative path: %q", body)
			}
			exec[body] = true
		case "SAID":
			r.Said = append(r.Said, body)
		}
	}
	if declared < 0 {
		return nil, torn("no END line")
	}
	if declared != len(r.Outputs) {
		return nil, torn("END %d for %d outputs", declared, len(r.Outputs))
	}
	if !haveTask || !haveKey {
		return nil, torn("no TASK or KEY line")
	}
	if r.Key != want {
		return nil, refused("record under %s names key %s", want, r.Key)
	}
	if format != Format {
		return nil, refused("record format %d; this reader reads %d", format, Format)
	}
	for t := range toolchains {
		r.Toolchains = append(r.Toolchains, t)
	}
	sortToolchains(r.Toolchains)
	for e := range exec {
		r.Exec = append(r.Exec, e)
	}
	slices.Sort(r.Exec)
	return r, nil
}

func parseOutputValue(v string) (Output, error) {
	if len(v) >= 64 && cas.IsDigest(v[:64]) {
		d, _ := cas.ParseDigest(v[:64])
		switch {
		case len(v) == 64:
			return BlobOutput(d, -1), nil
		case v[64] == '/' && isSize(v[65:]):
			n, _ := strconv.ParseInt(v[65:], 10, 64)
			return BlobOutput(d, n), nil
		}
	}
	if !IsMarker(v) {
		return Output{}, refused("OUTPUT value is neither a digest nor a marker: %q", v)
	}
	return MarkerOutput(v), nil
}

func isSize(s string) bool {
	if s == "" || len(s) > 18 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sortToolchains(ts []Toolchain) {
	slices.SortFunc(ts, func(a, b Toolchain) int { return strings.Compare(a.String(), b.String()) })
}

// MarshalText writes the record. The output is a function of the record alone: every set is
// sorted. It refuses a record Parse would not read back as the same record.
func (r *Record) MarshalText() ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	line := func(parts ...string) {
		for i, p := range parts {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(p)
		}
		b.WriteByte('\n')
	}
	line("TASK", encodeValue(r.Task))
	line("KEY", r.Key.String())
	line("FORMAT", strconv.Itoa(Format))
	if r.Kind != "" {
		line("KIND", r.Kind)
	}
	if r.Writes != "" {
		line("WRITES", string(r.Writes))
	}
	if !r.Created.IsZero() {
		line("CREATED", r.Created.UTC().Format(time.RFC3339Nano))
	}
	if r.Producer != "" {
		line("PRODUCER", r.Producer)
	}
	if r.Host != "" {
		line("HOST", r.Host)
	}
	tcs := slices.Clone(r.Toolchains)
	sortToolchains(tcs)
	for i, t := range tcs {
		if i == 0 || t != tcs[i-1] {
			line("TOOLCHAIN", t.String())
		}
	}
	if r.Target != "" {
		line("TARGET", r.Target)
	}
	if r.Wall >= 0 {
		line("WALL", strconv.FormatInt(r.Wall, 10))
	}
	if r.HostOnly {
		line("SCOPE", "host")
	}
	if !r.ReadsOf.IsZero() {
		line("READS", r.ReadsOf.String())
	}
	for _, k := range slices.Sorted(maps.Keys(r.Derived)) {
		line("DERIVED", k, r.Derived[k])
	}
	for _, k := range slices.Sorted(maps.Keys(r.Inputs)) {
		line("INPUT", encodeValue(r.Inputs[k]), k)
	}
	for _, k := range slices.Sorted(maps.Keys(r.Env)) {
		line("ENV", r.Env[k], k)
	}
	for _, k := range slices.Sorted(maps.Keys(r.Outputs)) {
		o := r.Outputs[k]
		v := encodeValue(o.Marker)
		if o.IsBlob() {
			v = o.Blob.String()
			if o.Size >= 0 {
				v += "/" + strconv.FormatInt(o.Size, 10)
			}
		}
		line("OUTPUT", v, k)
	}
	execs := slices.Clone(r.Exec)
	slices.Sort(execs)
	for _, e := range slices.Compact(execs) {
		line("EXEC", e)
	}
	for _, s := range r.Said {
		line("SAID", foldLine(s))
	}
	line("END", strconv.Itoa(len(r.Outputs)))
	return b.Bytes(), nil
}

func (r *Record) validate() error {
	if !isTask(r.Task) {
		return fmt.Errorf("record task %q: want a name with no control character", r.Task)
	}
	for name, v := range map[string]string{"kind": r.Kind, "producer": r.Producer, "host": r.Host, "target": r.Target} {
		if v != "" && !isWord(v) {
			return fmt.Errorf("record %s %q: want one word", name, v)
		}
	}
	if r.Writes != "" && writesOf(string(r.Writes)) == "" {
		return fmt.Errorf("record writes %q: not a word this package knows", r.Writes)
	}
	for _, t := range r.Toolchains {
		if err := t.Validate(); err != nil {
			return err
		}
	}
	for role, token := range r.Derived {
		if !isWord(role) || !isWord(token) {
			return fmt.Errorf("derived %q %q: want two words", role, token)
		}
	}
	for name := range r.Inputs {
		if !validName(name) {
			return fmt.Errorf("input name %q: want no line break and no leading space", name)
		}
	}
	for name, v := range r.Env {
		if !IsEnvName(name) || !isWord(v) {
			return fmt.Errorf("env %q %q: want a variable name and a word", name, v)
		}
	}
	for path, o := range r.Outputs {
		if !IsSafeRelative(path) {
			return fmt.Errorf("output path %q: not a plain relative path", path)
		}
		if !o.IsBlob() && (!IsMarker(o.Marker) || looksLikeBlob(o.Marker)) {
			return fmt.Errorf("output %q marker %q: not a marker a reader takes back as one", path, o.Marker)
		}
		if o.IsBlob() && o.Size >= 1e18 {
			return fmt.Errorf("output %q size %d: too large to record", path, o.Size)
		}
	}
	for _, e := range r.Exec {
		if !IsSafeRelative(e) {
			return fmt.Errorf("exec path %q: not a plain relative path", e)
		}
	}
	return nil
}

// looksLikeBlob: a marker a reader would take back as a blob.
func looksLikeBlob(v string) bool {
	o, err := parseOutputValue(v)
	return err == nil && o.IsBlob()
}

// validName: an INPUT name is everything after the value's space, so it may hold spaces but no
// line break, and must not start with a space (that would read as part of the separator).
// IsEnvName reports whether n can name an environment variable in a key and a record: anything
// some platform's environment holds but "=" (which ends the name) and NUL (which ends the entry),
// and, since a record's ENV line ends with the name, no line break or leading space. Windows
// allows spaces and punctuation in names ("IntelliJ IDEA", "ProgramFiles(x86)"), and a pack
// that keys the job's whole environment must be able to name each of them.
func IsEnvName(n string) bool {
	return validName(n) && !strings.ContainsAny(n, "=\x00")
}

func validName(s string) bool {
	return s != "" && s[0] != ' ' && !strings.ContainsAny(s, "\r\n")
}

func foldLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// IsSafeRelative reports whether rel is a path a restore may resolve under its directory:
// non-empty, /-separated, not absolute (no leading /, no drive letter), no backslash or control
// character, and no empty, . or .. segment.
func IsSafeRelative(rel string) bool {
	if rel == "" || rel[0] == '/' {
		return false
	}
	if len(rel) >= 2 && rel[1] == ':' && unicode.IsLetter(rune(rel[0])) {
		return false
	}
	for _, c := range rel {
		if c == '\\' || unicode.IsControl(c) {
			return false
		}
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// IsMarker reports whether v may be an OUTPUT marker scalar: non-empty, naming no path (no /,
// backslash or control character, not . or ..).
func IsMarker(v string) bool {
	if v == "" || v == "." || v == ".." {
		return false
	}
	for _, c := range v {
		if c == '/' || c == '\\' || unicode.IsControl(c) {
			return false
		}
	}
	return true
}

// encodeValue percent-encodes %, space, CR and LF: a value is split from its name at the first
// space and the record is read a line at a time.
func encodeValue(v string) string {
	if !strings.ContainsAny(v, "% \r\n") {
		return v
	}
	return strings.NewReplacer("%", "%25", " ", "%20", "\r", "%0D", "\n", "%0A").Replace(v)
}

func decodeValue(v string) string {
	if !strings.Contains(v, "%") {
		return v
	}
	var sb strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '%' && i+2 < len(v) {
			switch v[i+1 : i+3] {
			case "25":
				sb.WriteByte('%')
				i += 2
				continue
			case "20":
				sb.WriteByte(' ')
				i += 2
				continue
			case "0D":
				sb.WriteByte('\r')
				i += 2
				continue
			case "0A":
				sb.WriteByte('\n')
				i += 2
				continue
			}
		}
		sb.WriteByte(v[i])
	}
	return sb.String()
}

// --- sharing ---------------------------------------------------------------------------------

// Namespaces is the set of step-kind namespaces whose replay rules this jk knows. A record of a
// kind outside it is read and carried like any other, but never leaves the machine. Packs add
// their namespaces; nothing here lists one.
type Namespaces map[string]bool

// ValidKind reports whether kind has the namespaced shape <namespace>:<step>, with namespace
// [a-z][a-z0-9-]* and step [a-z0-9][a-z0-9.-]*.
func ValidKind(kind string) bool {
	ns, step, ok := strings.Cut(kind, ":")
	if !ok || !isNamespace(ns) || step == "" {
		return false
	}
	for i := 0; i < len(step); i++ {
		c := step[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || i > 0 && (c == '.' || c == '-')) {
			return false
		}
	}
	return true
}

// Knows reports whether kind is well formed and in one of the namespaces.
func (n Namespaces) Knows(kind string) bool {
	if !ValidKind(kind) {
		return false
	}
	ns, _, _ := strings.Cut(kind, ":")
	return n[ns]
}

// Shareable reports whether r may go to a store others read: only a result this jk would
// replay on the machine that produced it. Outputs and aliases are (when every output is a
// blob), verdicts are, a test marker only when its tests.failed count is zero, a ledger only
// when it holds at least one container and every one passed. A record with no WRITES, of a kind
// outside known, or marked host-only stays on its machine.
func (r *Record) Shareable(known Namespaces) bool {
	if r.Writes == "" || !known.Knows(r.Kind) || r.HostOnly {
		return false
	}
	switch r.Writes {
	case WritesOutputs, WritesAlias:
		if len(r.Outputs) == 0 {
			return false
		}
		for _, o := range r.Outputs {
			if !o.IsBlob() {
				return false
			}
		}
		return true
	case WritesVerdict:
		return len(r.Outputs) == 0
	case WritesTestMarker:
		o, ok := r.Outputs["tests.failed"]
		return ok && !o.IsBlob() && zeroCount(o.Marker)
	case WritesLedger:
		if len(r.Outputs) == 0 {
			return false
		}
		for _, o := range r.Outputs {
			if o.IsBlob() || !greenLedgerValue(o.Marker) {
				return false
			}
		}
		return true
	}
	return false
}

func zeroCount(s string) bool {
	if !isSize(s) {
		return false
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n == 0
}

// greenLedgerValue: tests,failed,skipped,ranAt,millis with failed zero.
func greenLedgerValue(v string) bool {
	parts := strings.Split(v, ",")
	if len(parts) != 5 || !zeroCount(parts[1]) {
		return false
	}
	for _, p := range parts {
		if !isSize(p) {
			return false
		}
	}
	return true
}

// Withheld is what a shared record holds in place of an environment value's digest.
const Withheld = "-"

// Shared returns the record as it may leave this machine for a shared store, or an error
// wrapping ErrRefused when it is not Shareable. It keeps TASK, KEY, the header, OUTPUT and EXEC
// lines and the INPUT lines that name nothing of this machine; an input whose name or value holds
// an absolute path anywhere, or the user's home, stays here, and so does every SAID line (a tool's
// message names files by absolute path). ENV lines, and INPUT lines a value
// was sealed into (EnvSeal), keep their names and withhold their values. No key hashes any of this,
// so the hit it serves is the same.
func (r *Record) Shared(known Namespaces) (*Record, error) {
	if !r.Shareable(known) {
		return nil, refused("a %q record of kind %q that this jk would not replay does not leave the machine", r.Writes, r.Kind)
	}
	home, _ := os.UserHomeDir()
	header := []string{r.Task, r.Kind, r.Producer, r.Target}
	for _, t := range r.Toolchains {
		header = append(header, t.String())
	}
	for role, token := range r.Derived {
		header = append(header, role, token)
	}
	for _, o := range r.Outputs {
		header = append(header, o.Marker)
	}
	header = append(header, slices.Collect(maps.Keys(r.Env))...)
	for _, h := range header {
		if namesMachinePath(h, home) {
			return nil, refused("a record of kind %q whose header names a path of this machine does not leave it", r.Kind)
		}
	}
	c := *r
	c.Said = nil
	c.Inputs = map[string]string{}
	for k, v := range r.Inputs {
		if namesMachinePath(k, home) || namesMachinePath(v, home) {
			continue
		}
		if strings.HasPrefix(v, sealed) {
			v = Withheld
		}
		c.Inputs[k] = v
	}
	c.Env = map[string]string{}
	for k := range r.Env {
		c.Env[k] = Withheld
	}
	c.Derived = cloneMap(r.Derived)
	c.Outputs = cloneMap(r.Outputs)
	c.Exec = slices.Clone(r.Exec)
	c.Toolchains = slices.Clone(r.Toolchains)
	return &c, nil
}

func cloneMap[V any](m map[string]V) map[string]V {
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// machinePath finds an absolute path anywhere in a text: alone, after a prefix (cp:/opt/x), in a
// list or a JSON text (["/opt/x"]), in an option (-Dx=/opt/x, -I/opt/x) or as a file: URL. A slash
// after what a name is made of is inside a relative path or a web address, and one with no name
// after it is no path. On the safe side: a text that only looks like a path (a URL's own path, "/app")
// is one.
var machinePath = regexp.MustCompile(strings.Join([]string{
	`^[/\\]`,
	`(?:^|[^\pL\pN_.~*)}\]%/-]|\\[nrt]|\\u[0-9a-fA-F]{4}|(?:^|[^\pL\pN_./-])-[\pL])/[\pL\pN_.~@%+$-]`,
	`file:/`,
	`(?:^|[^\pL\pN])[A-Za-z]:[/\\]`, // C:\x, C:/x, and C:\\x in a JSON text
	`(?:^|[^\\])\\\\(?:\\\\)?[\pL\pN.?_-]+\\`, // \\server\share
}, "|"))

// namesMachinePath reports whether text spells a path of this machine: an absolute one anywhere in
// it (machinePath), or the user's home.
func namesMachinePath(text, home string) bool {
	if len(home) > 1 {
		for _, h := range []string{home, strings.ReplaceAll(home, `\`, "/"), strings.ReplaceAll(home, `\`, `\\`)} {
			if strings.Contains(text, h) {
				return true
			}
		}
	}
	return machinePath.MatchString(text)
}
