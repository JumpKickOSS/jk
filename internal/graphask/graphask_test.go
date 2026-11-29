package graphask

import (
	"context"
	"slices"
	"testing"
)

func TestName(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Hashing.sha256Hex(Path)", "sha256Hex"},
		{"Hashing.sha256Hex", "sha256Hex"},
		{"cc.jumpkick.Hashing", "Hashing"},
		{"@Measured", "Measured"},
		{"env:APP_PORT", "APP_PORT"},
		{"example.com/m.World", "World"},
		{"Shop#total", "total"},
		{"World*", ""},
		{"", ""},
	} {
		if got := Name(c.in); got != c.want {
			t.Errorf("Name(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWithOf(t *testing.T) {
	if a := Of(context.Background()); a.Off || a.Names != nil {
		t.Errorf("zero: %+v", a)
	}
	a := Of(With(context.Background(), Ask{Off: true, Names: []string{"x"}}))
	if !a.Off || !slices.Equal(a.Names, []string{"x"}) {
		t.Errorf("%+v", a)
	}
}
