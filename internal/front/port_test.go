package front

import (
	"errors"
	"net"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
)

// With a fixed http-port the second daemon of a home cannot bind it. Its status names the daemon
// that has the port and what to do; a port something else holds stays the system's own error.
func TestTheHomesOtherDaemonHasThePort(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := taken.Addr().(*net.TCPAddr).Port
	_, bindErr := net.Listen("tcp", taken.Addr().String())
	if bindErr == nil {
		t.Fatal("bound a port twice")
	}
	addr := taken.Addr().String()
	for _, tc := range []struct {
		name   string
		others []transport.Other
		want   string
	}{
		{"the other elevation", []transport.Other{{PID: 7, Elevated: true, HTTPPort: port}}, "an elevated jkd (pid 7)"},
		{"a container", []transport.Other{{PID: 7, Host: true, HTTPPort: port + 1}, {PID: 8, Container: "dev", HTTPPort: port}}, "container dev"},
	} {
		got := portTaken(bindErr, addr, tc.others).Error()
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "Leave http-port out of config.toml") {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
	for _, others := range [][]transport.Other{nil, {{PID: 7, HTTPPort: port + 1}}, {{PID: 7}}} {
		if got := portTaken(bindErr, addr, others); !errors.Is(got, bindErr) {
			t.Errorf("others %+v: %v, want the system's error", others, got)
		}
	}
}
