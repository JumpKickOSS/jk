package ids

import (
	"testing"

	"jumpkick.build/jk/internal/graph"
)

func TestIDs(t *testing.T) {
	for _, tt := range []struct {
		got  graph.Symbol
		want string
	}{
		{Go("jumpkick.build/jk", "jumpkick.build/jk/internal/graph", Type("Linker"), Method("Put", "")),
			"go gomod jumpkick.build/jk . `jumpkick.build/jk/internal/graph`/Linker#Put()."},
		{Go("", "fmt", Method("Println", "")), "go gomod . . fmt/Println()."},
		{Go("example.com/m", "example.com/m"), "go gomod example.com/m . `example.com/m`/"},
		{Java(Package{}, "com.acme", Type("Shop"), Method("total", Overload(1))), "java . . . com/acme/Shop#total(+1)."},
		{Java(Package{"maven", "app", "1.0"}, "", Type("Main"), Method(JavaConstructor, "")), "java maven app 1.0 Main#`<init>`()."},
		{TS(Package{}, TSModule("src/a/b.ts"), Type("C"), Term("p")), "ts . . . `src/a/b`/C#p."},
		{Local(3), "local 3"},
	} {
		if s := tt.got.String(); s != tt.want {
			t.Errorf("got %q, want %q", s, tt.want)
		}
		if _, err := graph.ParseSymbol(tt.want); err != nil {
			t.Errorf("%q does not parse: %v", tt.want, err)
		}
	}
	for in, want := range map[string]string{"a/b.d.ts": "a/b", "x.tsx": "x", "x.mjs": "x", "README": "README", ".ts": ".ts"} {
		if got := TSModule(in); got != want {
			t.Errorf("TSModule(%q) = %q, want %q", in, got, want)
		}
	}
	if q := Go("m", "m/p", Type("T"), Method("M", "")).Qualified(); q != "m/p.T.M" {
		t.Errorf("qualified %q", q)
	}
}
