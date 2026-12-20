//go:build !windows

package release

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// On Unix an installed home runs only when the home, bin and bin/jk are the effective user's and
// writable by no one else, bin/jk is a regular file, and root never runs another user's home; a
// home named through a link is the directory it leads to.
func TestRunnableUnix(t *testing.T) {
	me := os.Geteuid()
	for _, tc := range []struct {
		name    string
		lay     func(t *testing.T, home string) string
		euid    int
		wantErr string
	}{
		{"own home", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, me, ""},
		{"through a link", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(home, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, me, ""},
		{"another user's home", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, -1, "belong to another user, not to this user"},
		{"root and a user's home", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, 0, "belong to another user, and this jk runs as root"},
		{"group-writable bin", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			if err := os.Chmod(filepath.Join(home, "bin"), 0o775); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "bin (mode 0775) writable by its group or by others: only its owner may change what jk runs; chmod go-w HOME HOME/bin HOME/bin/jk"},
		{"other-writable home", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			if err := os.Chmod(home, 0o757); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "writable by its group or by others"},
		{"group-writable jk and home, in one message", func(t *testing.T, home string) string {
			exe := layHome(t, home, "1.0.0")
			if err := os.Chmod(exe, 0o775); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(home, 0o775); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "HOME (mode 0775), HOME/bin/jk (mode 0775) writable"},
		{"bin/jk a link", func(t *testing.T, home string) string {
			exe := layHome(t, home, "1.0.0")
			other := filepath.Join(t.TempDir(), "jk")
			_ = os.WriteFile(other, nil, 0o755)
			_ = os.Remove(exe)
			if err := os.Symlink(other, exe); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "is a link to"},
		{"bin a link", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			other := t.TempDir()
			_ = os.RemoveAll(filepath.Join(home, "bin"))
			if err := os.Symlink(other, filepath.Join(home, "bin")); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "a link to"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if me == 0 && tc.euid == 0 {
				t.Skip("runs as root")
			}
			home := filepath.Join(realTemp(t), "home")
			if err := os.Mkdir(home, 0o755); err != nil {
				t.Fatal(err)
			}
			named := tc.lay(t, home)
			real, _ := RealHome(home)
			// The directories above the home are root's, as on a real system; the home is the
			// test's user's, or another's (euid -1: the home, bin and bin/jk belong to user 4242).
			fake := map[string][2]int{}
			for p := filepath.Dir(real); ; p = filepath.Dir(p) {
				if _, mode, err := statPath(p); err == nil {
					fake[p] = [2]int{0, int(mode)}
				}
				if filepath.Dir(p) == p {
					break
				}
			}
			run := tc.euid
			if tc.euid == -1 {
				run = me
				for _, p := range []string{real, filepath.Join(real, "bin"), filepath.Join(real, "bin", "jk")} {
					_, mode, _ := statPath(p)
					fake[p] = [2]int{4242, int(mode)}
				}
			}
			fakeStats(t, run, fake)
			got, err := Runnable(named)
			if tc.wantErr == "" {
				if err != nil || got != filepath.Join(real, "bin", "jk") {
					t.Fatalf("Runnable = %q, %v", got, err)
				}
				return
			}
			want := strings.ReplaceAll(tc.wantErr, "HOME", real)
			if err == nil || !strings.Contains(err.Error(), want) || got != "" {
				t.Fatalf("Runnable = %q, %v; want an error with %q", got, err, want)
			}
		})
	}
}

// fakeStats makes statPath answer for the paths given (owner, mode), and the file system for the
// others, until the test ends; euid answers me.
func fakeStats(t *testing.T, me int, fake map[string][2]int) {
	t.Helper()
	was, wasEuid := statPath, euid
	statPath = func(p string) (int, os.FileMode, error) {
		if f, ok := fake[p]; ok {
			return f[0], os.FileMode(f[1]), nil
		}
		return was(p)
	}
	euid = func() int { return me }
	t.Cleanup(func() { statPath, euid = was, wasEuid })
}

// The directories above a home are each the user's or root's, and writable by no one else unless
// sticky (StrictModes); as root, only root's. Checked before anything is made, and before a home
// runs.
func TestAncestors(t *testing.T) {
	me := os.Geteuid()
	if me == 0 {
		t.Skip("runs as root")
	}
	dir := int(os.ModeDir | 0o755)
	for _, tc := range []struct {
		name    string
		euid    int
		parent  [2]int // the home's parent: owner, mode
		wantErr string
	}{
		{"the user's", me, [2]int{me, dir}, ""},
		{"root's", me, [2]int{0, dir}, ""},
		{"sticky and open to all (/tmp)", me, [2]int{0, int(os.ModeDir|os.ModeSticky) | 0o777}, ""},
		{"another user's", me, [2]int{me + 1, dir}, "belongs to user " + strconv.Itoa(me+1) + ": another user could put another home in its place"},
		{"group-writable, not sticky", me, [2]int{me, int(os.ModeDir) | 0o775}, "is writable by its group or by others (mode 0775) and not sticky"},
		{"root under a user's directory", 0, [2]int{me, dir}, "and this jk runs as root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The real path: the checks walk it (a system's temporary directory may be a link).
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			parent := filepath.Join(root, "parent")
			home := filepath.Join(parent, "home")
			if err := os.Mkdir(parent, 0o755); err != nil {
				t.Fatal(err)
			}
			// Above parent: root's, as on a real system.
			fake := map[string][2]int{parent: tc.parent}
			for p := root; ; p = filepath.Dir(p) {
				if _, mode, err := statPath(p); err == nil {
					fake[p] = [2]int{0, int(mode)}
				}
				if filepath.Dir(p) == p {
					break
				}
			}
			fakeStats(t, tc.euid, fake)
			_, err = PrepareInstall(home)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("PrepareInstall: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), parent) {
				t.Fatalf("PrepareInstall = %v; want an error naming %s with %q", err, parent, tc.wantErr)
			}
			if _, err := os.Lstat(home); err == nil {
				t.Errorf("made %s before refusing", home)
			}
			// An installed home under it does not run either.
			layHome(t, home, "1.0.0")
			if got, err := Runnable(home); err == nil || got != "" || !strings.Contains(err.Error(), parent) {
				t.Errorf("Runnable = %q, %v", got, err)
			}
		})
	}
}

// An install takes the release site and keys from config.toml only when it is the user's own
// regular file, writable by no one else.
func TestCheckConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lay     func(t *testing.T, cfg string)
		owner   int
		wantErr string
	}{
		{"none", func(*testing.T, string) {}, -1, ""},
		{"the user's", func(t *testing.T, cfg string) { _ = os.WriteFile(cfg, nil, 0o644) }, -1, ""},
		{"group-writable", func(t *testing.T, cfg string) { _ = os.WriteFile(cfg, nil, 0o664); _ = os.Chmod(cfg, 0o664) }, -1, "writable by its group or by others"},
		{"another user's", func(t *testing.T, cfg string) { _ = os.WriteFile(cfg, nil, 0o644) }, os.Geteuid() + 4242, "belong to another user"},
		{"a link", func(t *testing.T, cfg string) {
			other := filepath.Join(t.TempDir(), "c.toml")
			_ = os.WriteFile(other, nil, 0o644)
			_ = os.Symlink(other, cfg)
		}, -1, "is not a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := realTemp(t)
			cfg := filepath.Join(home, "config.toml")
			tc.lay(t, cfg)
			if tc.owner >= 0 {
				_, mode, _ := statPath(cfg)
				fakeStats(t, os.Geteuid(), map[string][2]int{cfg: {tc.owner, int(mode)}})
			}
			err := CheckConfig(home)
			if (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("CheckConfig = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// PrepareInstall refuses a home another user owns, or that root would install into for a user,
// and writes nothing into it.
func TestPrepareInstallRefusesAnotherOwner(t *testing.T) {
	for _, run := range []int{1000, 0} {
		tmp, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		home := filepath.Join(tmp, "home")
		if err := os.Mkdir(home, 0o755); err != nil {
			t.Fatal(err)
		}
		fake := map[string][2]int{home: {4242, int(os.ModeDir | 0o755)}}
		for p := filepath.Dir(home); ; p = filepath.Dir(p) {
			if _, mode, err := statPath(p); err == nil {
				fake[p] = [2]int{0, int(mode)}
			}
			if filepath.Dir(p) == p {
				break
			}
		}
		fakeStats(t, run, fake)
		_, err = PrepareInstall(home)
		if err == nil || !strings.Contains(err.Error(), "belong to another user") || !strings.Contains(err.Error(), home) {
			t.Errorf("euid %d: PrepareInstall of another's home: %v", run, err)
		}
		if ents, _ := os.ReadDir(home); len(ents) != 0 {
			t.Errorf("euid %d: wrote into another's home: %v", run, ents)
		}
	}
}

// PrepareInstall checks the home again once made: a directory swapped in between its first
// checks and the making (here an intermediate directory becomes a link to one others can write)
// is refused, and nothing is written through it.
func TestPrepareInstallChecksAgainAfterMaking(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "parent")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(root, "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(parent, "sub", "home")
	was := beforeMake
	beforeMake = func() {
		if err := os.Symlink(open, filepath.Join(parent, "sub")); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { beforeMake = was }()
	_, err := PrepareInstall(home)
	if err == nil || !IsHomeRefusal(err) || !strings.Contains(err.Error(), open+", above the jk home") {
		t.Fatalf("PrepareInstall through a swapped directory: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(open, "home")); len(ents) != 0 {
		t.Errorf("wrote through the swapped directory: %v", ents)
	}
}

// A home that cannot be read or made is no refusal (the entry point has no home and runs as
// itself); a home failing a check is one.
func TestHomeErrorsAreNotRefusals(t *testing.T) {
	ro := readOnlyDir(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	_ = os.WriteFile(file, nil, 0o644)
	locked := filepath.Join(dir, "locked")
	_ = os.Mkdir(locked, 0o755)
	_ = os.Mkdir(filepath.Join(locked, ".jk"), 0o755)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	open := filepath.Join(dir, "open")
	_ = os.Mkdir(open, 0o755)
	_ = os.Chmod(open, 0o777)
	for _, tc := range []struct {
		name    string
		do      func() error
		refusal bool
	}{
		{"a home under a directory this user cannot write", func() error { _, err := PrepareInstall(filepath.Join(ro, ".jk")); return err }, false},
		{"a home under a file", func() error { _, err := PrepareInstall(filepath.Join(file, ".jk")); return err }, false},
		{"Runnable of a home under a file", func() error { _, err := Runnable(filepath.Join(file, ".jk")); return err }, false},
		{"an unreadable home's parent", func() error { _, err := PrepareInstall(filepath.Join(locked, ".jk")); return err }, false},
		{"Runnable of an unreadable home's parent", func() error { _, err := Runnable(filepath.Join(locked, ".jk")); return err }, false},
		{"a home under a directory others can write", func() error { _, err := PrepareInstall(filepath.Join(open, ".jk")); return err }, true},
	} {
		err := tc.do()
		if err == nil || IsHomeRefusal(err) != tc.refusal {
			t.Errorf("%s: %v, a refusal: %v; want one: %v", tc.name, err, IsHomeRefusal(err), tc.refusal)
		}
	}
}

// readOnlyDir is a directory in the test's temporary directory that this user cannot write (mode
// 0555); the test is skipped where modes are not enforced (root, or a sandbox that lets a probe
// file be made there).
func readOnlyDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Unix permissions, as a user")
	}
	ro := filepath.Join(t.TempDir(), "read-only")
	if err := os.Mkdir(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if f, err := os.Create(filepath.Join(ro, "probe")); err == nil {
		f.Close()
		t.Skip("modes are not enforced here: a file was made in a directory of mode 0555")
	}
	return ro
}

// realTemp is a temporary directory by its real path: the checks walk real paths, and a system's
// temporary directory may be reached through a link.
func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}
