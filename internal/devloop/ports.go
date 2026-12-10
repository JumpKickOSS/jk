package devloop

import (
	"net"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// The port a program says it listens on: a host:port (or :port) first, else "port 8080". Shared
// by jk dev (an application with no [dev] probe of its own) and MCP's run start.
var (
	// A host (or a space, or the line's start) before the colon is required: a log line's
	// timestamp (2026-12-01T19:14:29) names no port.
	hostPortRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?:localhost|[0-9]{1,3}(?:\.[0-9]{1,3}){3}|\[[0-9a-fA-F:]*\]|\*|\s|^):([0-9]{2,5})\b`)
	})
	portWordRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)\bport\b\D{0,3}([0-9]{2,5})\b`) })
)

// serveRE is a line that says the program serves: "Tomcat started on port 8080", "Listening on
// :8081", "Server running at http://localhost:3000/", Vite's "Local:". A port a line names without
// it is one the program reaches (a database's jdbc:postgresql://localhost:5432), not its own.
var serveRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b(listen\w*|started|running|serving|responding|bound|available|local|server)\b`)
})

// LoggedPort is the port the latest line that says the program serves names (of the last 200
// lines), or 0.
func LoggedPort(lines []string) int {
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-200; i-- {
		if !serveRE().MatchString(lines[i]) {
			continue
		}
		for _, re := range []*regexp.Regexp{hostPortRE(), portWordRE()} {
			if m := re.FindStringSubmatch(lines[i]); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n < 65536 {
					return n
				}
			}
		}
	}
	return 0
}

// PortAnswers reports whether something accepts a connection on port on this machine (127.0.0.1
// or ::1).
func PortAnswers(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return true
		}
	}
	return false
}
