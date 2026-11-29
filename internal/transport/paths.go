package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// DaemonPaths are the files of the daemon of one jk home.
type DaemonPaths struct {
	Home     string // the jk home
	Dir      string // <home>/daemon, owner-only
	Socket   string // the Unix socket (unused on TCP)
	Endpoint string // on TCP: the bound loopback address, one line
	Token    string // on TCP: the shared secret, owner-only
	Lock     string // the election lock
	PID      string // the serving daemon's pid
	Log      string // the daemon's log
	// HTTPToken is the bearer token of the daemon's HTTP surface (REST, event streams, MCP at
	// /mcp), owner-only, stable across restarts. daemon/status names it (http.tokenPath).
	HTTPToken string
}

// Environment variables the transport reads.
const (
	EnvHome      = "JK_HOME"             // the jk home; default ~/.jk
	EnvTransport = "JK_DAEMON_TRANSPORT" // "tcp" or "unix"; default unix except on Windows
	EnvDaemonExe = "JK_DAEMON_EXE"       // the jkd executable Dial spawns
)

// DefaultHome is $JK_HOME, else ~/.jk (else .jk in the working directory when there is no home).
func DefaultHome() string {
	if h := os.Getenv(EnvHome); h != "" {
		return h
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".jk")
	}
	return ".jk"
}

// Paths returns the daemon files under home ("" means DefaultHome). It touches nothing on disk.
func Paths(home string) DaemonPaths {
	if home == "" {
		home = DefaultHome()
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	dir := filepath.Join(home, "daemon")
	p := DaemonPaths{
		Home:     home,
		Dir:      dir,
		Socket:   filepath.Join(dir, "jkd.sock"),
		Endpoint: filepath.Join(dir, "jkd.endpoint"),
		Token:    filepath.Join(dir, "jkd.token"),
		Lock:     filepath.Join(dir, "jkd.lock"),
		PID:      filepath.Join(dir, "jkd.pid"),
		Log:      filepath.Join(dir, "jkd.log"),

		HTTPToken: filepath.Join(dir, "jkd.http-token"),
	}
	if len(p.Socket) > socketPathLimit() {
		p.Socket = filepath.Join(shortSocketRoot(), shortName(dir)+".sock")
	}
	return p
}

// socketPathLimit is the longest socket path the OS binds, in bytes, without the trailing NUL.
func socketPathLimit() int {
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return 103
	}
	return 107
}

// shortSocketRoot is <runtime>/jk-<uid>: $XDG_RUNTIME_DIR when set, else the temp directory.
func shortSocketRoot() string {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "jk-"+userTag())
}

func userTag() string {
	if uid := os.Getuid(); uid >= 0 {
		return strconv.Itoa(uid)
	}
	if u := os.Getenv("USERNAME"); u != "" {
		return u
	}
	return "user"
}

func shortName(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return hex.EncodeToString(sum[:])[:16]
}
