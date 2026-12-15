package main

import "testing"

// The roles that are not the client are matched by their exact words before anything else; every
// other command line, the client's daemon verbs included, is the client's.
func TestRole(t *testing.T) {
	tests := []struct {
		argv []string
		role bool
	}{
		{nil, false},
		{[]string{"daemon"}, false},
		{[]string{"daemon", "status"}, false},
		{[]string{"daemon", "start"}, false},
		{[]string{"daemon", "install-service"}, false},
		{[]string{"-v", "daemon", "run"}, false},
		{[]string{"build", "daemon", "run"}, false},
		{[]string{"gocacheprog", "-no-such-flag"}, true},
		{[]string{"gotest", "-no-such-flag"}, true},
	}
	for _, tt := range tests {
		code, ok := role(tt.argv)
		if ok != tt.role {
			t.Errorf("role(%q) = %v, want %v", tt.argv, ok, tt.role)
		}
		if ok && code != 2 {
			t.Errorf("role(%q) exit %d, want 2 (a bad flag)", tt.argv, code)
		}
	}
}
