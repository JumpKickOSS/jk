package webreq

import "testing"

// The checks Loopback replaced disagreed on localhost's case, on brackets, and on whether the name
// counts at all.
func TestLoopback(t *testing.T) {
	for _, c := range []struct {
		host     string
		is, addr bool
	}{
		{"127.0.0.1", true, true}, {"127.8.8.8", true, true}, {"::1", true, true}, {"[::1]", true, true},
		{"::ffff:127.0.0.1", true, true},
		{"localhost", true, false}, {"LocalHost", true, false},
		{"localhost.example.com", false, false}, {"127.0.0.1.example.com", false, false},
		{"0.0.0.0", false, false}, {"10.0.0.1", false, false}, {"", false, false},
	} {
		if Loopback(c.host) != c.is || LoopbackAddr(c.host) != c.addr {
			t.Errorf("%q: Loopback %v, LoopbackAddr %v; want %v, %v", c.host, Loopback(c.host), LoopbackAddr(c.host), c.is, c.addr)
		}
	}
}
