package e2e

import (
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// freeTCPPort picks a loopback port that is free now, for a process the test starts later. It is
// taken below the kernel's ephemeral range: a port from binding port 0 lies in that range, and
// any bind to port 0 before the later process binds can be handed it again. In CI a jkd's
// dashboard was (run 47546075834, JK-CM5XW): the dev app could not bind, the dashboard answered
// jk dev's readiness probe, and TestDev read the dashboard.
func freeTCPPort(t *testing.T) int {
	t.Helper()
	lo, hi := pickablePorts()
	if hi-lo < 100 {
		t.Fatalf("the ephemeral port range starts at %d: no room below it for a port no bind to port 0 hands out", hi)
	}
	pickedMu.Lock()
	defer pickedMu.Unlock()
	start := rand.IntN(hi - lo)
	for i := range hi - lo {
		p := lo + (start+i)%(hi-lo)
		if picked[p] {
			continue
		}
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		l.Close()
		picked[p] = true
		return p
	}
	t.Fatalf("no free loopback port in %d-%d", lo, hi-1)
	return 0
}

var (
	pickedMu sync.Mutex
	picked   = map[int]bool{} // ports freeTCPPort handed out in this run
)

// pickablePorts is [lo, hi): up to 10000 ports below the ephemeral range, Linux's
// ip_local_port_range when it can be read, else macOS's and Windows' (49152 up).
func pickablePorts() (lo, hi int) {
	hi = 49152
	if b, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
		if f := strings.Fields(string(b)); len(f) == 2 {
			if n, err := strconv.Atoi(f[0]); err == nil {
				hi = n
			}
		}
	}
	return max(hi-10000, 1024), hi
}

func TestFreeTCPPortIsOutsideTheEphemeralRange(t *testing.T) {
	b, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err != nil {
		t.Skip("no ip_local_port_range here:", err)
	}
	var first, last int
	if _, err := fmt.Sscan(string(b), &first, &last); err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for range 20 {
		p := freeTCPPort(t)
		if p >= first && p <= last {
			t.Fatalf("freeTCPPort = %d, inside the ephemeral range %d-%d that every bind to port 0 draws from", p, first, last)
		}
		if seen[p] {
			t.Fatalf("freeTCPPort handed out %d twice", p)
		}
		seen[p] = true
	}
}
