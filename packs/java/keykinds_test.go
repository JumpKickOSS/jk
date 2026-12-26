package javapack_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// javaSource is one source file of the pack host.
type javaSource struct{ name, text string }

// hostKeyKinds reads, from the pack host's own source, every kind of thing its plans put in a key, in
// packtest.KeyKinds' spelling, each with where it is written: an input ({@code J.obj("role", …)}) by its
// role and form, and a key's named material (Planner.key). A role is a string, a constant, or a
// parameter its callers write one for.
func hostKeyKinds(t *testing.T) map[string]string {
	t.Helper()
	dir := "jvm/server/pack-host/src/main/java/cc/jumpkick/pack"
	names, err := filepath.Glob(filepath.Join(dir, "*.java"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no source of the pack host: %v", err)
	}
	var files []javaSource
	consts := map[string]string{} // Class.NAME -> its value
	constant := regexp.MustCompile(`static final String (\w+) =\s*"([^"]*)"`)
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f := javaSource{filepath.Base(name), stripJava(string(b))}
		files = append(files, f)
		for _, m := range constant.FindAllStringSubmatch(f.text, -1) {
			consts[strings.TrimSuffix(f.name, ".java")+"."+m[1]] = m[2]
		}
	}
	out := map[string]string{}
	add := func(f javaSource, at int, kind string) {
		if out[kind] == "" {
			out[kind] = fmt.Sprintf("%s:%d", f.name, 1+strings.Count(f.text[:at], "\n"))
		}
	}
	// text is what expr says, "" when it says nothing plain.
	text := func(f javaSource, expr string) string {
		if s, ok := strings.CutPrefix(expr, `"`); ok && strings.Count(expr, `"`) == 2 && strings.HasSuffix(s, `"`) {
			return strings.TrimSuffix(s, `"`)
		}
		if first, _, joined := strings.Cut(expr, `" + `); joined && strings.HasPrefix(first, `"`) {
			return first[1:] + "*"
		}
		if first, _, joined := strings.Cut(expr, " + "); joined && consts[first] != "" {
			return consts[first] + "*"
		}
		if v, ok := consts[expr]; ok {
			return v
		}
		return consts[strings.TrimSuffix(f.name, ".java")+"."+expr]
	}
	word := regexp.MustCompile(`^\w+$`)
	// values are the strings expr can be at a place in f: its own, or those the callers of the method
	// around it give the parameter it is.
	var values func(f javaSource, at int, expr string, depth int) []string
	values = func(f javaSource, at int, expr string, depth int) []string {
		if v := text(f, expr); v != "" {
			return []string{v}
		}
		if q := strings.SplitN(expr, "?", 2); len(q) == 2 && strings.Contains(q[1], ":") {
			a, b, _ := strings.Cut(q[1], ":")
			return append(values(f, at, strings.TrimSpace(a), depth), values(f, at, strings.TrimSpace(b), depth)...)
		}
		// A method that answers one: private static String versionsRole(int release) { return "…" + release; }
		if name, _, ok := strings.Cut(expr, "("); ok && word.MatchString(name) {
			if m := regexp.MustCompile(`String ` + name + `\([^)]*\) \{\s*return ([^;]+);`).FindStringSubmatch(f.text); m != nil {
				return values(f, at, m[1], depth+1)
			}
		}
		if !word.MatchString(expr) || depth > 4 {
			return nil
		}
		method, param := methodWith(f.text, at, expr)
		if method == "" {
			return nil
		}
		var got []string
		static := regexp.MustCompile(`static [\w<>\[\], .@?]*\b` + method + `\(`).MatchString(f.text)
		for _, g := range files {
			call := `\b` + strings.TrimSuffix(f.name, ".java") + `\.` + method + `\(`
			if !static {
				call = `\.` + method + `\(`
			}
			if g.name == f.name {
				call = `[^.\w]` + method + `\(`
			}
			for _, m := range regexp.MustCompile(call).FindAllStringIndex(g.text, -1) {
				args := javaArgs(g.text, m[1])
				if param >= len(args) || strings.Contains(args[param], " "+expr) { // the declaration
					continue
				}
				got = append(got, values(g, m[0], args[param], depth+1)...)
			}
		}
		return got
	}
	role := regexp.MustCompile(`J\.obj\(\s*"role",`)
	put := regexp.MustCompile(`\.put\(\s*"role",`) // an input copied under another role, whatever its form
	key := regexp.MustCompile(`(?:\b(?:Planner|Shipping)\.| )key\(`)
	named := regexp.MustCompile(`J\.obj\(\s*"name",`)
	for _, f := range files {
		for _, m := range role.FindAllStringIndex(f.text, -1) {
			args := javaArgs(f.text, m[0]+len("J.obj("))
			form := ""
			for i := 2; i < len(args) && form == ""; i += 2 {
				form = map[string]string{"action": "output", "glob": "files", "path": "file", "env": "variable", "package": "package", "digest": "digest *"}[text(f, args[i])]
			}
			if slices.Contains(args, `"names"`) {
				form = "names"
			}
			if form == "" || slices.Contains(args, `"state"`) {
				continue // a guard's subject or a native file, not an input; a producer's state, never keyed
			}
			roles := values(f, m[0], args[1], 0)
			if len(roles) == 0 {
				t.Errorf("%s:%d: the role %s is not one the source says", f.name, 1+strings.Count(f.text[:m[0]], "\n"), args[1])
			}
			for _, r := range roles {
				add(f, m[0], r+" "+form)
			}
		}
		for _, m := range put.FindAllStringIndex(f.text, -1) {
			args := javaArgs(f.text, m[0]+len(".put("))
			roles := values(f, m[0], args[1], 0)
			if len(roles) == 0 {
				t.Errorf("%s:%d: the role %s is not one the source says", f.name, 1+strings.Count(f.text[:m[0]], "\n"), args[1])
			}
			for _, r := range roles {
				if !strings.HasSuffix(r, "*") {
					r += " *"
				}
				add(f, m[0], r)
			}
		}
		for _, m := range key.FindAllStringIndex(f.text, -1) {
			args := javaArgs(f.text, m[1])
			for i := 1; i+1 < len(args); i += 2 {
				if n := text(f, args[i]); n != "" {
					add(f, m[0], "key "+n)
				}
			}
		}
		for _, m := range named.FindAllStringIndex(f.text, -1) {
			args := javaArgs(f.text, m[0]+len("J.obj("))
			if len(args) == 4 && (args[2] == `"digest"` || args[2] == `"value"`) {
				if n := text(f, args[1]); n != "" {
					add(f, m[0], "key "+n)
				}
			}
		}
	}
	out["toolchain"] = "every action that starts a JVM"
	return out
}

// methodWith is the method around at that takes a parameter so named, and the parameter's place.
func methodWith(text string, at int, param string) (string, int) {
	decl := regexp.MustCompile(`\n    [\w<>\[\], .@?]*\b(\w+)\(`)
	ms := decl.FindAllStringSubmatchIndex(text[:at], -1)
	for i := len(ms) - 1; i >= 0; i-- {
		args := javaArgs(text, ms[i][1])
		for n, a := range args {
			if strings.HasSuffix(a, " "+param) {
				return text[ms[i][2]:ms[i][3]], n
			}
		}
	}
	return "", 0
}

// javaArgs are the arguments of the call whose parenthesis opens just before at, trimmed.
func javaArgs(text string, at int) []string {
	var out []string
	depth, from := 0, at
	for i := at; i < len(text); i++ {
		switch text[i] {
		case '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
		case '(', '[', '{':
			depth++
		case '<': // a type's arguments, as far as an argument list holds any
			if i > 0 && strings.ContainsRune("tpry", rune(text[i-1])) {
				depth++
			}
		case '>':
			if depth > 0 && text[i-1] != '-' && text[i-1] != ' ' {
				depth--
			}
		case ')', ']', '}':
			if depth == 0 {
				if s := strings.Join(strings.Fields(text[from:i]), " "); s != "" {
					out = append(out, s)
				}
				return out
			}
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.Join(strings.Fields(text[from:i]), " "))
				from = i + 1
			}
		}
	}
	return out
}

// javaText matches a source's text blocks, strings, characters and comments.
var javaText = regexp.MustCompile("(?s)\"\"\".*?\"\"\"|\"(?:\\\\.|[^\"\\\\\\n])*\"|'(?:\\\\.|[^'\\\\])+'|/\\*.*?\\*/|//[^\\n]*")

// stripJava blanks a source's comments and text blocks, its lines kept.
func stripJava(text string) string {
	return javaText.ReplaceAllStringFunc(text, func(c string) string {
		if c[0] == '\'' || c[0] == '"' && !strings.HasPrefix(c, `"""`) {
			return c
		}
		return strings.Repeat("\n", strings.Count(c, "\n"))
	})
}
