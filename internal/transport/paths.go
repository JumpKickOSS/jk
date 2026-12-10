package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
	if limit := socketPathLimit(runtime.GOOS); len(p.Socket) > limit {
		p.Socket = shortSocket(dir, os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), lastSocketBase, limit)
	}
	return p
}

// socketPathLimit is the longest socket path goos binds, in bytes: sun_path less its trailing NUL
// (108 bytes on Linux, 104 on macOS and the BSDs).
func socketPathLimit(goos string) int {
	switch goos {
	case "darwin", "ios", "freebsd", "netbsd", "openbsd", "dragonfly":
		return 103
	}
	return 107
}

// shortSocket is where the socket of the daemon directory dir goes when <dir>/jkd.sock is over
// limit: jk-<uid>/<hash of dir>.sock under the first of runtimeDir ($XDG_RUNTIME_DIR), tempDir
// (the temp directory) and last (/tmp on Unix) under which it fits. It reads only its arguments,
// so the daemon and a client that see the same environment pick the same path. When none fits it
// returns <dir>/jkd.sock, which Listen and Dial refuse with checkSocketPath's error.
func shortSocket(dir, runtimeDir, tempDir, last string, limit int) string {
	name := filepath.Join("jk-"+userTag(), shortName(dir)+".sock")
	for _, base := range []string{runtimeDir, tempDir, last} {
		if base == "" {
			continue
		}
		if s := filepath.Join(base, name); len(s) <= limit {
			return s
		}
	}
	return filepath.Join(dir, "jkd.sock")
}

// socketRemedy is how a person gets a socket path that fits and a socket directory only they own.
const socketRemedy = "set XDG_RUNTIME_DIR to a short directory only you can write, " +
	"or use a shorter JK_HOME"

// checkSocketPath fails, naming the path, the limit and the remedy, when p's socket is too long
// to bind or connect to.
func checkSocketPath(p DaemonPaths) error {
	limit := socketPathLimit(runtime.GOOS)
	if len(p.Socket) <= limit {
		return nil
	}
	where := "$XDG_RUNTIME_DIR or the temp directory"
	if lastSocketBase != "" {
		where = "$XDG_RUNTIME_DIR, the temp directory or " + lastSocketBase
	}
	return fmt.Errorf("transport: the socket path %s is %d bytes, over this system's limit of %d, "+
		"and none fits under %s either: %s", p.Socket, len(p.Socket), limit, where, socketRemedy)
}

// socketDirError is the failure of p's short socket directory, where the socket moved
// because the home's own path is too long.
func socketDirError(p DaemonPaths, err error) error {
	return fmt.Errorf("transport: socket directory: %w (the socket is there because %s is over this "+
		"system's limit of %d bytes for a socket path): %s",
		err, filepath.Join(p.Dir, "jkd.sock"), socketPathLimit(runtime.GOOS), socketRemedy)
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
