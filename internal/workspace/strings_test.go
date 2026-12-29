package workspace

import (
	"slices"
	"strings"
	"testing"
)

func TestManifestStrings(t *testing.T) {
	const doc = `name = "top" # "no"
[a.b]
"x.y" = 'lit\n'
n = 1
list = ["one", { k = "two" }, ["three"]]
[[c]]
d.e = "es\"c"
[a.long]
text = """
first
second"""
empty = ""
`
	want := []string{"name=top", `a|b|x.y=lit\n`, "a|b|list=one", "a|b|list|k=two", "a|b|list=three", `c|d|e=es\"c`, "a|long|text=\nfirst\nsecond", "a|long|empty="}
	for _, eol := range []string{"\n", "\r\n"} {
		data := strings.ReplaceAll(doc, "\n", eol)
		ss, err := ManifestStrings([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range ss {
			got = append(got, strings.Join(s.Key, "|")+"="+strings.ReplaceAll(data[s.Start:s.End], "\r\n", "\n"))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q:\n%q\nwant\n%q", eol, got, want)
		}
	}
	if _, err := ManifestStrings([]byte("a = ")); err == nil {
		t.Error("a document that is none has strings")
	}
}
