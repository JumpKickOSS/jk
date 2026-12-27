package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2/unstable"

	"jumpkick.build/jk/protocol"
)

func sampleLock() *Lock {
	return &Lock{
		Form:   1,
		Inputs: map[string]string{"java": "sha256:" + strings.Repeat("a", 64), "core": "sha256:" + strings.Repeat("b", 64)},
		Toolchains: []ToolchainPin{
			{Kind: "node", Toolchain: "toolchain:node:24.21.0", Version: "24.21.0", Request: "24", Members: []string{"web"}},
			{Kind: "jdk", Toolchain: "toolchain:jdk:temurin-25.0.4.1", Version: "25.0.4.1", Request: "25",
				Downloads: []ToolchainDownload{
					{Platform: "linux/amd64", URL: "https://example.test/jdk-linux.tar.gz", Digest: "sha256:" + strings.Repeat("c", 64), Archive: "tar.gz"},
					{Platform: "darwin/arm64", URL: "https://example.test/jdk-mac.tar.gz", Digest: "sha256:" + strings.Repeat("d", 64), Archive: "tar.gz"},
				}},
		},
		Packs: map[string]json.RawMessage{
			"java": json.RawMessage(`{"resolution":"pubgrub","artifact":[{"name":"com.google.guava:guava","version":"33.0","checksum":"ff","members":{"libs/core":["main"]}},{"name":"org.junit:junit","version":"5","checksum":"ee"}],"notes":{"big":12345678901,"ratio":0.25,"exp":1e-7,"flag":true,"empty":{},"none":[],"mixed":[1,"two",{"three":3}],"weird key":"x\ny\"z\u0001"}}`),
			"go":   json.RawMessage(`{}`),
		},
	}
}

func TestLockRoundTrip(t *testing.T) {
	l := sampleLock()
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	const want = `# jk-lock.toml: written by jk. Edit jk.toml and run jk lock instead of editing this file.
form = 1

[inputs]
core = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
java = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

[[toolchain]]
kind = "jdk"
request = "25"
toolchain = "toolchain:jdk:temurin-25.0.4.1"
version = "25.0.4.1"

[[toolchain.download]]
archive = "tar.gz"
digest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
platform = "darwin/arm64"
url = "https://example.test/jdk-mac.tar.gz"

[[toolchain.download]]
archive = "tar.gz"
digest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
platform = "linux/amd64"
url = "https://example.test/jdk-linux.tar.gz"

[[toolchain]]
kind = "node"
members = ["web"]
request = "24"
toolchain = "toolchain:node:24.21.0"
version = "24.21.0"

[pack.go]

[pack.java]
resolution = "pubgrub"

[[pack.java.artifact]]
name = "com.google.guava:guava"
version = "33.0"
checksum = "ff"

[pack.java.artifact.members]
"libs/core" = ["main"]

[[pack.java.artifact]]
name = "org.junit:junit"
version = "5"
checksum = "ee"

[pack.java.notes]
big = 12345678901
exp = 1e-7
flag = true
mixed = [1, "two", { three = 3 }]
none = []
ratio = 0.25
"weird key" = "x\ny\"z\u0001"

[pack.java.notes.empty]
`
	if string(data) != want {
		t.Fatalf("encoding\n%s", data)
	}
	back, err := ParseLock("jk-lock.toml", data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := back.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Fatalf("not stable:\n%s", again)
	}
	for id, raw := range l.Packs {
		var a, b any
		json.Unmarshal(raw, &a)
		json.Unmarshal(back.Packs[id], &b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("pack %s changed:\n%s\n%s", id, raw, back.Packs[id])
		}
	}
	if !reflect.DeepEqual(back.Inputs, l.Inputs) || len(back.Toolchains) != 2 || back.Toolchains[0].Kind != "jdk" || len(back.Toolchains[0].Downloads) != 2 {
		t.Fatalf("parsed %+v", back)
	}
}

func TestLockDeterministic(t *testing.T) {
	a, _ := sampleLock().Encode()
	l := sampleLock()
	l.Toolchains[0], l.Toolchains[1] = l.Toolchains[1], l.Toolchains[0]
	l.Packs["java"] = json.RawMessage(`{"notes":{"weird key":"x\ny\"z\u0001","ratio":0.25,"none":[],"mixed":[1,"two",{"three":3}],"flag":true,"exp":1e-7,"empty":{},"big":12345678901},"artifact":[{"version":"33.0","checksum":"ff","members":{"libs/core":["main"]},"name":"com.google.guava:guava"},{"checksum":"ee","version":"5","name":"org.junit:junit"}],"resolution":"pubgrub"}`)
	b, _ := l.Encode()
	if string(a) != string(b) {
		t.Fatal("key and row order changed the bytes")
	}
}

// TestLockSources: the git repositories' pins round-trip in name order, and one is found by the
// include it pins (name, URL, reference and path all equal).
func TestLockSources(t *testing.T) {
	c1, t1 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	c2, t2 := strings.Repeat("c", 40), strings.Repeat("d", 40)
	l := &Lock{Sources: []SourcePin{
		{Name: "util", Git: "https://example.com/u.git", Ref: "branch:main", Path: "core", Commit: c2, Tree: t2},
		{Name: "lib", Git: "file:///r/lib", Ref: "tag:v1", Commit: c1, Tree: t1},
	}}
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := lockHeader + "\n[[source]]\nname = \"lib\"\ngit = \"file:///r/lib\"\nref = \"tag:v1\"\ncommit = \"" + c1 + "\"\ntree = \"" + t1 + "\"\n" +
		"\n[[source]]\nname = \"util\"\ngit = \"https://example.com/u.git\"\nref = \"branch:main\"\npath = \"core\"\ncommit = \"" + c2 + "\"\ntree = \"" + t2 + "\"\n"
	if string(data) != want {
		t.Fatalf("encoded\n%s\nwant\n%s", data, want)
	}
	back, err := ParseLock("jk-lock.toml", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in   protocol.Include
		want string
	}{
		{protocol.Include{Name: "lib", Git: "file:///r/lib", Ref: "tag:v1"}, c1},
		{protocol.Include{Name: "util", Git: "https://example.com/u.git", Ref: "branch:main", Path: "core"}, c2},
		{protocol.Include{Name: "lib", Git: "file:///r/lib", Ref: "tag:v2"}, ""},
		{protocol.Include{Name: "util", Git: "https://example.com/u.git", Ref: "branch:main"}, ""},
	} {
		p, ok := back.Source(tc.in)
		if got := map[bool]string{true: p.Commit}[ok]; got != tc.want {
			t.Errorf("Source(%+v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLockRefusals(t *testing.T) {
	enc := []struct {
		name string
		lock *Lock
		want string
	}{
		{"null", &Lock{Packs: map[string]json.RawMessage{"x": json.RawMessage(`{"a":{"b":null}}`)}}, "pack section x: a.b is null, which TOML cannot hold; omit the field"},
		{"not an object", &Lock{Packs: map[string]json.RawMessage{"x": json.RawMessage(`[1]`)}}, "pack section x is not a JSON object"},
		{"huge integer", &Lock{Packs: map[string]json.RawMessage{"x": json.RawMessage(`{"n":123456789012345678901234567890}`)}}, "pack section x: n: 123456789012345678901234567890 does not fit a TOML integer"},
		{"bad token", &Lock{Toolchains: []ToolchainPin{{Kind: "jdk", Toolchain: "toolchain:go:1.25"}}}, `toolchain pin "toolchain:go:1.25" of kind "jdk" is not a toolchain:<kind>:<identity> token`},
	}
	for _, c := range enc {
		if _, err := c.lock.Encode(); err == nil || err.Error() != c.want {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
	parse := []struct {
		name, src, want string
	}{
		{"unknown top", "jdk = \"x\"\n", "jk-lock.toml:1:1: unknown top-level key `jdk` in jk-lock.toml (expected form, inputs, toolchain, source, pack); it was written by another version of jk: run jk lock"},
		{"pin without token", "[[toolchain]]\nkind = \"jdk\"\n", "jk-lock.toml:1:3: [[toolchain]] is missing required key `toolchain`"},
		{"pin unknown key", "[[toolchain]]\nkind = \"jdk\"\ntoolchain = \"toolchain:jdk:x\"\nhome = \"/opt\"\n", "jk-lock.toml:4:1: [[toolchain]] unknown key `home` — expected one of: kind, toolchain, vendor, version, request, exact, members, download"},
		{"bad digest", "[inputs]\njava = \"md5\"\n", "jk-lock.toml:2:1: inputs.java must be a digest (sha256:<hex>)"},
		{"download needs digest", "[[toolchain]]\nkind = \"go\"\ntoolchain = \"toolchain:go:1.25\"\n[[toolchain.download]]\nplatform = \"linux/amd64\"\nurl = \"u\"\n", "jk-lock.toml:4:13: [[toolchain.download]] needs platform, url and digest"},
		{"exact not a boolean", "[[toolchain]]\nkind = \"go\"\ntoolchain = \"toolchain:go:1.25\"\nexact = \"yes\"\n", "jk-lock.toml:4:1: [[toolchain]] exact must be a boolean"},
		{"form not a number", "form = \"1\"\n", "jk-lock.toml:1:1: `form` must be a whole number from 1"},
		{"form zero", "form = 0\n", "jk-lock.toml:1:1: `form` must be a whole number from 1"},
		{"pack not a table", "pack = 1\n", "jk-lock.toml:1:1: `pack` must be a table of pack sections: [pack.<id>]"},
		{"source unknown key", "[[source]]\nname = \"lib\"\nbranch = \"main\"\n", "jk-lock.toml:3:1: [[source]] unknown key `branch` — expected one of: name, git, ref, path, commit, tree"},
		{"source without commit", "[[source]]\nname = \"lib\"\ngit = \"u\"\nref = \"tag:v1\"\ntree = \"t\"\n", "jk-lock.toml:1:3: [[source]] is missing required key `commit`"},
		{"source short commit", "[[source]]\nname = \"lib\"\ngit = \"u\"\nref = \"tag:v1\"\ncommit = \"abc123\"\ntree = \"abc123\"\n", "jk-lock.toml:5:1: [[source]] lib: commit and tree are full git object ids"},
	}
	for _, c := range parse {
		if _, err := ParseLock("jk-lock.toml", []byte(c.src)); err == nil || err.Error() != c.want {
			t.Errorf("%s:\n got %v\nwant %s", c.name, err, c.want)
		}
	}
}

func TestLockWriteRead(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, LockName)
	if l, err := ReadLock(file); l != nil || err != nil {
		t.Fatalf("missing lock: %v %v", l, err)
	}
	if err := WriteLock(file, sampleLock()); err != nil {
		t.Fatal(err)
	}
	l, err := ReadLock(file)
	if err != nil || l == nil || len(l.Toolchains) != 2 {
		t.Fatalf("read back: %+v %v", l, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("staging files left behind: %v", entries)
	}
}

func TestLockFreshness(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"jk.toml":      "name = \"ws\"\n[workspace]\nmembers = [\"core\", \"cli\"]\n[java]\nversion = 25\n",
		"core/jk.toml": "name = \"core\"\n[java.dependencies]\nguava = \"33\"\n",
		"cli/go.mod":   "module cli\n",
		"cli/go.sum":   "a h1:x\n",
	})
	w := load(t, root)
	in := w.LockInputs()
	if len(in) != 3 || in["java"] == "" || in["go"] == "" || in["core"] == "" {
		t.Fatalf("inputs %v", in)
	}
	l := &Lock{Inputs: in}
	if s := l.Stale(load(t, root).LockInputs()); len(s) != 0 {
		t.Fatalf("fresh lock is stale: %v", s)
	}
	// A comment or reformatting changes nothing.
	writeTree(t, root, map[string]string{"core/jk.toml": "# a comment\nname = \"core\"\n\n[java.dependencies]\nguava   = \"33\"\n"})
	if s := l.Stale(load(t, root).LockInputs()); len(s) != 0 {
		t.Fatalf("formatting staled %v", s)
	}
	// A Go edit stales the go section alone.
	writeTree(t, root, map[string]string{"cli/go.sum": "a h1:y\n"})
	if s := l.Stale(load(t, root).LockInputs()); !reflect.DeepEqual(s, []string{"go"}) {
		t.Fatalf("go.sum edit staled %v", s)
	}
	// A dependency edit stales the java section; a root toolchain change stales core and java.
	writeTree(t, root, map[string]string{"cli/go.sum": "a h1:x\n", "core/jk.toml": "name = \"core\"\n[java.dependencies]\nguava = \"34\"\n"})
	if s := l.Stale(load(t, root).LockInputs()); !reflect.DeepEqual(s, []string{"java"}) {
		t.Fatalf("dependency edit staled %v", s)
	}
	writeTree(t, root, map[string]string{"core/jk.toml": "name = \"core\"\n[java.dependencies]\nguava = \"33\"\n", "jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"core\", \"cli\"]\n[java]\nversion = 21\n"})
	if s := l.Stale(load(t, root).LockInputs()); !reflect.DeepEqual(s, []string{"core", "java"}) {
		t.Fatalf("toolchain edit staled %v", s)
	}
	if s := (&Lock{Inputs: map[string]string{"gone": "sha256:00000000000000000000"}}).Stale(nil); !reflect.DeepEqual(s, []string{"gone"}) {
		t.Fatalf("removed part: %v", s)
	}
}

// One commit's files are one state of the lock's inputs whichever line ends git gave them
// (autocrlf): truth and lock files, and a manifest's multi-line strings, whose line ends TOML
// keeps. The lock itself reads the same too. A binary file's bytes are its own.
func TestLockInputsIgnoreLineEnds(t *testing.T) {
	lf := map[string]string{
		"jk.toml":      "name = \"ws\"\n[workspace]\nmembers = [\"core\", \"cli\"]\n[java]\nversion = 25\n",
		"core/jk.toml": "name = \"core\"\n[java.javac]\nnote = \"\"\"one\ntwo\"\"\"\n",
		"cli/go.mod":   "module cli\n",
		"cli/go.sum":   "a h1:x\nb h1:y\n",
	}
	crlf := map[string]string{}
	for f, text := range lf {
		crlf[f] = strings.ReplaceAll(text, "\n", "\r\n")
	}
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, a, lf)
	writeTree(t, b, crlf)
	want := load(t, a).LockInputs()
	if got := load(t, b).LockInputs(); !reflect.DeepEqual(got, want) {
		t.Errorf("a CRLF checkout's inputs %v, want the LF one's %v", got, want)
	}
	writeTree(t, b, map[string]string{"cli/go.sum": "a h1:x\r\nb h1:z\r\n"})
	if got := load(t, b).LockInputs(); got["go"] == want["go"] {
		t.Error("an edit of a CRLF go.sum moved nothing")
	}
	if got := lineEndings([]byte("a\x00\r\n")); string(got) != "a\x00\r\n" {
		t.Errorf("a binary file read as %q", got)
	}

	l := &Lock{Form: 1, Inputs: want, Packs: map[string]json.RawMessage{"java": json.RawMessage(`{"members":{"core":{"note":"one\ntwo"}},"row":[{"name":"a","deps":["b@1"]}]}`)}}
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseLock("jk-lock.toml", []byte(strings.ReplaceAll(string(data), "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	one, err := ParseLock("jk-lock.toml", data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, one) {
		t.Errorf("the lock with CRLF reads as %s, want %s", got.Packs["java"], one.Packs["java"])
	}
}

// A [[toolchain]] row carries the protocol pin's vendor and exact, round-trips them, and reads as
// the protocol's ToolchainPin.
func TestLockPinIsProtocolPin(t *testing.T) {
	c, d := strings.Repeat("c", 64), strings.Repeat("d", 64)
	tests := []struct {
		name string
		pin  ToolchainPin
		want protocol.ToolchainPin
	}{
		{"soft, no downloads",
			ToolchainPin{Kind: "node", Toolchain: "toolchain:node:24.21.0", Version: "24.21.0", Request: "24"},
			protocol.ToolchainPin{Kind: "node", Identity: "24.21.0", Version: "24.21.0", Request: "24"}},
		{"exact with vendor and digests",
			ToolchainPin{Kind: "jdk", Toolchain: "toolchain:jdk:temurin-25.0.4.1", Vendor: "temurin", Version: "25.0.4.1", Request: "=temurin-25.0.4.1", Exact: true,
				Downloads: []ToolchainDownload{
					{Platform: "linux/amd64", URL: "https://example.test/l.tgz", Digest: "sha256:" + c, Archive: "tar.gz"},
					{Platform: "darwin/arm64", URL: "https://example.test/m.tgz", Digest: "sha256:" + d, Archive: "tar.gz"},
					{Platform: "windows/amd64", URL: "https://example.test/w.zip", Digest: "sha512:" + c, Archive: "zip"},
				}},
			protocol.ToolchainPin{Kind: "jdk", Identity: "temurin-25.0.4.1", Vendor: "temurin", Version: "25.0.4.1", Request: "=temurin-25.0.4.1", Exact: true,
				SHA256: map[string]string{"linux-amd64": c, "darwin-arm64": d}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := (&Lock{Toolchains: []ToolchainPin{tt.pin}}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			if tt.pin.Exact && !strings.Contains(string(data), "kind = \"jdk\"\nexact = true\n") {
				t.Errorf("exact not written after kind:\n%s", data)
			}
			back, err := ParseLock("jk-lock.toml", data)
			if err != nil {
				t.Fatal(err)
			}
			got := back.Toolchains[0]
			if got.Vendor != tt.pin.Vendor || got.Exact != tt.pin.Exact {
				t.Errorf("round trip %+v", got)
			}
			if p := got.Protocol(); !reflect.DeepEqual(p, tt.want) {
				t.Errorf("Protocol()\n%+v\nwant\n%+v", p, tt.want)
			}
		})
	}
}

// Text with line breaks, quotes or control characters in a section stays on its key's line and reads
// back byte for byte.
func TestLockPackTextRoundTrips(t *testing.T) {
	for _, value := range []string{"plain", "a\nb\n", "a\n'''\n", "a\r\nb\r\n", "say \"hi\"\\", "\u0001\t\u007f"} {
		sec, _ := json.Marshal(map[string]any{"notes": map[string]any{"app": value}})
		data, err := (&Lock{Packs: map[string]json.RawMessage{"java": sec}}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseLock("jk-lock.toml", data)
		if err != nil {
			t.Fatalf("%v\n%s", err, data)
		}
		var m struct{ Notes map[string]string }
		if err := json.Unmarshal(back.Packs["java"], &m); err != nil || m.Notes["app"] != value {
			t.Errorf("read back %q, want %q (%v)\n%s", m.Notes["app"], value, err, data)
		}
	}
}

// A lock that is refused is refused at the place at fault, though a lock that is read is read
// without positions.
func TestParseLockNamesTheLine(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"form = 1\n\n[inputs]\njava = 3\n", "jk-lock.toml:4:1:"},
		{"form = 1\n\n[[toolchain]]\nkind = \"jdk\"\nbogus = 1\n", "jk-lock.toml:5:1:"},
		{"form = 1\nzebra = 1\napple = 2\n", "jk-lock.toml:2:1:"},
		{"form = 1\n<<<<<<< HEAD\n", "jk-lock.toml:2:"},
	} {
		if _, err := ParseLock("jk-lock.toml", []byte(tc.text)); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%q: %v, want it at %s", tc.text, err, tc.want)
		}
	}
}

// The Java pack's section beside its rows: one row per rule pack a guard root extends
// ([[pack.java.guards]], packs/java/DESIGN.md), written as TOML rows and read back as the same JSON.
func TestLockPackSectionRowsRoundTrip(t *testing.T) {
	sec := json.RawMessage(`{"members":{".":{}},"guards":[` +
		`{"root":".","pack":"com.acme:house","version":"0.70.0","sha256":"` + strings.Repeat("ab", 32) + `","source":"corp+https://repo.acme.test"},` +
		`{"root":"svc","pack":"com.acme:rules","version":"1.2","sha256":"` + strings.Repeat("cd", 32) + `","source":"central+https://repo.maven.apache.org/maven2"}]}`)
	l := &Lock{Packs: map[string]json.RawMessage{"java": sec}}
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n[[pack.java.guards]]\n"); n != 2 {
		t.Errorf("%d [[pack.java.guards]] rows, want 2:\n%s", n, data)
	}
	back, err := ParseLock("jk-lock.toml", data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	var want, got any
	_ = json.Unmarshal(sec, &want)
	if err := json.Unmarshal(back.Packs["java"], &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read back %v, want %v (%v)", got, want, err)
	}
	again, err := back.Encode()
	if err != nil || !bytes.Equal(again, data) {
		t.Errorf("second encode differs (%v):\n%s\nwant\n%s", err, again, data)
	}
}

// bigLock is the encoding of a lock whose java section holds rows artifact rows, as a large
// project's lock does (the Java tree's has ~600).
func bigLock(t *testing.T, rows int) []byte {
	t.Helper()
	var arts []string
	for i := range rows {
		arts = append(arts, fmt.Sprintf(`{"name":"com.example:lib%d:jar:","version":"1.%d","source":"central+https://repo.maven.apache.org/maven2/","checksum":"sha256:%064x","scopes":["main","test"],"deps":["com.example:dep%d:jar:@2.0","com.example:dep%d:jar:@3.0"]}`, i, i, i, i, i+1))
	}
	l := &Lock{Packs: map[string]json.RawMessage{"java": json.RawMessage(`{"artifact":[` + strings.Join(arts, ",") + `]}`)}}
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Every position the document index records is go-toml's own line and column for that offset.
func TestDocumentPositionsAreTheParsers(t *testing.T) {
	data := append(bigLock(t, 20), "\n[extra]\r\nx = { a = 1, b = [\n  2,\n  3 ] }\n\n"...)
	var p unstable.Parser
	p.Reset(data)
	lines := lineStarts(data)
	for off := 0; off <= len(data); off++ {
		s := p.Shape(unstable.Range{Offset: uint32(off)})
		if line, col := lineCol(lines, off); line != s.Start.Line || col != s.Start.Column {
			t.Fatalf("offset %d: %d:%d, the parser says %d:%d", off, line, col, s.Start.Line, s.Start.Column)
		}
	}
}

// Reading a lock costs in proportion to its size: positions were once found by scanning the file
// from its first byte for every key, so four times the rows cost sixteen times as long (a no-op
// build re-reading the Java tree's lock spent 70–130 ms there). Timed as a ratio of two sizes on
// the parsing thread's own CPU clock with the collector held off, the best of five each, taken in
// turn: a wall-clock ratio failed on a machine at load 19, whose scheduler preempts a 35 ms parse
// every time and a 7 ms one seldom.
func TestParseLockIsLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("times two parses")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	cost := func(data []byte) time.Duration {
		runtime.GC()
		s := threadCPU()
		if _, err := ParseLock("jk-lock.toml", data); err != nil {
			t.Fatal(err)
		}
		return threadCPU() - s
	}
	small, large := bigLock(t, 1000), bigLock(t, 4000)
	var ts, tl time.Duration
	for i := range 5 {
		if d := cost(small); i == 0 || d < ts {
			ts = d
		}
		if d := cost(large); i == 0 || d < tl {
			tl = d
		}
	}
	t.Logf("%d bytes: %v; %d bytes: %v", len(small), ts, len(large), tl)
	if tl > 9*ts {
		t.Fatalf("four times the lock took %.1f times as long (linear is about 4, the old quadratic index 16)", float64(tl)/float64(ts))
	}
}

func TestReadForm(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		name, text string
		form       int
		exists     bool
	}{
		{"missing", "", 0, false},
		{"this jk's", lockHeader + "form = 1\n\n[inputs]\n", 1, true},
		{"spaces and a later form", "# c\n\n  form   =   7  \n", 7, true},
		{"none before the first table", lockHeader + "\n[inputs]\nform = 3\n", 0, true},
		{"none at all (a lock before forms)", lockHeader + "\n[pack.java]\n", 0, true},
		{"another tool's keys first", "version = 1\ngenerated-by = \"jk 0.60.0\"\nform = 2\n", 2, true},
		{"not a number", "form = \"2\"\n", 0, true},
		{"empty", "", 0, true},
		{"no line end", "form = 4", 4, true},
		{"CRLF", "# h\r\nform = 2\r\n", 2, true},
		{"inside a merge's conflict", "# h\n<<<<<<< HEAD\nform = 2\n=======\nform = 3\n>>>>>>> other\n", 0, true},
		{"a conflict past the form line", "# h\nform = 2\n<<<<<<< HEAD\n", 2, true},
		{"past the head (comments longer than it)", "# h\n" + strings.Repeat("# padding padding padding padding padding padding\n", 40) + "form = 2\n", 2, true},
		{"a line cut by the head's end is read whole", strings.Repeat("#", formHead-8) + "\nform = 12\n", 12, true},
	} {
		file := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".toml")
		if c.exists {
			if err := os.WriteFile(file, []byte(c.text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		form, exists, err := ReadForm(file)
		if err != nil || form != c.form || exists != c.exists {
			t.Errorf("%s: ReadForm = %d, %v, %v; want %d, %v", c.name, form, exists, err, c.form, c.exists)
		}
	}
	// The encoded lock's form is what ReadForm reads, and what ParseLock reads.
	l := &Lock{Form: 5}
	data, err := l.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseLock(LockName, data)
	if f, _ := FormOf(data, true); err != nil || back.Form != 5 || f != 5 {
		t.Fatalf("round trip of form 5: %+v %v, FormOf %d:\n%s", back, err, f, data)
	}
}

// A lock that does not parse is read for no form; the first line of its problem is the first
// conflict marker, else the parse error's line. DocumentForm reads a TOML document's form key.
func TestLockProblemAndDocumentForm(t *testing.T) {
	for _, c := range []struct {
		name, text string
		line       int
		bad        string
		form       int
		parses     bool
	}{
		{"conflict", "# h\nform = 1\n<<<<<<< HEAD\n[inputs]\n=======\n>>>>>>> b\n", 3, "<<<<<<< HEAD", 0, false},
		{"TOML error", "form = 1\n[inputs\n", 2, "[inputs", 0, false},
		{"a newer layout", "form = 9\n[brand-new]\nx = 1\n", 3, "x = 1", 9, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseLock("jk-lock.toml", []byte(c.text))
			if err == nil {
				t.Fatal("parsed")
			}
			form, derr := DocumentForm("jk-lock.toml", []byte(c.text))
			if form != c.form || (derr == nil) != c.parses {
				t.Errorf("DocumentForm %d, %v", form, derr)
			}
			if !c.parses {
				if line, text := LockProblem([]byte(c.text), err); line != c.line || text != c.bad {
					t.Errorf("LockProblem %d %q, want %d %q", line, text, c.line, c.bad)
				}
			}
		})
	}
}

// A root that is no member may hold a file a pack's lock is made from (the rule file the packs of
// every member are pinned by): an edit to it stales that pack's part and no other.
func TestLockInputsCoverTheFilesOfARootThatIsNoMember(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"jk.toml":      "name = \"ws\"\n[workspace]\nmembers = [\"core\", \"cli\"]\n",
		"core/jk.toml": "name = \"core\"\n[java]\nversion = 25\n",
		"cli/go.mod":   "module cli\n",
		"go.sum":       "a h1:x\n",
		"pom.xml":      "<project/>",
	})
	before := load(t, root).LockInputs()
	writeTree(t, root, map[string]string{"go.sum": "a h1:y\n", "pom.xml": "<project></project>"})
	after := load(t, root).LockInputs()
	if after["go"] == before["go"] {
		t.Error("an edit of the root's lock file moved nothing")
	}
	if after["java"] != before["java"] {
		t.Error("an edit of another pack's files, and of one that only imports, staled the java part")
	}
}
