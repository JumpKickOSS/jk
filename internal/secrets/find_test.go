package secrets

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

func texts(s *Set) (out []string) {
	for _, v := range s.now().values {
		out = append(out, v.text)
	}
	return out
}

// quoted are the ways a format or a language writes a text into its own.
var quoted = map[string]func(string) string{
	"as it is": func(s string) string { return s },
	"JSON":     func(s string) string { b, _ := json.Marshal(s); return string(b) },
	"JSON as others do": func(s string) string {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		_ = e.Encode(s)
		return strings.TrimSuffix(b.String(), "\n")
	},
	"ASCII JSON": strconv.QuoteToASCII,
	"JSON with its slashes escaped": func(s string) string {
		b, _ := json.Marshal(s)
		return strings.ReplaceAll(string(b), "/", `\/`)
	},
	"XML":          func(s string) string { var b strings.Builder; _ = xml.EscapeText(&b, []byte(s)); return b.String() },
	"HTML":         html.EscapeString,
	"a query":      url.QueryEscape,
	"a URL's path": url.PathEscape,
	"Go":           strconv.Quote,
	"CSV":          func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` },
	"SQL":          func(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` },
	"a shell":      func(s string) string { return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'` },
	"CDATA":        func(s string) string { return "<![CDATA[" + strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>") + "]]>" },
	"Java's octals": func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r < 0x80 && !plain(byte(r)) {
				fmt.Fprintf(&b, `\%03o`, r)
			} else {
				b.WriteRune(r)
			}
		}
		return b.String()
	},
	"escaped for a shell": func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r < 0x80 && !plain(byte(r)) {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		return b.String()
	},
}

// goSubtest is text as Go's test runner names a subtest with it (testing's rewrite).
func goSubtest(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte('_')
		case !strconv.IsPrint(r):
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// The runner's own name for a subtest is in its events, jk's records and what a person reads.
func TestAGoSubtestsNameHoldsNoSecret(t *testing.T) {
	for _, secret := range append(odd(), "zq two words", "\u00a0zq lead", "zq\u2028sep") {
		s := New(secret)
		name := "TestLogin/before-" + goSubtest(secret) + "-after"
		quoted, _ := json.Marshal(name)
		for _, text := range []string{name, string(quoted)} {
			got := s.String(text)
			if !strings.Contains(got, "before-"+Mask+"-after") {
				t.Errorf("%q in %s is left %s", secret, text, got)
			}
		}
	}
	if s := New("two words"); s.String("two_wordy and two__words") != "two_wordy and two__words" {
		t.Error("a name that is not the secret's is masked")
	}
}

// odd are secrets of every character a format may write another way, at their start, end and middle, and
// ones that read as escapes themselves.
func odd() []string {
	out := []string{
		`zq81&"<x>'`, `Sum&merZQ`, `p"ss\wo<r>d&'x`, `a\nb\\cQZ`, `x%41"yQZ`, `100%25+more`, `&amp;zq&lt;1`, `\u0026zq"1`,
		"päss™wört😀!", `]]>zq]]>1`, `\\\\zq\\`, `"""zq"""`, `''zq''1`, `&"<>'\`, `nemesis\`, `n%"41zz`, "tab\tand more", `$2b$10$zq/ab.c`, ` a b c `,
	}
	for c := byte(' '); c < 0x7f; c++ {
		if !plain(c) {
			out = append(out, string(c)+"zqmid"+string(c)+"end7"+string(c), string([]byte{c, c, 'z', c, c, 'q', c, c}))
		}
	}
	return out
}

// Whatever writes a secret, and whatever writes that again, nothing of the secret is left, and nothing
// around it is lost.
func TestEverySpelling(t *testing.T) {
	for _, secret := range odd() {
		s := New(secret)
		for a, one := range quoted {
			for b, two := range quoted {
				text := two("before " + one("["+secret+"]") + " after")
				got := s.String(text)
				if !strings.Contains(got, Mask) || strings.Contains(got, "zq") || strings.Contains(got, "ZQ") {
					t.Errorf("%q as %s in %s: %s\n is left %s", secret, a, b, text, got)
				}
				if !strings.Contains(got, "before") || !strings.Contains(got, "after") {
					t.Errorf("%q as %s in %s: too much is masked: %s", secret, a, b, got)
				}
			}
			three := quoted["JSON"](quoted["JSON"](quoted["XML"](one(secret))))
			if got := s.String(three); !strings.Contains(got, Mask) || strings.Contains(got, "zq") {
				t.Errorf("%q as %s, in XML in JSON in JSON: %s\n is left %s", secret, a, three, got)
			}
			doc, _ := json.Marshal(map[string]string{"line": "\n" + one(secret) + "\\"})
			masked := s.Line(doc)
			var read struct{ Line string }
			if err := json.Unmarshal(masked, &read); err != nil || !strings.HasPrefix(read.Line, "\n") || !strings.Contains(read.Line, Mask) {
				t.Errorf("%q as %s in a document: %s became %s (%v)", secret, a, doc, masked, err)
			}
		}
	}
}

func TestOrdinaryTextIsLeft(t *testing.T) {
	s := New("nemesis1", `a"b"c"d`, `p&q&r&s`, "%%%%%%", `\\"\\"\\"`)
	for _, text := range []string{`\nemesis`, `a b c d`, "p&q&r", "100% & more", `C:\new\table`, strings.Repeat(`\`, 20000), "a" + strings.Repeat(`"`, 60), Cut + " and " + Cut + "."} {
		if got := s.String(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

// Of a secret a Cut goes through nothing is left either, wherever it goes through and however the secret
// was written.
func TestCutThrough(t *testing.T) {
	for _, secret := range append(odd()[:16], "plainsecretzq7") {
		s := New(secret)
		for name, quote := range quoted {
			for _, w := range []string{quote(secret), quoted["JSON"](quote(secret))} {
				text := "(" + w + ")" + strings.Repeat("-", 60)
				for n := 1; n <= len(w)+3; n++ {
					got := s.String(Shorten(text, n))
					if !strings.HasSuffix(got, Cut) {
						t.Fatalf("%q: no mark at %d: %s", secret, n, got)
					}
					left := strings.Trim(strings.TrimSuffix(got, Cut), "()*-\"'\\")
					if name != "CDATA" && left != "" && left != "<" && left != "%" && left != "&" {
						t.Errorf("%q as %s, cut at %d: %q is left of %q", secret, name, n, left, w)
					}
				}
				text = strings.Repeat("-", 60) + ":" + w
				for n := 1; n < len(w)+1; n++ {
					got := strings.TrimPrefix(s.String(ShortenHead(text, n)), Cut[:len(Cut)-1]) // a secret's own ] may take the mark's
					if left := strings.Trim(got, ":]*\"'\\"); name != "CDATA" && left != "" {
						t.Errorf("%q as %s, its last %d: %q is left of %q", secret, name, n, left, w)
					}
				}
			}
		}
	}
}

// A text split where CutBefore says has every secret whole in one of the pieces.
func TestCutBefore(t *testing.T) {
	for _, secret := range odd() {
		s := New(secret, "another-one-9")
		for _, w := range []string{secret, quoted["JSON"](secret)} {
			text := strings.Repeat("-", 40) + w + "another-one-9" + strings.Repeat("-", 40)
			for bound := 30; bound < len(text)-20; bound++ {
				for known := bound; known <= min(len(text), bound+30); known += 10 { // only so much is read yet
					n := s.CutBefore([]byte(text[:known]), bound)
					if n <= 0 || n > bound {
						t.Fatalf("cut %d for %d", n, bound)
					}
					got := s.String(text[:n]) + "|" + s.String(text[n:])
					if strings.Contains(got, "zq") || strings.Contains(got, "ZQ") || strings.Contains(got, "one") {
						t.Fatalf("%q, cut at %d for %d of %d: %s", secret, n, bound, known, got)
					}
				}
			}
		}
	}
}

func BenchmarkLine(b *testing.B) {
	s := New("hunter-22-value", `zq81&"<x>'`, "postgres://app:fakepw@db", "fakepw-1234", "Kx7ZQXA1&<p>w")
	for name, line := range map[string]string{
		"plain":  "2026-01-01 12:00:00 INFO com.example.Service - handled request 12345 for /api/items in 12 ms\n",
		"json":   `{"Time":"2026-01-01T12:00:00Z","Action":"output","Package":"example.com/calc","Test":"TestSays","Output":"handled \"request\" in 12 ms\n"}` + "\n",
		"masked": `login with hunter-22-value and zq81&amp;&quot;&lt;x&gt;' refused` + "\n",
	} {
		b.Run(name, func(b *testing.B) {
			l := []byte(line)
			b.SetBytes(int64(len(l)))
			for range b.N {
				s.Line(l)
			}
		})
	}
}
