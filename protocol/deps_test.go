package protocol

import "testing"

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
