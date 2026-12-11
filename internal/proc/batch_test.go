package proc

import (
	"errors"
	"strings"
	"testing"
)

// batchTable is every kind of argument the batch file rules care about, with the text it is
// written as on cmd.exe's line. The Windows tests run a real batch file over the same table.
var batchTable = []struct {
	name, arg, token string
}{
	{"plain", "plain", `plain`},
	{"safe punctuation", `a#b$c*d+e-f.g/h:i?j@k\l_m`, `a#b$c*d+e-f.g/h:i?j@k\l_m`},
	{"spaces", "the page is short", `"the page is short"`},
	{"filter flag with spaces", "-t=the page is short", `"-t=the page is short"`},
	{"empty", "", `""`},
	{"quotes", `say "hi"`, `"say ""hi"""`},
	{"lone quote", `"`, `""""`},
	{"quote then space", `a" b`, `"a"" b"`},
	{"trailing backslash", `trailing\`, `"trailing\\"`},
	{"path with spaces and trailing backslash", `C:\dir with spaces\`, `"C:\dir with spaces\\"`},
	{"path with spaces", `C:\Program Files\x\y.js`, `"C:\Program Files\x\y.js"`},
	{"backslash quote", `\"`, `"\\"""`},
	{"backslashes before quote", `a\\"b`, `"a\\\\""b"`},
	{"backslashes inside", `a\\b`, `a\\b`},
	{"variable", "%PATH%", `"%%cd:~,%PATH%%cd:~,%"`},
	{"undefined variable", "%JK_NO_SUCH_VARIABLE%", `"%%cd:~,%JK_NO_SUCH_VARIABLE%%cd:~,%"`},
	{"percent", "100%", `"100%%cd:~,%"`},
	{"substring syntax", "%cd:~,%", `"%%cd:~,%cd:~,%%cd:~,%"`},
	{"caret", "^caret", `"^caret"`},
	{"caret quote", `^"`, `"^"""`},
	{"ampersand", "a&b", `"a&b"`},
	{"pipe", "a|b", `"a|b"`},
	{"redirects", "<in> >out", `"<in> >out"`},
	{"parentheses", "(paren)", `"(paren)"`},
	{"bang", "bang!", `"bang!"`},
	{"bang variable", "!PATH!", `"!PATH!"`},
	{"injection", `a" & echo INJECTED & "b`, `"a"" & echo INJECTED & ""b"`},
	{"injection with caret", `x"^&echo INJECTED`, `"x""^&echo INJECTED"`},
	{"delimiters", "=;,", `"=;,"`},
	{"tab", "tab\there", "\"tab\there\""},
	{"unicode", "héllo wörld ✓", `"héllo wörld ✓"`},
	{"unicode bare", "héllo✓", `héllo✓`},
	{"unicode control", "next\u0085line", "\"next\u0085line\""},
}

func TestBatchCommandLine(t *testing.T) {
	const interp = `C:\Windows\system32\cmd.exe`
	for _, c := range batchTable {
		t.Run(c.name, func(t *testing.T) {
			got, err := BatchCommandLine(interp, `C:\Program Files\tool\run.cmd`, []string{c.arg})
			if err != nil {
				t.Fatal(err)
			}
			want := `"C:\Windows\system32\cmd.exe" /d /e:on /v:off /s /c ""C:\Program Files\tool\run.cmd" ` + c.token + `"`
			if got != want {
				t.Errorf("line\n got %s\nwant %s", got, want)
			}
		})
	}
}

// TestBatchCommandLineReadBack reads the whole table back as the two readers do: cmd.exe (after
// its % expansion, no operator may stand outside its quoted state, and its argument split gives
// one token per argument) and then the C runtime (which gives each argument back unchanged).
func TestBatchCommandLineReadBack(t *testing.T) {
	var args []string
	for _, c := range batchTable {
		args = append(args, c.arg)
	}
	line, err := BatchCommandLine(`C:\Windows\system32\cmd.exe`, `C:\dir with spaces\echo args.cmd`, args)
	if err != nil {
		t.Fatal(err)
	}
	_, inner, ok := strings.Cut(line, " /s /c ")
	if !ok || !strings.HasPrefix(inner, `"`) || !strings.HasSuffix(inner, `"`) {
		t.Fatalf("no /s /c \"...\" in %s", line)
	}
	inner = expandPercent(inner[1 : len(inner)-1])
	if pos, op := operatorOutsideQuotes(inner); pos >= 0 {
		t.Fatalf("cmd.exe would read %q at %d as an operator: %s", op, pos, inner)
	}
	tokens := cmdSplit(inner)
	if len(tokens) != len(args)+1 || tokens[0] != `"C:\dir with spaces\echo args.cmd"` {
		t.Fatalf("cmd.exe splits into %d tokens, want %d: %q", len(tokens), len(args)+1, tokens)
	}
	for i, c := range batchTable {
		var b strings.Builder
		appendBatchArg(&b, c.arg, false)
		if tokens[i+1] != b.String() {
			t.Errorf("%s: %%%d is %s, want %s", c.name, i+1, tokens[i+1], b.String())
		}
	}
	got := crtSplit(strings.Join(tokens[1:], " "))
	if len(got) != len(args) {
		t.Fatalf("the C runtime reads %d arguments, want %d: %q", len(got), len(args), got)
	}
	for i, c := range batchTable {
		if got[i] != c.arg {
			t.Errorf("%s: read back %q, want %q", c.name, got[i], c.arg)
		}
	}
}

func TestBatchCommandLineRefuses(t *testing.T) {
	for _, c := range []struct {
		name, script string
		args         []string
		index        int
	}{
		{"line feed", `C:\x\a.cmd`, []string{"ok", "one\ntwo"}, 2},
		{"carriage return", `C:\x\a.cmd`, []string{"one\rtwo"}, 1},
		{"NUL", `C:\x\a.cmd`, []string{"one\x00two"}, 1},
		{"quote in the path", `C:\x"y\a.cmd`, nil, 0},
		{"line break in the path", "C:\\x\ny\\a.cmd", nil, 0},
		{"separator at the end", `C:\x\`, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			line, err := BatchCommandLine(`C:\Windows\system32\cmd.exe`, c.script, c.args)
			var be *BatchArgError
			if !errors.As(err, &be) {
				t.Fatalf("got %q, %v; want a BatchArgError", line, err)
			}
			if be.Index != c.index {
				t.Errorf("index %d, want %d: %v", be.Index, c.index, err)
			}
			if c.index > 0 && !strings.Contains(err.Error(), "argument "+string(rune('0'+c.index))) {
				t.Errorf("error does not name the argument: %v", err)
			}
		})
	}
}

func TestBatchPercentInPath(t *testing.T) {
	got, err := BatchCommandLine(`C:\Windows\system32\cmd.exe`, `C:\100%\a.cmd`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"C:\Windows\system32\cmd.exe" /d /e:on /v:off /s /c ""C:\100%%cd:~,%\a.cmd""`; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestIsBatch(t *testing.T) {
	for path, want := range map[string]bool{
		`C:\Program Files\tool\run.cmd`: true,
		`C:\x\gradlew.bat`:              true,
		`C:\x\GRADLEW.BAT`:              true,
		`C:\x\mvn.Cmd`:                  true,
		`/opt/x/run.cmd`:                true,
		`C:\x\evil.bat.`:                true,
		`C:\x\evil.bat. . `:             true,
		`C:\x\evil.cmd::$DATA`:          true,
		`C:\x\node.exe`:                 false,
		`C:\x\bat`:                      false,
		`C:\x.cmd\node.exe`:             false,
		`C:\x\cmd`:                      false,
		`npm`:                           false,
		``:                              false,
	} {
		if got := IsBatch(path); got != want {
			t.Errorf("IsBatch(%q) = %v, want %v", path, got, want)
		}
	}
}

// expandPercent is cmd.exe's command line expansion of the % forms the builder writes: the
// defused % (%%cd:~,%) leaves one %. Any other %name% would be a variable the builder let form.
func expandPercent(s string) string { return strings.ReplaceAll(s, `%%cd:~,%`, `%`) }

// operatorOutsideQuotes is the first character cmd.exe would read as an operator or escape,
// outside its quoted state, with its position; -1 when there is none.
func operatorOutsideQuotes(s string) (int, string) {
	quoted := false
	for i, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
		case !quoted && strings.ContainsRune("^&|<>()", r):
			return i, string(r)
		}
	}
	return -1, ""
}

// cmdSplit is how cmd.exe splits a batch file's arguments (%0, %1, ...): at its delimiters
// outside quotes, each token keeping its quotes.
func cmdSplit(s string) []string {
	var out []string
	var cur strings.Builder
	quoted, in := false, false
	for _, r := range s {
		if !quoted && strings.ContainsRune(" \t,;=", r) {
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
			continue
		}
		if r == '"' {
			quoted = !quoted
		}
		cur.WriteRune(r)
		in = true
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

// crtSplit is the Microsoft C runtime's (UCRT) argument split: backslashes are literal unless
// they precede a quote, 2n backslashes and a quote are n backslashes and a quote character, 2n+1
// are n backslashes and a literal quote, and "" inside quotes is one literal quote.
func crtSplit(s string) []string {
	var out []string
	var cur strings.Builder
	quoted, in := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case !quoted && (c == ' ' || c == '\t'):
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
			continue
		case c == '\\':
			n := 0
			for i < len(s) && s[i] == '\\' {
				n++
				i++
			}
			if i < len(s) && s[i] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteByte('"')
					in = true
					continue
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i--
				in = true
				continue
			}
			fallthrough
		case c == '"':
			if quoted && i+1 < len(s) && s[i+1] == '"' {
				cur.WriteByte('"')
				i++
			} else {
				quoted = !quoted
			}
		default:
			cur.WriteByte(c)
		}
		in = true
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}
