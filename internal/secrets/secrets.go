// Package secrets masks secret values in text that leaves jkd: job events, and through them the
// journal (details transcript, record, results file) and every client stream.
//
// Masking is by declaration, not by guessing from the text: a value is secret because something
// said so. A name a .env file declares is a secret name, and its effective value is secret
// whichever layer supplied it (the environment shadowing the file is the usual CI shape, and the
// shadowing value is the one that reaches the output). A name a manifest declares for a process to
// take from the environment is secret when the name reads as a credential (LooksSecret). Nothing
// undeclared is guessed at.
package secrets

import (
	"bytes"
	"cmp"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

// Mask is what a secret becomes.
const Mask = "***"

// MinLength is the shortest value masked. Masking is by declaration, so without a floor a .env
// holding PORT=8080 or MODE=test would turn every "8080" and "test" in build output into Mask.
const MinLength = 6

// Set is an immutable set of secret values. The nil *Set masks nothing.
type Set struct {
	values  []string // longest first, then by value
	escaped [][]byte // each value as it appears inside a JSON string
}

// New is the set of values at least MinLength long; nil when there are none.
func New(values ...string) *Set {
	var keep []string
	for _, v := range values {
		if len(v) >= MinLength {
			keep = append(keep, v)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	slices.SortFunc(keep, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	})
	keep = slices.Compact(keep)
	s := &Set{values: keep}
	for _, v := range keep {
		enc, _ := json.Marshal(v)
		s.escaped = append(s.escaped, enc[1:len(enc)-1])
	}
	return s
}

// Len is how many values the set holds.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	return len(s.values)
}

// String replaces every occurrence of a secret in text with Mask. Secrets that overlap are masked
// together, so no piece of either is left.
func (s *Set) String(text string) string {
	if s == nil || text == "" {
		return text
	}
	var spans [][2]int
	for _, v := range s.values {
		for from := 0; ; {
			i := strings.Index(text[from:], v)
			if i < 0 {
				break
			}
			spans = append(spans, [2]int{from + i, from + i + len(v)})
			from += i + 1
		}
	}
	if len(spans) == 0 {
		return text
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	var b strings.Builder
	at := 0
	for i := 0; i < len(spans); {
		start, end := spans[i][0], spans[i][1]
		for i++; i < len(spans) && spans[i][0] <= end; i++ {
			end = max(end, spans[i][1])
		}
		b.WriteString(text[at:start])
		b.WriteString(Mask)
		at = end
	}
	b.WriteString(text[at:])
	return b.String()
}

// JSON masks every secret inside the string values of a JSON document (a label, an output line, a
// diagnostic's message or stack); numbers, booleans and object keys are left alone. A document
// that holds no secret is returned as it came, byte for byte; one that does is re-encoded. Text
// that is not JSON has the secrets' JSON renderings masked in its raw bytes rather than let
// through.
func (s *Set) JSON(data []byte) []byte {
	if s == nil || !s.inJSON(data) {
		return data
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		out := data
		for _, e := range s.escaped {
			out = bytes.ReplaceAll(out, e, []byte(Mask))
		}
		return out
	}
	out, err := json.Marshal(s.value(v))
	if err != nil {
		return []byte(`{}`)
	}
	return out
}

// InJSON reports whether a secret appears inside data, as it would inside a JSON string.
func (s *Set) InJSON(data []byte) bool { return s != nil && s.inJSON(data) }

func (s *Set) inJSON(data []byte) bool {
	for _, e := range s.escaped {
		if bytes.Contains(data, e) {
			return true
		}
	}
	return false
}

func (s *Set) value(v any) any {
	switch t := v.(type) {
	case string:
		return s.String(t)
	case []any:
		for i := range t {
			t[i] = s.value(t[i])
		}
	case map[string]any:
		for k, e := range t {
			t[k] = s.value(e)
		}
	}
	return v
}

// secretWords mark a declared name as a credential.
var secretWords = []string{"TOKEN", "SECRET", "KEY", "PASSWORD", "PASSWD", "PASSPHRASE", "CREDENTIAL"}

// LooksSecret reports whether a declared variable name reads as a credential: it says token,
// secret, key, password, passwd, passphrase or credential, in any case.
func LooksSecret(name string) bool {
	upper := strings.ToUpper(name)
	for _, w := range secretWords {
		if strings.Contains(upper, w) {
			return true
		}
	}
	return false
}

// Declared is the secret values of work in dirs whose environment is lookup: the effective value
// of every name a dirs' .env file declares (lookup's when it has the name, else the file's), and
// lookup's value of every name in forwarded (names a manifest takes from the environment) that
// LooksSecret.
func Declared(dirs, forwarded []string, lookup func(string) (string, bool)) []string {
	var out []string
	for _, d := range dirs {
		for name, v := range ReadDotEnv(filepath.Join(d, ".env")) {
			if ev, ok := lookup(name); ok {
				v = ev
			}
			out = append(out, v)
		}
	}
	for _, name := range forwarded {
		if v, ok := lookup(name); ok && LooksSecret(name) {
			out = append(out, v)
		}
	}
	return out
}
