package protocol

import (
	"reflect"
	"testing"
)

func TestDepUpdateMove(t *testing.T) {
	pin := DepUpdate{Package: "maven:g:a", Current: "1.0", Selector: "1.0", Compatible: "1.1", Latest: "2.0", Direct: true}
	with := func(f func(*DepUpdate)) DepUpdate { u := pin; f(&u); return u }
	for _, c := range []struct {
		name  string
		u     DepUpdate
		names []string
		major bool
		want  string
	}{
		{"an exact pin on its major", pin, nil, false, "1.1"},
		{"past it", pin, nil, true, "2.0"},
		{"named whole", pin, []string{"maven:g:a"}, false, "1.1"},
		{"named without its kind", pin, []string{"g:a"}, false, "1.1"},
		{"named by its end", pin, []string{"x", "a"}, false, "1.1"},
		{"named by its kind and end", pin, []string{"maven:a"}, false, "1.1"},
		{"another named", pin, []string{"b"}, false, ""},
		{"named by the table that holds it", with(func(u *DepUpdate) { u.Table = "quarkus" }), []string{"quarkus"}, false, "1.1"},
		{"a range", with(func(u *DepUpdate) { u.Selector = "^1" }), nil, false, ""},
		{"no version written", with(func(u *DepUpdate) { u.Selector = "" }), nil, false, ""},
		{"none on its major", with(func(u *DepUpdate) { u.Compatible = "" }), nil, false, ""},
		{"not its own", with(func(u *DepUpdate) { u.Direct = false }), nil, false, ""},
	} {
		if got := c.u.Move(c.names, c.major); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A package resolved at two versions moves in each role by itself, and a change says which of the
// member's declarations it is of, whole.
func TestMovesNameEveryRole(t *testing.T) {
	members := []MemberDeps{{Member: "app", Updates: []DepUpdate{
		{Package: "m:g:a", Current: "1.0", Selector: "1.0", Compatible: "1.1", Direct: true, Scope: "main,test"},
		{Package: "m:g:a", Current: "2.0", Selector: "2.0", Compatible: "2.4", Direct: true, Scope: "processor"},
	}}}
	got := Moves(members, []string{"g:a"}, false)
	want := []MemberChange{{Member: "app", Add: []DepChange{
		{Package: "m:g:a", Version: "1.1", Scope: "main,test"},
		{Package: "m:g:a", Version: "2.4", Scope: "processor"},
	}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("moves %+v, want %+v", got, want)
	}
}
