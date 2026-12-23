package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// DaemonPaths are the files of the daemon of one jk home and one elevation.
type DaemonPaths struct {
	// Home is the jk home by its real path (osfile.RealPath): every client and the daemon name
	// one home one way however it was spelled (a JK_HOME through a link, macOS's /var), so they
	// pick the same short socket, and every path the daemon reports under it is real, as the
	// workspaces' paths are.
	Home string
	Dir  string // <home>/daemon, owner-only
	// Elevated names the files of the daemon an elevated process of Windows starts and uses
	// (jkd-elevated.*), beside those of the user's unelevated daemon (jkd.*). Always false
	// outside Windows.
	Elevated bool
	Socket   string // the Unix socket (unused on TCP)
	Endpoint string // on TCP: the bound loopback address, one line
	Token    string // on TCP: the shared secret, owner-only
	Lock     string // the election lock
	PID      string // the serving daemon's pid
	Log      string // the daemon's log
	// Children is the directory where the daemon records the process groups it starts, for its
	// successor to stop when it was killed (proc.TrackChildren).
	Children string
	// SuperviseLog is what `jk daemon supervise` says, when a service manager runs it.
	SuperviseLog string
	// HTTPToken is the bearer token of the daemon's HTTP surface (REST, event streams, MCP at
	// /mcp), owner-only, stable across restarts. daemon/status names it (http.tokenPath).
	HTTPToken string
	// HTTPPort is the port the daemon's HTTP surface last bound, tried first on its next start.
	HTTPPort string
}

// Environment variables the transport reads.
const (
	EnvHome      = "JK_HOME"             // the jk home; default ~/.jk (HomeOf)
	EnvTransport = "JK_DAEMON_TRANSPORT" // "tcp" or "unix"; default unix except on Windows
)

// UserHomeVar is the variable that names the user's home: USERPROFILE on Windows, HOME elsewhere.
func UserHomeVar() string {
	if runtime.GOOS == "windows" {
		return "USERPROFILE"
	}
	return "HOME"
}

// ErrNoHome is a process that was told neither its jk home nor its user's. There is no other place
// to keep jk's files: not the working directory, and not the account's home as the password
// database has it, which is the real one of a run whose HOME was taken away on purpose.
var ErrNoHome = errors.New("jk has no home directory: " + UserHomeVar() + " is not set to an absolute path. " +
	"Set it, or set " + EnvHome + " to the directory jk is to keep its files in")

// userHome is the user's home lookup names, "" when it names none: unset, empty or relative.
func userHome(lookup func(string) (string, bool)) string {
	if h, _ := lookup(UserHomeVar()); filepath.IsAbs(h) {
		return h
	}
	return ""
}

// HomeOf is the jk home of an environment: JK_HOME, else .jk in the user's home, else ErrNoHome.
func HomeOf(lookup func(string) (string, bool)) (string, error) {
	if h, _ := lookup(EnvHome); strings.TrimSpace(h) != "" {
		return h, nil
	}
	if h := userHome(lookup); h != "" {
		return filepath.Join(h, ".jk"), nil
	}
	return "", ErrNoHome
}

// DefaultHome is HomeOf this process's environment.
func DefaultHome() (string, error) { return HomeOf(os.LookupEnv) }

// StandInUserHome is the directory under a jk home that is the user's home of a run with none.
const StandInUserHome = "user"

// SettleUserHome gives this process a user's home when its environment names none: <home>/user,
// set in UserHomeVar, so this process and everything it starts agree on one. A program left
// without it picks its own: a JVM reads the password database, and writes the account's real home.
func SettleUserHome(home string) error {
	if userHome(os.LookupEnv) != "" {
		return nil
	}
	return os.Setenv(UserHomeVar(), filepath.Join(Paths(home).Home, StandInUserHome))
}

// Paths returns the files under home of the daemon this process starts and uses: on Windows, the
// elevated daemon's when this process runs elevated, else the unelevated one's. It writes nothing:
// it reads the links on the way to home. An empty home has no files: the zero DaemonPaths, which
// Dial and Listen refuse.
func Paths(home string) DaemonPaths { return pathsFor(home, osfile.IsElevated()) }

// OtherPaths are the files under home of the daemon of the other elevation, which this process
// never starts nor uses: the unelevated daemon's to an elevated process, and the reverse. ok is
// false outside Windows, where a user has one.
func OtherPaths(home string) (p DaemonPaths, ok bool) {
	if runtime.GOOS != "windows" {
		return DaemonPaths{}, false
	}
	return pathsFor(home, !osfile.IsElevated()), true
}

func pathsFor(home string, elevated bool) DaemonPaths {
	if home == "" {
		return DaemonPaths{}
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	home = osfile.RealPath(home)
	dir := filepath.Join(home, "daemon")
	base, children := "jkd", "children"
	if elevated {
		base, children = "jkd-elevated", "children-elevated"
	}
	p := DaemonPaths{
		Home:     home,
		Dir:      dir,
		Elevated: elevated,
		Socket:   filepath.Join(dir, base+".sock"),
		Endpoint: filepath.Join(dir, base+".endpoint"),
		Token:    filepath.Join(dir, base+".token"),
		Lock:     filepath.Join(dir, base+".lock"),
		PID:      filepath.Join(dir, base+".pid"),
		Log:      filepath.Join(dir, base+".log"),
		Children: filepath.Join(dir, children),

		SuperviseLog: filepath.Join(dir, base+"-supervise.log"),
		HTTPToken:    filepath.Join(dir, base+".http-token"),
		HTTPPort:     filepath.Join(dir, base+".http-port"),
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
