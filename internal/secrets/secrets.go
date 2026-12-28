// Package secrets masks secret values in text that leaves jkd: job events, and through them the
// journal (details transcript, record, results file) and every client stream; and what processes
// print and report, before jk keeps it (Set.Line): captured streams, test reports, jkd's log.
//
// Only what the project declares is looked at, never the rest of the environment nor the text itself. A
// variable a .env file declares holds a secret when its name reads as a credential (LooksSecret), or
// when its value looks like one (InValue); the value is the effective one, whichever layer supplied it
// (the environment shadowing the file is the usual CI shape, and the shadowing value is the one that
// reaches the output). A name a manifest declares for a process to take from the environment is secret
// when the name reads as a credential, and so is what a manifest's credential-named setting expands to
// (Expanded).
//
// A value held for its name is masked wherever it stands, in a path or a test's name too, however
// ordinary a word it is. What jk prints to be run is then not written with a Mask in it, which would
// select nothing: it names less, and so runs more (internal/journal, rerunTests).
package secrets

import (
	"bytes"
	"cmp"
	"encoding/json"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/osfile"
)

// Mask is what a secret becomes.
const Mask = "***"

// MinLength is the shortest value masked: without a floor a .env holding DB_PASSWORD=test would turn
// every "test" in build output into Mask.
const MinLength = 6

// Set is what a job holds secret: values, and the variables a credential is taken from. It only
// grows (Add), as the job learns of more of its workspace, and is safe for concurrent use. The nil
// *Set masks nothing.
type Set struct {
	add  sync.Mutex
	held atomic.Pointer[held]
	all  *Set // what it learns, this one learns too (Part)
}

// held is a Set at one moment, never changed.
type held struct {
	values  []string // longest first, then by value
	escaped [][]byte // each value as it appears inside a JSON string
	raw     [][]byte // each value
	special []bool   // whether a format may write the value another way
	vars    []string
}

// New is the set of values.
func New(values ...string) *Set {
	s := &Set{}
	s.Add(values, nil)
	return s
}

// Part is an empty set whose values s gets as well: a job's, of what jkd as a whole holds secret. A
// part of the nil *Set is a set of its own.
func (s *Set) Part() *Set { return &Set{all: s} }

// Add puts into the set the values at least MinLength long, and vars, the names of variables a
// credential is taken from. A value of several lines is masked whole and by each of its lines:
// output is recorded a line at a time.
func (s *Set) Add(values, vars []string) {
	if s.all != nil {
		s.all.Add(values, vars)
	}
	s.add.Lock()
	defer s.add.Unlock()
	h := &held{}
	if was := s.held.Load(); was != nil {
		h.values, h.vars = slices.Clone(was.values), slices.Clone(was.vars)
	}
	known := len(h.values)
	take := func(v string) {
		if len(v) >= MinLength && !slices.Contains(h.values, v) {
			h.values = append(h.values, v)
		}
	}
	for _, v := range values {
		take(v)
		if !strings.ContainsAny(v, "\r\n") {
			continue
		}
		for line := range strings.FieldsFuncSeq(v, func(r rune) bool { return r == '\r' || r == '\n' }) {
			take(strings.TrimSpace(line))
		}
	}
	if len(h.values) == known && !slices.ContainsFunc(vars, func(v string) bool { return !slices.Contains(h.vars, v) }) {
		return // nothing new
	}
	slices.SortFunc(h.values, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	})
	for _, v := range h.values {
		enc, _ := json.Marshal(v)
		h.escaped = append(h.escaped, enc[1:len(enc)-1])
		h.raw = append(h.raw, []byte(v))
		h.special = append(h.special, special(v))
	}
	h.vars = append(h.vars, vars...)
	slices.Sort(h.vars)
	h.vars = slices.Compact(h.vars)
	s.held.Store(h)
}

// now is the set as it is; a nil one is empty.
func (s *Set) now() *held {
	if s != nil {
		if h := s.held.Load(); h != nil {
			return h
		}
	}
	return &held{}
}

// Len is how many values the set holds.
func (s *Set) Len() int { return len(s.now().values) }

// Credential reports whether a variable is a credential: its name LooksSecret, or one is taken
// from it, whatever its value.
func (s *Set) Credential(variable string) bool {
	return LooksSecret(variable) || slices.ContainsFunc(s.now().vars, func(v string) bool { return strings.EqualFold(v, variable) })
}

// String replaces every occurrence of a secret in text with Mask. Secrets that overlap are masked
// together, so no piece of either is left.
func (s *Set) String(text string) string { return s.now().mask(text) }

func (h *held) mask(text string) string {
	spans := h.spans(text)
	if len(spans) == 0 {
		return text
	}
	return replaced(text, spans)
}

// spans are where text holds a secret, one after the other for each.
func (h *held) spans(text string) [][2]int {
	var spans [][2]int
	for _, v := range h.values {
		for from := 0; ; {
			i := strings.Index(text[from:], v)
			if i < 0 {
				break
			}
			spans = append(spans, [2]int{from + i, from + i + len(v)})
			from += i + 1
		}
	}
	return spans
}

// JSON masks every secret inside the string values of a JSON document (a label, an output line, a
// diagnostic's message or stack); numbers, booleans and object keys are left alone. A document
// that holds no secret is returned as it came, byte for byte; one that does is re-encoded. Text
// that is not JSON has the secrets' JSON renderings masked in its raw bytes rather than let
// through.
func (s *Set) JSON(data []byte) []byte {
	h := s.now()
	if !h.inJSON(data) {
		return data
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		out := data
		for _, e := range h.escaped {
			out = bytes.ReplaceAll(out, e, []byte(Mask))
		}
		return out
	}
	out, err := json.Marshal(h.value(v))
	if err != nil {
		return []byte(`{}`)
	}
	return out
}

// InJSON reports whether a secret appears inside data, as it would inside a JSON string.
func (s *Set) InJSON(data []byte) bool { return s.now().inJSON(data) }

// In reports whether a secret appears in text.
func (s *Set) In(text string) bool {
	return slices.ContainsFunc(s.now().values, func(v string) bool { return strings.Contains(text, v) })
}

func (h *held) inJSON(data []byte) bool {
	for _, e := range h.escaped {
		if bytes.Contains(data, e) {
			return true
		}
	}
	return false
}

func (h *held) value(v any) any {
	switch t := v.(type) {
	case string:
		return h.mask(t)
	case []any:
		for i := range t {
			t[i] = h.value(t[i])
		}
	case map[string]any:
		for k, e := range t {
			t[k] = h.value(e)
		}
	}
	return v
}

// secretWords mark a declared name as a credential wherever they stand in it.
var secretWords = []string{"TOKEN", "SECRET", "KEY", "PASSWORD", "PASSWD", "PASSPHRASE", "PASSCODE", "PASSWRD", "CREDENTIAL"}

// shortWords mark one only as a word of its own (BASIC_AUTH, npm_config__auth, DB_PWD, GITHUB_PAT):
// within a longer word they say something else (AUTHOR, COMPASS, PATH).
var shortWords = []string{"AUTH", "OAUTH", "PWD", "PASS", "SSHPASS", "PGPASS", "PW", "PAT", "DSN", "CRED", "CREDS", "BEARER", "JWT",
	"PSK", "OTP", "TOTP", "SALT", "PIN"}

// lookupWords stand before a final KEY that opens nothing: what a cache, a table or a queue files
// a thing under, or the public half of a pair. A word credentials use too (a routing key, a primary
// key) is not one: a harmless value taken for a secret costs less than the reverse.
var lookupWords = []string{"CACHE", "FOREIGN", "INDEX", "PARTITION", "PUBLIC", "SHARD", "SORT"}

// LooksSecret reports whether a declared variable name reads as a credential: it has one of
// secretWords in it, or one of shortWords as a word of its own, in any case. A name whose one such word is a final KEY after one of lookupWords does not
// (CACHE_KEY, sort-key, publicKey), but the key of a remote cache does; nor does one of placeNames
// (PWD).
func LooksSecret(name string) bool {
	if namesPlace(name) {
		return false
	}
	words := nameWords(name)
	return saysSecret(words) && !namesLookupKey(words)
}

// nameWords are name's words in upper case: what separators part, and a capital after a small
// letter.
func nameWords(name string) []string {
	var words []string
	start, prev := 0, rune(0)
	for i, r := range name + "_" {
		sep := !unicode.IsLetter(r) && !unicode.IsDigit(r)
		if sep || unicode.IsUpper(r) && unicode.IsLower(prev) {
			if i > start {
				words = append(words, strings.ToUpper(name[start:i]))
			}
			start = i
			if sep {
				start += utf8.RuneLen(r)
			}
		}
		prev = r
	}
	return words
}

func saysSecret(words []string) bool {
	return slices.ContainsFunc(words, func(word string) bool {
		return slices.Contains(shortWords, word) ||
			slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(word, w) })
	})
}

func namesLookupKey(words []string) bool {
	n := len(words)
	return n >= 2 && words[n-1] == "KEY" && slices.Contains(lookupWords, words[n-2]) &&
		!(n >= 3 && words[n-2] == "CACHE" && words[n-3] == "REMOTE") && !saysSecret(words[:n-1])
}

// placeNames are the variables that say which machine this is, who is on it and where things are.
// Their values stand in every path, so none is a secret by itself.
var placeNames = []string{
	"HOME", "USER", "LOGNAME", "HOSTNAME", "PATH", "PWD", "OLDPWD", "SHELL", "TMPDIR", "TMP", "TEMP",
	"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME",
	"USERPROFILE", "USERNAME", "USERDOMAIN", "COMPUTERNAME", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA",
	"PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)", "SYSTEMDRIVE", "SYSTEMROOT", "WINDIR", "PUBLIC",
	"JK_HOME", "SSH_AUTH_SOCK",
}

// namesPlace reports whether a variable is one of placeNames, in any case (Windows spells them so).
func namesPlace(name string) bool { return slices.Contains(placeNames, strings.ToUpper(name)) }

// OutsidePaths is values without those that are one of dirs, the job's own directories, or a
// directory above one: masked, they would leave no path of the output readable. A directory is known
// as it is given and as the system resolves it, on Windows by its short names too, in any letter
// case, with either separator and under \\?\.
//
// A value is compared as text and never looked up: it may lie on a mount whose server is gone, and a
// job waits for this. So one that names a directory by another link than the job was given is kept.
func OutsidePaths(values []string, dirs ...string) []string {
	return outsidePaths(values, dirs, lookUp)
}

// outsidePaths is OutsidePaths, asking look (lookUp) for the spellings of each of dirs, and only
// when a value reads as an absolute path.
func outsidePaths(values, dirs []string, look func(dir string) [][]string) []string {
	held := sync.OnceValue(func() (paths [][][]string) {
		for _, d := range dirs {
			if d = pathText(d); d == "" {
				continue
			}
			for _, spellings := range look(d) {
				var p [][]string
				for _, s := range spellings {
					p = append(p, strings.Split(comparablePath(s), "/"))
				}
				paths = append(paths, p)
			}
		}
		return paths
	})
	return slices.DeleteFunc(slices.Clone(values), func(v string) bool {
		v = comparablePath(pathText(v))
		if v == "" {
			return true
		}
		if v[0] != '/' && (len(v) < 2 || v[1] != ':') {
			return false
		}
		names := strings.Split(v, "/")
		return slices.ContainsFunc(held(), func(p [][]string) bool { return namesAbove(names, p) })
	})
}

// namesAbove reports whether names are the first of a path's, each in any of the path's spellings:
// one path may mix Windows' short names with long ones.
func namesAbove(names []string, spellings [][]string) bool {
	for i, n := range names {
		if !slices.ContainsFunc(spellings, func(s []string) bool { return i < len(s) && s[i] == n }) {
			return false
		}
	}
	return true
}

// lookUp is how the system spells dir, a directory of the job: as given and resolved, each with its
// other spellings, which have as many names. One on a share or a mapped drive is as given alone:
// its server is not asked again.
func lookUp(dir string) [][]string {
	if osfile.RemoteVolume(dir) != "" || osfile.NetworkDrive(dir) {
		return [][]string{{dir}}
	}
	real := osfile.RealPath(dir)
	out := [][]string{{dir, osfile.LongPath(dir), osfile.ShortPath(dir)}}
	if real != dir && osfile.RemoteVolume(real) == "" {
		out = append(out, []string{real, osfile.ShortPath(real)})
	} else if real != dir {
		out = append(out, []string{real})
	}
	return out
}

// pathText is p as a path is written: with no space around it, nor on Windows a namespace before it.
func pathText(p string) string {
	p = strings.TrimSpace(p)
	if runtime.GOOS == "windows" {
		p = withoutNamespace(p)
	}
	return p
}

// comparablePath is p with forward slashes and none at its end, and in lower case on Windows.
func comparablePath(p string) string {
	if p == "" {
		return ""
	}
	p = strings.TrimRight(path.Clean(strings.ReplaceAll(p, `\`, "/")), "/")
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// withoutNamespace is a Windows path of a drive without the \\?\ or \??\ before it (\\?\C:\x is
// C:\x), in either separator; any other text is as it was.
func withoutNamespace(p string) string {
	if len(p) < 6 {
		return p
	}
	if ns := strings.ReplaceAll(p[:4], "/", `\`); (ns == `\\?\` || ns == `\??\`) && p[5] == ':' {
		return p[4:]
	}
	return p
}

// Declared is the secret values of work in dirs whose environment is lookup: what is secret (Of) of the
// effective value of every name a dirs' .env file declares (lookup's when it has the name, else the
// file's), and lookup's value of every name in forwarded (names a manifest takes from the environment)
// that LooksSecret.
func Declared(dirs, forwarded []string, lookup func(string) (string, bool)) []string {
	var out []string
	for _, d := range dirs {
		for name, v := range ReadDotEnv(filepath.Join(d, ".env")) {
			if ev, ok := lookup(name); ok {
				v = ev
			}
			out = append(out, Of(name, v)...)
		}
	}
	for _, name := range forwarded {
		if v, ok := lookup(name); ok && LooksSecret(name) {
			out = append(out, v)
		}
	}
	return out
}

// Setting is a manifest's value that refers to environment variables: Name is the key it is set
// under (the variable a process gets, a login's key), Value the text with its ${NAME} or
// ${env:NAME} references.
type Setting struct {
	Name, Value string
}

// settingRef is a variable a setting refers to, before the text that follows it.
type settingRef struct {
	name, text string
}

// parse is the setting's value as the text before its first reference, and the references.
func (s Setting) parse() (head string, refs []settingRef) {
	var text strings.Builder
	settle := func() {
		if len(refs) == 0 {
			head = text.String()
		} else {
			refs[len(refs)-1].text = text.String()
		}
		text.Reset()
	}
	rest := s.Value
	for {
		i := strings.Index(rest, "${")
		if i < 0 {
			break
		}
		end := strings.IndexByte(rest[i:], '}')
		if end < 0 {
			break
		}
		name := strings.TrimPrefix(rest[i+2:i+end], "env:")
		if !validEnvKey(name) { // another vocabulary's placeholder: text
			text.WriteString(rest[:i+1])
			rest = rest[i+1:]
			continue
		}
		text.WriteString(rest[:i])
		settle()
		refs = append(refs, settingRef{name: name})
		rest = rest[i+end+1:]
	}
	text.WriteString(rest)
	settle()
	return head, refs
}

// takesSecret reports whether a variable the setting refers to is taken as a credential: the
// setting's name or its own LooksSecret, and it is no place.
func (s Setting) takesSecret(variable string) bool {
	return !namesPlace(variable) && (LooksSecret(s.Name) || LooksSecret(variable))
}

// CredentialVars are the variables settings take a credential from, whatever they are called and
// whether or not they are set: what is made of one is a credential however short its value.
func CredentialVars(settings []Setting) []string {
	var out []string
	for _, s := range settings {
		_, refs := s.parse()
		for _, r := range refs {
			if s.takesSecret(r.name) {
				out = append(out, r.name)
			}
		}
	}
	return out
}

// Expanded is the secret values of settings against lookup. A setting whose name LooksSecret makes
// its expanded value secret, when every reference in it has a value here, and with it the value of
// each variable it refers to. In a setting of any other name only a variable whose own name
// LooksSecret is. The bare value of a variable that says a place (placeNames) never is one: of
// "${HOME}/keys/a" the whole is.
func Expanded(settings []Setting, lookup func(string) (string, bool)) []string {
	var out []string
	for _, s := range settings {
		whole, refs := s.parse()
		if len(refs) == 0 {
			continue
		}
		bare := len(refs) == 1 && whole == "" && refs[0].text == "" // nothing but the variable
		complete := true
		var parts []string
		for _, r := range refs {
			v, ok := lookup(r.name)
			complete = complete && ok
			whole += v + r.text
			if ok && s.takesSecret(r.name) {
				parts = append(parts, v)
			}
		}
		if LooksSecret(s.Name) && complete && !(bare && namesPlace(refs[0].name)) {
			out = append(out, whole)
		}
		out = append(out, parts...)
	}
	return out
}
