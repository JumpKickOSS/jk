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
			"java": json.RawMessage(`{"resolution":"pubgrub","artifact":[{"id":"com.google.guava:guava","version":"33.0","sha256":"ff","members":["core"]},{"id":"org.junit:junit","version":"5","scope":"test"}],"notes":{"big":12345678901,"ratio":0.25,"exp":1e-7,"flag":true,"empty":{},"none":[],"mixed":[1,"two",{"three":3}],"weird key":"x\ny\"z\u0001"}}`),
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
id = "com.google.guava:guava"
members = ["core"]
sha256 = "ff"
version = "33.0"

[[pack.java.artifact]]
id = "org.junit:junit"
scope = "test"
version = "5"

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
	l.Packs["java"] = json.RawMessage(`{"notes":{"weird key":"x\ny\"z\u0001","ratio":0.25,"none":[],"mixed":[1,"two",{"three":3}],"flag":true,"exp":1e-7,"empty":{},"big":12345678901},"artifact":[{"version":"33.0","sha256":"ff","members":["core"],"id":"com.google.guava:guava"},{"id":"org.junit:junit","version":"5","scope":"test"}],"resolution":"pubgrub"}`)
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
		{"unknown top", "jdk = \"x\"\n", "jk-lock.toml:1:1: unknown top-level key `jdk` in jk-lock.toml (expected inputs, toolchain, source, pack); it was written by another version of jk: run jk lock"},
		{"pin without token", "[[toolchain]]\nkind = \"jdk\"\n", "jk-lock.toml:1:3: [[toolchain]] is missing required key `toolchain`"},
		{"pin unknown key", "[[toolchain]]\nkind = \"jdk\"\ntoolchain = \"toolchain:jdk:x\"\nhome = \"/opt\"\n", "jk-lock.toml:4:1: [[toolchain]] unknown key `home` — expected one of: kind, toolchain, vendor, version, request, exact, members, download"},
		{"bad digest", "[inputs]\njava = \"md5\"\n", "jk-lock.toml:2:1: inputs.java must be a digest (sha256:<hex>)"},
		{"download needs digest", "[[toolchain]]\nkind = \"go\"\ntoolchain = \"toolchain:go:1.25\"\n[[toolchain.download]]\nplatform = \"linux/amd64\"\nurl = \"u\"\n", "jk-lock.toml:4:13: [[toolchain.download]] needs platform, url and digest"},
		{"exact not a boolean", "[[toolchain]]\nkind = \"go\"\ntoolchain = \"toolchain:go:1.25\"\nexact = \"yes\"\n", "jk-lock.toml:4:1: [[toolchain]] exact must be a boolean"},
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

// Text a pack keeps in its section (the Java pack's rendered per-member lock) is written as a
// multi-line literal string, readable and merge-friendly, and reads back byte for byte; text a
// literal cannot hold stays a basic string.
func TestLockPackTextIsMultiLine(t *testing.T) {
	text := "# rendered by the pack\n[[artifact]]\nid = \"org.example:lib\"\nsha256 = 'ab'\n\tindented\n"
	for _, tc := range []struct {
		name, value string
		literal     bool
	}{
		{"lock text", text, true},
		{"no trailing newline", "a\nb", true},
		{"three quotes", "a\n'''\n", false},
		{"ends with a quote", "a\nb'", false},
		{"carriage return", "a\r\nb\r\n", false},
		{"one line", "plain", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sec, _ := json.Marshal(map[string]any{"members": map[string]any{"app": tc.value}})
			l := &Lock{Packs: map[string]json.RawMessage{"java": sec}}
			data, err := l.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "app = '''\n"); got != tc.literal {
				t.Errorf("literal %v, want %v:\n%s", got, tc.literal, data)
			}
			back, err := ParseLock("jk-lock.toml", data)
			if err != nil {
				t.Fatalf("%v\n%s", err, data)
			}
			var m struct{ Members map[string]string }
			if err := json.Unmarshal(back.Packs["java"], &m); err != nil || m.Members["app"] != tc.value {
				t.Errorf("read back %q, want %q (%v)", m.Members["app"], tc.value, err)
			}
		})
	}
}

// The Java pack's section beside its member texts: one row per rule pack a guard root extends
// ([[pack.java.guards]], packs/java/DESIGN.md), written as TOML rows and read back as the same JSON.
func TestLockPackSectionRowsRoundTrip(t *testing.T) {
	sec := json.RawMessage(`{"members":{".":"version = 1\n"},"guards":[` +
		`{"root":".","pack":"cc.jumpkick.guards:library","version":"0.70.0","sha256":"` + strings.Repeat("ab", 32) + `","source":"pack:java"},` +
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
