package main

import (
	"slices"
	"strings"
	"testing"
)

// One lock in the two layouts: every kind of row, a members list over several lines, a tool's
// digests in a table of their own.
const (
	texts = `form = 1
[pack.java.members]
"a" = '''
version = 1
generated-by = "jk 0.74.0"
kotlin = "2.4.21"

[native]
metadata-repository = "0.3"

[[artifact]]
name     = "g:lib:jar:"
version  = "1.0"
source   = "central"
checksum = "sha256:11"
scopes   = ["test", "main"]
licenses = ["MIT"]
deps = [
  "g:dep@1",
]

[[plugin]]
coordinate = "g:plug"
version    = "2.0"
checksum   = "sha256:22"

[[tool]]
coordinate = "g:tool"
version    = "3.0"
type       = "exe"
sha256.linux = "33"
sha256.osx = "34"
'''
"b" = '''
version = 1

[[artifact]]
name     = "g:lib:jar:"
version  = "1.0"
source   = "central"
checksum = "sha256:11"
scopes   = ["runtime"]

[[plugin]]
coordinate = "g:plug"
version    = "2.0"
checksum   = "sha256:22"

[[tool]]
resolved-by = "gen"
plugin      = "p"
inputs      = "55"
files = [
  "x.jar",
]
'''
`
	rows = `form = 2
[[pack.java.artifact]]
name = "g:lib:jar:"
version = "1.0"
source = "central"
checksum = "sha256:11"
[pack.java.artifact.members]
a = ["main", "test"]
b = ["runtime"]

[[pack.java.plugin]]
name = "g:plug"
version = "2.0"
checksum = "sha256:22"
members = [
  "a",
  "b",
]

[[pack.java.tool]]
name = "g:tool"
version = "3.0"
type = "exe"
members = ["a"]
[pack.java.tool.sha256]
linux = "33"
osx = "34"

[[pack.java.tool]]
resolved-by = "gen"
plugin = "p"
inputs = "55"
closure = ["x.jar"]
members = ["b"]

[pack.java.members.a]
digest = "sha256:66"
kotlin = "2.4.21"
[pack.java.members.a.native]
metadata-repository = "0.3"
[pack.java.members.b]
digest = "sha256:77"
`
)

func TestTheTwoLayoutsPrintTheSamePins(t *testing.T) {
	want, err := pins([]byte(texts))
	if err != nil {
		t.Fatal(err)
	}
	got, err := pins([]byte(rows))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) || len(got) != 8 {
		t.Errorf("the rows print\n%s\nthe texts\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The platforms a lock is made for are no pin: the released jk's lock names none. What one of them
// lacks is printed, so a lock that leaves an artifact out shows it.
func TestThePlatformRecord(t *testing.T) {
	want, _ := pins([]byte(rows))
	recorded := strings.Replace(rows, "form = 2\n", "form = 2\n[pack.java]\nplatforms = [\n  \"linux-amd64\",\n  \"windows-arm64\",\n]\n", 1)
	got, err := pins([]byte(recorded))
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("a lock that names its platforms prints %q (%v)", got, err)
	}
	got, err = pins([]byte(recorded + `
[[pack.java.unpublished]]
name = "g:native:jar:win"
version = "1.0"
platforms = ["windows-arm64"]
needed-by = ["g:lib"]
members = ["a", "b"]
`))
	if err != nil {
		t.Fatal(err)
	}
	var added []string
	for _, l := range got {
		if !slices.Contains(want, l) {
			added = append(added, l)
		}
	}
	facts := "\tunpublished\tg:native:jar:win\t1.0\t" + `{"needed-by":["g:lib"],"platforms":["windows-arm64"]}`
	if !slices.Equal(added, []string{"a" + facts, "b" + facts}) || len(got) != len(want)+2 {
		t.Errorf("the unpublished row adds %q", added)
	}
}

func TestEveryFactOfAPinIsPrinted(t *testing.T) {
	want, _ := pins([]byte(rows))
	for _, c := range [][2]string{
		{`"sha256:11"`, `"sha256:12"`}, {`a = ["main", "test"]`, `a = ["main"]`}, {"b = [\"runtime\"]\n", ""},
		{"  \"b\",\n", ""}, {`"sha256:22"`, `"sha256:23"`}, {`osx = "34"`, `osx = "35"`}, {`"exe"`, `"zip"`},
		{`version = "3.0"`, `version = "3.1"`}, {`"x.jar"`, `"y.jar"`}, {`kotlin = "2.4.21"`, `kotlin = "2.4.22"`},
		{`"0.3"`, `"0.4"`}, {`source = "central"`, `source = "other"`},
	} {
		text := strings.Replace(rows, c[0], c[1], 1)
		if text == rows {
			t.Fatalf("the lock has no %q", c[0])
		}
		if got, err := pins([]byte(text)); err != nil || slices.Equal(got, want) {
			t.Errorf("%q for %q prints the same pins (%v)", c[1], c[0], err)
		}
	}
	for name, bad := range map[string]string{
		"a row of no member": "[[pack.java.plugin]]\nname = \"g:p\"\n", "an unknown kind": "[[pack.java.other]]\nname = \"x\"\n",
		"an artifact of no member": strings.Replace(rows, "a = [\"main\", \"test\"]\nb = [\"runtime\"]\n", "", 1),
		"a tool of no member":      strings.Replace(rows, `members = ["b"]`, `members = []`, 1),
		"members and no artifact":  "[pack.java.members.a]\nkotlin = \"2.4.21\"\n",
		"texts and no artifact":    "[pack.java.members]\na = \"kotlin = '2.4.21'\"\n",
		"no TOML":                  "<<<<<<<\n", "a member that is a number": "[pack.java.members]\na = 1\n",
	} {
		if got, err := pins([]byte(bad)); err == nil {
			t.Errorf("%s: %q", name, got)
		}
	}
}
