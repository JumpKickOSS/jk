package action

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

var (
	keyA   = Key(cas.Sum([]byte("key a")))
	keyB   = Key(cas.Sum([]byte("key b")))
	blob1  = cas.Sum([]byte("one"))
	blob2  = cas.Sum([]byte("two"))
	javaNS = Namespaces{"java": true, "package": true}
)

func sampleRecord() *Record {
	return &Record{
		Task:       "compile-main@0123456789ab",
		Key:        keyA,
		Kind:       "java:compile",
		Writes:     WritesOutputs,
		Created:    time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC),
		Producer:   "jk/0.61.0+abc",
		Host:       "linux-x86_64",
		Toolchains: []Toolchain{jdk25},
		Wall:       1234,
		Derived:    map[string]string{RoleInterface: "abi-token"},
		Inputs:     map[string]string{"source:src/A.java": blob1.String(), "value:options": "-g -parameters", "odd": "100% sure"},
		Env:        map[string]string{"CI": cas.Sum([]byte("true")).String()},
		Outputs: map[string]Output{
			"com/x/A.class": BlobOutput(blob1, 3),
			"com/x/B.class": BlobOutput(blob2, -1),
		},
		Exec: []string{"com/x/A.class"},
		Said: []string{"warning: deprecated", "second\nline"},
	}
}

const sampleText = `TASK compile-main@0123456789ab
KEY ` + "%KEYA%" + `
FORMAT 3
KIND java:compile
WRITES outputs
CREATED 2026-11-26T10:00:00Z
PRODUCER jk/0.61.0+abc
HOST linux-x86_64
TOOLCHAIN toolchain:jdk:eclipse-adoptium/25.0.4.1+1-LTS/0123456789abcdef
WALL 1234
DERIVED interface abi-token
INPUT 100%25%20sure odd
INPUT %BLOB1% source:src/A.java
INPUT -g%20-parameters value:options
ENV b5bea41b6c623f7c09f1bf24dcae58ebab3c0cdd90ad966bc43a45b44867e12b CI
OUTPUT %BLOB1%/3 com/x/A.class
OUTPUT %BLOB2% com/x/B.class
EXEC com/x/A.class
SAID warning: deprecated
SAID second line
END 2
`

func expand(s string) string {
	return strings.NewReplacer("%KEYA%", keyA.String(), "%BLOB1%", blob1.String(), "%BLOB2%", blob2.String()).Replace(s)
}

func TestRecordGoldenText(t *testing.T) {
	got, err := sampleRecord().MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	if want := expand(sampleText); string(got) != want {
		t.Fatalf("text:\n%s\nwant:\n%s", got, want)
	}
}

func TestRecordRoundTrip(t *testing.T) {
	text, _ := sampleRecord().MarshalText()
	r, err := Parse(text, keyA)
	if err != nil {
		t.Fatal(err)
	}
	if r.Inputs["odd"] != "100% sure" || r.Inputs["value:options"] != "-g -parameters" {
		t.Fatalf("an input value with spaces and percents did not read back whole: %q", r.Inputs)
	}
	if r.Outputs["com/x/A.class"] != BlobOutput(blob1, 3) || r.Outputs["com/x/B.class"] != BlobOutput(blob2, -1) {
		t.Fatalf("outputs %v", r.Outputs)
	}
	if !r.IsExec("com/x/A.class") || r.IsExec("com/x/B.class") {
		t.Fatal("exec")
	}
	if len(r.Said) != 2 || r.Said[1] != "second line" {
		t.Fatalf("said %q", r.Said)
	}
	if r.Wall != 1234 || !r.Created.Equal(sampleRecord().Created) || r.Toolchains[0] != jdk25 {
		t.Fatalf("header %+v", r)
	}
	again, _ := r.MarshalText()
	if !bytes.Equal(again, text) {
		t.Fatalf("not stable:\n%s\n%s", text, again)
	}
	if r.TotalBytes() != 3 {
		t.Fatalf("TotalBytes %d", r.TotalBytes())
	}
}

// A variable name Windows allows ("IntelliJ IDEA") keys an action and reads back from its record
// whole: the ENV line ends with the name (JK-BAN4V).
func TestEnvNameWithASpaceKeysAndRoundTrips(t *testing.T) {
	s := mustBuild(t, baseKey().Env("IntelliJ IDEA", "C:\\JetBrains\\bin;").EnvUnset("ProgramFiles(x86)"))
	if s.Key == mustBuild(t, baseKey().Env("IntelliJ IDEA", "other")).Key {
		t.Fatal("the value does not reach the key")
	}
	r := sampleRecord()
	r.Env = s.Env
	text, err := r.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(text, keyA)
	if err != nil {
		t.Fatal(err)
	}
	if back.Env["IntelliJ IDEA"] != s.Env["IntelliJ IDEA"] || back.Env["ProgramFiles(x86)"] != EnvUnset {
		t.Fatalf("env read back as %q", back.Env)
	}
}

// A task is named by its member's folder, which may hold a space (JK-BB1A2), a percent or both.
func TestTaskWithASpaceKeysAndRoundTrips(t *testing.T) {
	const task = "tool app/100%20:java:compile"
	s := mustBuild(t, NewKey("k:x").Producer("p").Task(task))
	if s.Key == mustBuild(t, NewKey("k:x").Producer("p").Task("tool/app/100%20:java:compile")).Key {
		t.Fatal("the task does not reach the key")
	}
	r := sampleRecord()
	r.Task = s.Task
	text, err := r.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(text, keyA)
	if err != nil {
		t.Fatal(err)
	}
	if back.Task != task {
		t.Fatalf("task read back as %q", back.Task)
	}
}

func TestIsEnvName(t *testing.T) {
	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"PATH", true}, {"IntelliJ IDEA", true}, {"ProgramFiles(x86)", true}, {"a.b-c", true}, {"A\tB", true},
		{"", false}, {"A=B", false}, {"=C:", false}, {"A\x00B", false}, {"A\nB", false}, {" A", false},
	} {
		if got := IsEnvName(c.name); got != c.ok {
			t.Errorf("IsEnvName(%q) = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestARecordWithoutTheOptionalHeaderReadsItAsAbsent(t *testing.T) {
	text := "TASK t\nKEY " + keyA.String() + "\nFORMAT 3\nEND 0\n"
	r, err := Parse([]byte(text), keyA)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "" || r.Writes != "" || !r.Created.IsZero() || r.Wall >= 0 || len(r.Toolchains) != 0 || r.Target != "" || r.HostOnly {
		t.Fatalf("absent header read as %+v", r)
	}
}

func TestAReaderSkipsLinesItDoesNotKnow(t *testing.T) {
	text := "TASK t\nKEY " + keyA.String() + "\nFORMAT 3\nFUTURE something new\nLONELYWORD\n\n  \nOUTPUT " + blob1.String() + " a\nEND 1\n"
	r, err := Parse([]byte(text), keyA)
	if err != nil || len(r.Outputs) != 1 {
		t.Fatalf("Parse = %+v, %v", r, err)
	}
	crlf := strings.ReplaceAll(text, "\n", "\r\n")
	if _, err := Parse([]byte(crlf), keyA); err != nil {
		t.Fatalf("CRLF record: %v", err)
	}
}

func TestTornRecords(t *testing.T) {
	head := "TASK t\nKEY " + keyA.String() + "\nFORMAT 3\n"
	out := "OUTPUT " + blob1.String() + "/3 a\nOUTPUT " + blob2.String() + "/3 b\n"
	tests := []struct{ name, text string }{
		{"no END line", head + out},
		{"END disagrees with the outputs", head + out + "END 3\n"},
		{"a record cut between output lines", head + "OUTPUT " + blob1.String() + "/3 a\nEND 2\n"},
		{"a line after END", head + out + "END 2\nOUTPUT " + blob1.String() + " c\n"},
		{"no TASK", "KEY " + keyA.String() + "\nFORMAT 3\nEND 0\n"},
		{"no KEY", "TASK t\nFORMAT 3\nEND 0\n"},
		{"empty", ""},
		{"a key that is not hex", "TASK t\nKEY nothex\nFORMAT 3\nEND 0\n"},
		{"a bad time", head + "CREATED yesterday\nEND 0\n"},
		{"a negative wall", head + "WALL -5\nEND 0\n"},
		{"an input with no name", head + "INPUT value\nEND 0\n"},
		{"a bad toolchain", head + "TOOLCHAIN jdk:25\nEND 0\n"},
	}
	for _, tt := range tests {
		if _, err := Parse([]byte(tt.text), keyA); !errors.Is(err, ErrTorn) {
			t.Errorf("%s: err = %v, want ErrTorn", tt.name, err)
		}
	}
}

func TestEveryPrefixOfARecordIsTornOrTheWholeRecord(t *testing.T) {
	text, _ := sampleRecord().MarshalText()
	for i := 0; i < len(text)-1; i++ {
		if _, err := Parse(text[:i], keyA); err == nil {
			t.Fatalf("prefix of %d bytes parsed:\n%s", i, text[:i])
		}
	}
}

func TestRefusedRecords(t *testing.T) {
	head := "TASK t\nKEY " + keyA.String() + "\nFORMAT 3\n"
	tests := []struct {
		name string
		text string
		key  Key
	}{
		{"a record answers only for the key it names", head + "END 0\n", keyB},
		{"a newer format", strings.Replace(head, "FORMAT 3", "FORMAT 4", 1) + "END 0\n", keyA},
		{"an older format", strings.Replace(head, "FORMAT 3", "FORMAT 2", 1) + "END 0\n", keyA},
		{"no format", "TASK t\nKEY " + keyA.String() + "\nEND 0\n", keyA},
		{"two KEY lines", head + "KEY " + keyA.String() + "\nEND 0\n", keyA},
		{"two outputs at one path", head + "OUTPUT " + blob1.String() + " a\nOUTPUT " + blob2.String() + " a\nEND 1\n", keyA},
		{"an output value that names a path", head + "OUTPUT ../../etc a\nEND 1\n", keyA},
		{"too large", strings.Repeat("x", MaxRecordBytes+1), keyA},
	}
	for _, tt := range tests {
		if _, err := Parse([]byte(tt.text), tt.key); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v, want ErrRefused", tt.name, err)
		}
	}
}

func TestUnsafePathsAreRefused(t *testing.T) {
	unsafe := []string{"../x", "/abs", "a/../../x", "a//b", "./a", "a/.", `a\b`, "C:/x", "c:x", "..", ".", "a\x01b"}
	head := "TASK t\nKEY " + keyA.String() + "\nFORMAT 3\n"
	for _, p := range unsafe {
		if IsSafeRelative(p) {
			t.Errorf("IsSafeRelative(%q) = true", p)
		}
		for _, line := range []string{"OUTPUT " + blob1.String() + " " + p + "\nEND 1\n", "EXEC " + p + "\nEND 0\n"} {
			if _, err := Parse([]byte(head+line), keyA); err == nil {
				t.Errorf("record with path %q parsed", p)
			}
		}
	}
	for _, p := range []string{"a", "a/b.class", "dir/.hidden", "with space/x", "ünïcode/ok", "a..b"} {
		if !IsSafeRelative(p) {
			t.Errorf("IsSafeRelative(%q) = false", p)
		}
	}
}

func TestMarkersAndBlobsReadWhole(t *testing.T) {
	head := "TASK t\nKEY " + keyA.String() + "\nFORMAT 3\n"
	text := head + "OUTPUT 12 tests.run\nOUTPUT 0 tests.failed\nOUTPUT green%20ish status\nOUTPUT " + blob1.String() + "/0 empty.txt\nEND 4\n"
	r, err := Parse([]byte(text), keyA)
	if err != nil {
		t.Fatal(err)
	}
	if r.Outputs["status"].Marker != "green ish" || r.Outputs["tests.run"].Marker != "12" || r.Outputs["empty.txt"] != BlobOutput(blob1, 0) {
		t.Fatalf("outputs %v", r.Outputs)
	}
}

func TestMarshalRefusesWhatParseWouldNotReadBack(t *testing.T) {
	bad := []func(r *Record){
		func(r *Record) { r.Task = "" },
		func(r *Record) { r.Task = "a\nb" },
		func(r *Record) { r.Kind = "java compile" },
		func(r *Record) { r.Writes = "sometimes" },
		func(r *Record) { r.Inputs["bad\nname"] = "v" },
		func(r *Record) { r.Inputs[" leading"] = "v" },
		func(r *Record) { r.Outputs["../x"] = BlobOutput(blob1, 1) },
		func(r *Record) { r.Outputs["m"] = MarkerOutput(blob1.String()) },
		func(r *Record) { r.Outputs["m"] = MarkerOutput("a/b") },
		func(r *Record) { r.Exec = append(r.Exec, "/abs") },
		func(r *Record) { r.Env["X"] = "two words" },
		func(r *Record) { r.Toolchains = append(r.Toolchains, Toolchain{"", "x"}) },
	}
	for i, mutate := range bad {
		r := sampleRecord()
		mutate(r)
		if _, err := r.MarshalText(); err == nil {
			t.Errorf("case %d marshaled", i)
		}
	}
}

func TestShareable(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(r *Record)
		want   bool
	}{
		{"outputs of a known kind", func(r *Record) {}, true},
		{"no writes word", func(r *Record) { r.Writes = "" }, false},
		{"a kind this jk does not know", func(r *Record) { r.Kind = "rust:compile" }, false},
		{"a malformed kind", func(r *Record) { r.Kind = "Java:compile" }, false},
		{"host-only", func(r *Record) { r.HostOnly = true }, false},
		{"outputs holding a marker", func(r *Record) { r.Outputs["m"] = MarkerOutput("1") }, false},
		{"empty outputs", func(r *Record) { r.Outputs = map[string]Output{} }, false},
		{"a verdict", func(r *Record) { r.Writes = WritesVerdict; r.Outputs = map[string]Output{} }, true},
		{"a verdict naming an output", func(r *Record) { r.Writes = WritesVerdict }, false},
		{"a green marker", func(r *Record) {
			r.Writes = WritesTestMarker
			r.Outputs = map[string]Output{"tests.failed": MarkerOutput("0"), "tests.run": MarkerOutput("9")}
		}, true},
		{"a red marker", func(r *Record) {
			r.Writes = WritesTestMarker
			r.Outputs = map[string]Output{"tests.failed": MarkerOutput("2")}
		}, false},
		{"a green ledger", func(r *Record) {
			r.Writes = WritesLedger
			r.Outputs = map[string]Output{"suite/A": MarkerOutput("3,0,0,1700000000,12")}
		}, true},
		{"a ledger holding a failure", func(r *Record) {
			r.Writes = WritesLedger
			r.Outputs = map[string]Output{"suite/A": MarkerOutput("3,0,0,1,1"), "suite/B": MarkerOutput("3,1,0,1,1")}
		}, false},
		{"a cleared ledger", func(r *Record) { r.Writes = WritesLedger; r.Outputs = map[string]Output{} }, false},
		{"an alias", func(r *Record) { r.Writes = WritesAlias }, true},
	}
	for _, tt := range tests {
		r := sampleRecord()
		tt.mutate(r)
		if got := r.Shareable(javaNS); got != tt.want {
			t.Errorf("%s: Shareable = %v", tt.name, got)
		}
	}
}

func TestTheSharedFormKeepsWhatTheRecordSaysAboutItselfAndNothingOfTheMachine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	r := sampleRecord()
	r.Inputs["cp:/opt/store/a.jar"] = "abi:1"
	r.Inputs["source:"+filepath.ToSlash(home)+"/x"] = "1"
	r.Inputs["toolhome"] = "C:/tools/x"
	r.Inputs["rel"] = home + "/inside"
	r.Inputs["value:javaRoots"] = `value:["/opt/ws/app/src/main/java"]`
	shared, err := r.Shared(javaNS)
	if err != nil {
		t.Fatal(err)
	}
	if len(shared.Said) != 0 {
		t.Fatal("SAID lines left the machine")
	}
	for k, v := range shared.Inputs {
		if strings.Contains(k, "/opt/") || strings.Contains(k, home) || strings.Contains(v, home) || strings.HasPrefix(v, "C:/") {
			t.Errorf("machine input left: %s=%s", k, v)
		}
	}
	if shared.Inputs["source:src/A.java"] == "" {
		t.Error("a portable input was dropped")
	}
	if shared.Env["CI"] != Withheld {
		t.Errorf("env value left: %q", shared.Env["CI"])
	}
	if shared.Kind != r.Kind || shared.Producer != r.Producer || shared.Toolchains[0] != jdk25 || shared.Derived[RoleInterface] != "abi-token" || shared.Wall != r.Wall {
		t.Errorf("the header was not kept: %+v", shared)
	}
	if len(r.Said) == 0 || r.Env["CI"] == Withheld {
		t.Error("Shared mutated the original")
	}
	text, err := shared.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(text, keyA); err != nil {
		t.Fatalf("the shared form does not parse: %v", err)
	}
	r.HostOnly = true
	if _, err := r.Shared(javaNS); !errors.Is(err, ErrRefused) {
		t.Fatalf("a host-only record left: %v", err)
	}
}

func TestNamesMachinePath(t *testing.T) {
	for _, home := range []string{"/home/ann", `C:\Users\ann`} {
		for text, want := range map[string]bool{
			"/opt/x":                            true,
			"cp:/opt/x":                         true,
			`["/srv/ws/app/src/main/java"]`:     true,
			`{"roots":["src","/srv/ws/app"]}`:   true,
			"-Dx=/srv/ws":                       true,
			"-I/usr/include":                    true,
			"-cp a.jar:/srv/ws/b.jar":           true,
			"a\n/srv/ws":                        true,
			`"a\n/srv/ws"`:                      true,
			"a\x00/srv/ws":                      true,
			"jar:file:///srv/ws/a.jar!/x":       true,
			`D:\work\app`:                       true,
			`["D:\\work\\app"]`:                 true,
			"C:/tools/x":                        true,
			`["\\\\server\\share\\x"]`:          true,
			`\\server\share`:                    true,
			"home is " + home + "/x":            true,
			"src/main/java":                     false,
			`["src/main/java","src/main/kt"]`:   false,
			"../lib/x":                          false,
			"https://repo.example.com/m2/a.jar": false,
			`["https://repo.example.com/m2"]`:   false,
			"**/*.java":                         false,
			"a / b":                             false,
			"toolchain:go:1.25.1":               false,
			"github.com/a/b@v1.2.3":             false,
			"sha256:0a1b":                       false,
			"-Xlint:all,-Werror":                false,
			"@scope/name":                       false,
			"${dir}/x":                          false,
			"text/html; charset=utf-8":          false,
		} {
			if got := namesMachinePath(text, home); got != want {
				t.Errorf("namesMachinePath(%q, %q) = %v, want %v", text, home, got, want)
			}
		}
	}
}

func TestValidKind(t *testing.T) {
	for k, want := range map[string]bool{
		"java:compile": true, "node:build": true, "go:link": true, "package:native-image": true,
		"image:v1.2": true, "java": false, ":x": false, "Java:x": false, "java:": false,
		"java:-x": false, "java:Compile": false, "a b:c": false,
	} {
		if ValidKind(k) != want {
			t.Errorf("ValidKind(%q) = %v", k, !want)
		}
	}
}

// FuzzParse checks that Parse never panics, and that whatever it accepts marshals to text that
// parses back to the same text: the writer is deterministic and the reader takes back everything
// the writer writes.
func FuzzParse(f *testing.F) {
	text, _ := sampleRecord().MarshalText()
	f.Add(text, keyA.String())
	f.Add([]byte(expand(sampleText)), keyA.String())
	f.Add([]byte("TASK t\nKEY "+keyA.String()+"\nFORMAT 3\nEND 0\n"), keyA.String())
	f.Add([]byte("TASK t\r\nKEY "+keyA.String()+"\r\nFORMAT 3\r\nOUTPUT 0 tests.failed\r\nSAID \r\nEND 1\r\n"), keyA.String())
	f.Add([]byte("TASK t\nKEY "+keyA.String()+"\nFORMAT 3\nINPUT %zz%20 a b\nENV - X\nSCOPE host\nDERIVED x\nEND 0\n"), keyA.String())
	f.Fuzz(func(t *testing.T, data []byte, key string) {
		k, err := ParseKey(key)
		if err != nil {
			k = keyA
		}
		r, err := Parse(data, k)
		if err != nil {
			if !errors.Is(err, ErrTorn) && !errors.Is(err, ErrRefused) {
				t.Fatalf("unclassified error: %v", err)
			}
			return
		}
		m1, err := r.MarshalText()
		if err != nil {
			t.Fatalf("parsed record does not marshal: %v\n%q", err, data)
		}
		r2, err := Parse(m1, k)
		if err != nil {
			t.Fatalf("marshaled record does not parse: %v\n%q", err, m1)
		}
		m2, err := r2.MarshalText()
		if err != nil || !bytes.Equal(m1, m2) {
			t.Fatalf("not stable:\n%q\n%q", m1, m2)
		}
	})
}
