package gopack

import (
	"reflect"
	"testing"
)

func TestParseModFile(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want ModFile
		err  bool
	}{
		{
			name: "full",
			in: `// a comment
module example.com/m // trailing

go 1.25.0

toolchain go1.27.3

require golang.org/x/sys v0.50.0

require (
	golang.org/x/term v0.48.0
	golang.org/x/text v0.14.0 // indirect
	"example.com/quoted" v1.0.0
)

replace example.com/old v1.0.0 => ../old
replace (
	example.com/a => example.com/b v1.2.3
)

tool golang.org/x/tools/cmd/stringer

godebug default=go1.21
`,
			want: ModFile{
				Module: "example.com/m", Go: "1.25.0", Toolchain: "1.27.3",
				Require: []Require{
					{Path: "golang.org/x/sys", Version: "v0.50.0"},
					{Path: "golang.org/x/term", Version: "v0.48.0"},
					{Path: "golang.org/x/text", Version: "v0.14.0", Indirect: true},
					{Path: "example.com/quoted", Version: "v1.0.0"},
				},
				Replace: []Replace{
					{Old: "example.com/old", OldVersion: "v1.0.0", New: "../old"},
					{Old: "example.com/a", New: "example.com/b", NewVersion: "v1.2.3"},
				},
				Tool: []string{"golang.org/x/tools/cmd/stringer"},
			},
		},
		{
			name: "go.work",
			in:   "go 1.26\n\nuse (\n\t./api\n\t./web\n)\nuse ./tools\n",
			want: ModFile{Go: "1.26", Use: []string{"./api", "./web", "./tools"}},
		},
		{name: "unterminated block", in: "require (\n x v1\n", err: true},
		{name: "bad require", in: "require x\n", err: true},
		{name: "bad replace", in: "replace a b\n", err: true},
		{name: "unterminated string", in: "module \"x\n", err: true},
		{name: "comment slashes inside a string", in: "module \"a//b\"\n", want: ModFile{Module: "a//b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseModFile("go.mod", []byte(tt.in))
			if tt.err {
				if err == nil {
					t.Fatalf("no error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", *got, tt.want)
			}
		})
	}
}

func TestReplaceIsLocal(t *testing.T) {
	tests := map[Replace]bool{
		{New: "../x"}:   true,
		{New: "./x"}:    true,
		{New: "/abs/x"}: true,
		{New: `C:\x`}:   true,
		{New: "example.com/x", NewVersion: "v1.0.0"}: false,
		{New: "example.com/x"}:                       false,
	}
	for r, want := range tests {
		if got := r.IsLocal(); got != want {
			t.Errorf("%+v: %v, want %v", r, got, want)
		}
	}
}
