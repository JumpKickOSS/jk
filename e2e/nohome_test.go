package e2e

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// homeVars are every variable that names a home, or a directory a tool derives from one.
var homeVars = []string{"HOME", "USERPROFILE", "JK_HOME", "JK_STORE_DIR", "JK_M2_LOCAL", "GRADLE_USER_HOME",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA",
	"JAVA_TOOL_OPTIONS", "JK_E2E_TMP"}

// runHomeless runs the real jk in dir with none of homeVars but those in vars. The harness's run
// refuses such an environment (checkEnv), so this holds the owner's real home off itself: a child
// JVM's user.home is a directory of the test's (vars' JAVA_TOOL_OPTIONS and JK_PACK_HOST_JVM_ARGS),
// never the password database's.
func runHomeless(t *testing.T, e *env, dir string, vars []string, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(bin, exe("jk")), args...)
	cmd.Dir = dir
	for _, kv := range e.vars {
		if k, _, _ := strings.Cut(kv, "="); !slices.Contains(homeVars, k) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, vars...)
	for _, kv := range cmd.Env {
		for _, p := range []string{javatest.RealPaths().Home, javatest.RealPaths().M2} {
			if javatest.Mentions(kv, p) {
				t.Fatalf("jk %v would get %s, naming the real %s", args, kv, p)
			}
		}
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	t0 := time.Now()
	unlock := dieWithTest(cmd)
	err := cmd.Run()
	unlock()
	reg.noteDaemon(e.home)
	r := result{stdout: out.String(), stderr: errb.String(), wall: time.Since(t0)}
	if err != nil {
		r.code = -1
		if cmd.ProcessState != nil {
			r.code = cmd.ProcessState.ExitCode()
		}
	}
	return r
}

// filesUnder are the files below dir, slash-separated and relative to it.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// With neither a user's home nor JK_HOME, jk names the remedy and does nothing: it kept its files
// in a .jk of the working directory, while the Java pack's JVM wrote the account's real ~/.jk.
func TestNoHomeRefused(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	for _, tt := range []struct {
		name string
		args []string
		vars []string
		code int
		want string
	}{
		{"build", []string{"build"}, nil, 2, transport.UserHomeVar() + " is not set"},
		{"set but empty", []string{"status"}, []string{transport.UserHomeVar() + "=", "JK_HOME="}, 2, transport.UserHomeVar() + " is not set"},
		{"the daemon", []string{"daemon", "run"}, nil, 2, transport.UserHomeVar() + " is not set"},
		{"JSON lines", []string{"build", "-O", "jsonl"}, nil, 2, `"type":"error"`},
		{"version", []string{"--version"}, nil, 0, "jk "},
		{"help", []string{"--help"}, nil, 0, "build"},
	} {
		r := runHomeless(t, e, dir, tt.vars, tt.args...)
		if r.code != tt.code || !strings.Contains(r.stdout+r.stderr, tt.want) {
			t.Errorf("%s: want exit %d and %q: %s", tt.name, tt.code, tt.want, r)
		}
		if got := filesUnder(t, dir); len(got) != 0 {
			t.Errorf("%s wrote %v in the working directory", tt.name, got)
		}
	}
}

// The client, the daemon and the pack's JVMs of one run keep one jk home and one user's home,
// whichever of the two variables names them. Every JVM's own user.home is a decoy, as the password
// database's home is to a run with another HOME: nothing may be read from it (its settings.xml
// would send the install there) or written to it.
func TestJavaRunKeepsOneHome(t *testing.T) {
	parallel(t, jvmSlots)
	for _, tt := range []struct {
		name string
		// homes are the variables of a run whose directories lie under root, and the two homes.
		homes func(root string) (vars []string, jkHome, userHome string)
	}{
		{"JK_HOME alone", func(root string) ([]string, string, string) {
			h := filepath.Join(root, "jkhome")
			return []string{"JK_HOME=" + h}, h, filepath.Join(h, transport.StandInUserHome)
		}},
		{"the user's home alone", func(root string) ([]string, string, string) {
			u := filepath.Join(root, "user")
			return []string{transport.UserHomeVar() + "=" + u}, filepath.Join(u, ".jk"), u
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stores javatest.Stores
			e := javaEnvWith(t, func(dir string) javatest.Stores {
				stores = javatest.Seed(t, dir, nil)
				return stores
			})
			vars, home, user := tt.homes(filepath.Dir(e.home))
			e.home = home
			reg.addHome(home)
			// The packages, where the homes alone say to look.
			copyTree(t, stores.Store, filepath.Join(home, "store"))
			copyTree(t, stores.M2, filepath.Join(user, ".m2", "repository"))

			decoy := t.TempDir()
			writeAll(t, filepath.Join(decoy, ".m2", "settings.xml"),
				"<settings><localRepository>"+filepath.ToSlash(filepath.Join(decoy, "repository"))+"</localRepository></settings>\n")
			vars = append(vars, "JAVA_TOOL_OPTIONS=-Duser.home="+decoy, "JK_PACK_HOST_JVM_ARGS=-Duser.home="+decoy)

			dir := fixture(t, "javaapp")
			// The harness stops only a daemon whose home is a jkhome.
			t.Cleanup(func() {
				if r := runHomeless(t, e, dir, vars, "daemon", "stop", "--now"); r.code != 0 {
					t.Errorf("jk daemon stop: %s", r)
				}
			})
			for _, args := range [][]string{{"build"}, {"install"}} {
				if r := runHomeless(t, e, dir, vars, args...); r.code != 0 {
					t.Fatalf("jk %v: %s", args, r)
				}
			}
			if got := filesUnder(t, decoy); !slices.Equal(got, []string{".m2/settings.xml"}) {
				t.Errorf("a JVM wrote the home it found for itself: %v", got)
			}
			if _, err := os.Stat(filepath.Join(user, ".m2", "repository", "com", "example", "app", "0.1.0-SNAPSHOT", "app-0.1.0-SNAPSHOT.jar")); err != nil {
				t.Errorf("jk install did not use the run's Maven repository: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, ".jk")); err == nil {
				t.Error("a .jk in the project")
			}
			if runtime.GOOS == "linux" {
				host := javaHost(e.daemonStatus())
				if host == nil || host.PID == 0 {
					t.Fatal("no Java pack host is up")
				}
				b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(host.PID), "environ"))
				if err != nil {
					t.Fatal(err)
				}
				environ := strings.Split(string(b), "\x00")
				for _, want := range []string{"JK_HOME=" + transport.Paths(home).Home, "HOME=" + user} {
					if !slices.Contains(environ, want) {
						t.Errorf("the host did not get %s", want)
					}
				}
			}
		})
	}
}
