package syntactic

import (
	"errors"
	"slices"
	"testing"
)

func TestModulePath(t *testing.T) {
	tests := []struct{ src, want string }{
		{"module example.com/m\n\ngo 1.27\n", "example.com/m"},
		{"// a comment\nmodule   example.com/m // trailing\n", "example.com/m"},
		{"module \"example.com/q\"\n", "example.com/q"},
		{"module `example.com/r`\n", "example.com/r"},
		{"go 1.27\n", ""},
		{"modules x\n", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := ModulePath([]byte(tt.src)); got != tt.want {
			t.Errorf("ModulePath(%q) = %q, want %q", tt.src, got, tt.want)
		}
	}
}

func TestDiscover(t *testing.T) {
	files := map[string]string{
		"go.mod":         "module example.com/root\n",
		"svc/go.mod":     "module example.com/svc\n",
		"bad/go.mod":     "go 1.27\n",
		"other/x.go":     "package x\n",
		"missing/go.mod": "",
	}
	read := func(p string) ([]byte, error) {
		if p == "missing/go.mod" {
			return nil, errors.New("gone")
		}
		return []byte(files[p]), nil
	}
	o := Discover([]string{"svc/go.mod", "other/x.go", "go.mod", "bad/go.mod", "missing/go.mod"}, read)
	want := []GoModule{{Root: "", Path: "example.com/root"}, {Root: "svc", Path: "example.com/svc"}}
	if !slices.Equal(o.GoModules, want) {
		t.Errorf("GoModules %+v, want %+v", o.GoModules, want)
	}
	if mod, ip := o.goPackage("svc/api/a.go"); mod != "example.com/svc" || ip != "example.com/svc/api" {
		t.Errorf("goPackage = %q %q", mod, ip)
	}
}
