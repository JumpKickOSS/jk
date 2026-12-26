package transport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// machine is what one process sees of /proc and of its container's marks.
type machine struct {
	boot, pids  string // the boot's id; the PID namespace
	self, first string // /proc/self/mountinfo and /proc/1/mountinfo; "" is unreadable
	env         string // /run/.containerenv; "" is none
}

func (m machine) root(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"proc/sys/kernel/random/boot_id": m.boot + "\n", "proc/self/mountinfo": m.self, "proc/1/mountinfo": m.first,
		"run/.containerenv": m.env,
	} {
		if text == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "proc/self/ns"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("pid:["+m.pids+"]", filepath.Join(dir, "proc/self/ns/pid")); err != nil {
		t.Fatal(err)
	}
	return dir
}

const (
	hostNS = "4026531836"
	// The host: a btrfs root and /home a subvolume of its own.
	hostMounts = "1 0 0:38 /root / rw,relatime shared:1 - btrfs /dev/sda3 rw\n" +
		"40 1 0:38 /home /home rw,relatime shared:9 - btrfs /dev/sda3 rw\n"
	// A service of the host with a private /tmp: other mounts, the same root.
	serviceMounts = "700 1 0:38 /root / rw,relatime shared:1 - btrfs /dev/sda3 rw\n" +
		"701 700 0:38 /home /home rw,relatime - btrfs /dev/sda3 rw\n702 700 0:50 / /tmp rw - tmpfs tmpfs rw\n"
	boxA = "900 800 0:96 / / rw,relatime - overlay overlay rw\n901 900 0:38 /home/me /home/me rw - btrfs /dev/sda3 rw\n"
	boxB = "950 850 0:100 / / rw,relatime - overlay overlay rw\n951 950 0:38 /home/me /home/me rw - btrfs /dev/sda3 rw\n"
)

// Which daemon of a shared home a process uses: every process of the host the host's, whatever
// its namespaces, and every container its own, whatever it shares with the host. A home that is
// not shared has one daemon, with the plain files, in a container too.
func TestEnvironmentOfAProcess(t *testing.T) {
	const home = "/home/me/.jk"
	const alone = "1 0 8:32 / / rw,relatime - ext4 /dev/sdc rw\n"
	of := func(m machine) environment { return environmentAt(m.root(t), home) }
	a, b := of(machine{boot: "b1", pids: "4026532900", self: boxA, first: boxA, env: `engine="podman"` + "\nname=\"dev box\"\n"}),
		of(machine{boot: "b1", pids: "4026532901", self: boxB, first: boxB})
	for _, tc := range []struct {
		name string
		m    machine
		id   string
	}{
		{"the host", machine{boot: "b1", pids: hostNS, self: hostMounts, first: hostMounts}, ""},
		{"a service of the host with mounts of its own", machine{boot: "b1", pids: hostNS, self: serviceMounts, first: hostMounts}, ""},
		{"the host, its first process hidden", machine{boot: "b1", pids: hostNS, self: hostMounts}, ""},
		{"no /proc", machine{boot: "b1", pids: hostNS}, ""},
		{"a container", machine{boot: "b1", pids: "4026532900", self: boxA, first: boxA}, a.id},
		{"another process of it", machine{boot: "b1", pids: "4026532900", self: boxA + "990 900 0:99 / /tmp rw - tmpfs tmpfs rw\n", first: boxA}, a.id},
		{"a toolbox, which has the host's pids", machine{boot: "b1", pids: hostNS, self: boxA, first: hostMounts, env: "x"}, a.id},
		{"such a one that may not read the host's mounts", machine{boot: "b1", pids: hostNS, self: boxA, env: "x"}, a.id},
		{"a second container", machine{boot: "b1", pids: "4026532901", self: boxB, first: boxB}, b.id},
		{"a virtual machine or WSL, the home its own", machine{boot: "b1", pids: "4026532902", self: alone, first: alone}, ""},
	} {
		if got := of(tc.m); got.id != tc.id {
			t.Errorf("%s: %+v, want id %q", tc.name, got, tc.id)
		}
	}
	if a.id == "" || b.id == "" || a.id == b.id {
		t.Errorf("containers %+v and %+v", a, b)
	}
	if a.name != "dev box" || b.name == "" {
		t.Errorf("names %q and %q", a.name, b.name)
	}
	if later := of(machine{boot: "b2", pids: "4026532900", self: boxA, first: boxA}); later.id == a.id {
		t.Error("a device number of another boot is taken for the same container")
	}
}

// A sandbox that hides the host's processes and keeps its root is the host's when the host's
// daemon said so, and a container is not.
func TestASandboxOfTheHostUsesItsDaemon(t *testing.T) {
	home := filepath.Join(osfile.RealPath(t.TempDir()), "home")
	hostMounts := hostMounts + "77 1 0:77 / " + filepath.Dir(home) + " rw - tmpfs tmpfs rw\n"
	host := environmentAt(machine{boot: "b1", pids: hostNS, self: hostMounts, first: hostMounts}.root(t), home)
	if host.id != "" {
		t.Fatalf("the host: %+v", host)
	}
	useEnvironment(t, home, host)
	ln, err := Listen(ListenOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sandbox := machine{boot: "b1", pids: "4026532950", self: hostMounts, first: hostMounts}
	if e := environmentAt(sandbox.root(t), home); e.id != "" {
		t.Errorf("a sandbox with the host's root is a container: %+v", e)
	}
	box := strings.Replace(hostMounts, "0:38 /root /", "0:96 / /", 1)
	if e := environmentAt((machine{boot: "b1", pids: "4026532950", self: box, first: box}).root(t), home); e.id == "" {
		t.Error("a container is taken for the host")
	}
}

// useEnvironment has this process be in e for home until the test's end.
func useEnvironment(t *testing.T, home string, e environment) {
	t.Helper()
	environments.Store(realHome(home), e)
	t.Cleanup(func() { environments.Delete(realHome(home)) })
}

// A home the host and two containers share has a daemon for each: whichever starts first, every
// client reaches its own or none, and stopping one leaves the others' files.
func TestADaemonForEachEnvironment(t *testing.T) {
	envs := []environment{{mark: "h"}, {id: "aaaa", name: "a", mark: "aaaa"}, {id: "bbbb", name: "b", mark: "bbbb"}}
	for first := range envs {
		home := t.TempDir()
		lns := map[string]Listener{}
		serve := func(e environment) {
			useEnvironment(t, home, e)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, _, err := Dial(ctx, DialOptions{Home: home, Version: "1", Purpose: protocol.PurposeProbe}); err == nil || !strings.Contains(err.Error(), ErrNoDaemon.Error()) {
				t.Fatalf("%q before its daemon started: %v, want none", e.name, err)
			}
			ln, err := Listen(ListenOptions{Home: home})
			if err != nil {
				t.Fatalf("%q: %v", e.name, err)
			}
			t.Cleanup(func() { ln.Close() })
			if _, err := Listen(ListenOptions{Home: home}); err == nil {
				t.Errorf("%q has two daemons", e.name)
			}
			lns[e.id] = ln
		}
		for i := range envs {
			serve(envs[(first+i)%len(envs)])
		}
		for _, e := range envs {
			useEnvironment(t, home, e)
			nc, err := Connect(context.Background(), home, "")
			if err != nil {
				t.Fatalf("%q: %v", e.name, err)
			}
			if got := nc.RemoteAddr().String(); got != lns[e.id].Addr() {
				t.Errorf("%q reached %s, not its own %s", e.name, got, lns[e.id].Addr())
			}
			nc.Close()
		}
		lns["aaaa"].Close()
		for _, e := range []environment{envs[0], envs[2]} {
			if ReadPID(lns[e.id].Paths()) != os.Getpid() {
				t.Errorf("stopping one container's daemon took %q's files", e.name)
			}
		}
	}
}

// foreignDaemon writes what a daemon of another PID namespace leaves in dir, with this process's
// pid, and returns the lock file it holds while it lives.
func foreignDaemon(t *testing.T, home, dir, container string, httpPort string) *os.File {
	t.Helper()
	p := filesIn(realHome(home), dir, false)
	o := proc.Owner{PID: os.Getpid(), Start: "0000.1.1." + shortName(dir)}
	for path, text := range map[string]string{
		p.Record: `{"owner":"` + o.String() + `","mark":"m","container":"` + container + `"}`,
		p.PID:    strings.Split(o.String(), ":")[0] + "\n", p.HTTPPort: httpPort, p.Lock: "",
		filepath.Join(p.Alive, strings.Replace(o.String(), ":", "-", 1)): "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, ok, err := tryLock(filepath.Join(p.Alive, strings.Replace(o.String(), ":", "-", 1)))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// The home's other daemons are named with their environment while they hold their lock; one that
// was killed is not, though its pid is a process here.
func TestOtherDaemonsOfAnEnvironment(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(realHome(home), "daemon")
	useEnvironment(t, home, environment{id: "me", name: "me", mark: "me"})
	foreignDaemon(t, home, root, "", "7777\n")
	foreignDaemon(t, home, filepath.Join(root, containerDirs+"me"), "me", "")
	life := foreignDaemon(t, home, filepath.Join(root, containerDirs+"x"), "box x", "")
	want := []Other{{PID: os.Getpid(), Host: true, HTTPPort: 7777}, {PID: os.Getpid(), Container: "box x"}}
	if got := OtherDaemons(home); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("others %+v, want %+v", got, want)
	}
	_ = unix.Flock(int(life.Fd()), unix.LOCK_UN)
	if got := OtherDaemons(home); len(got) != 1 || got[0] != want[0] {
		t.Errorf("others %+v after the container's was killed, want %+v", got, want[:1])
	}
}

// The files of a container that is gone go a week after its daemon last ran, judged by the
// election's lock; one that runs, one that ran lately and this process's own stay.
func TestSweepGone(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(realHome(home), "daemon")
	now := time.Now()
	make := func(id string, age time.Duration) string {
		dir := filepath.Join(root, containerDirs+id)
		foreignDaemon(t, home, dir, id, "")
		at := now.Add(-age)
		if err := os.Chtimes(filepath.Join(dir, "jkd.environment"), at, at); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	gone, late, runs, mine := make("gone", 8*24*time.Hour), make("late", 6*24*time.Hour), make("runs", 8*24*time.Hour), make("mine", 8*24*time.Hour)
	useEnvironment(t, home, environment{id: "mine", name: "mine", mark: "mine"})
	lock, ok, err := tryLock(filepath.Join(runs, "jkd.lock"))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer unlock(lock)
	if got := SweepGone(home, now); len(got) != 1 || got[0] != gone {
		t.Errorf("swept %v, want %s", got, gone)
	}
	for dir, want := range map[string]bool{gone: false, late: true, runs: true, mine: true, root: true} {
		if exists(dir) != want {
			t.Errorf("%s there: %v, want %v", dir, !want, want)
		}
	}
}

// A daemon that opened the lock file just before a sweep removed it does not take the lock of a
// file nobody else sees for the election.
func TestElectionAfterASweep(t *testing.T) {
	home := t.TempDir()
	useEnvironment(t, home, environment{id: "c", name: "c", mark: "c"})
	p := Paths(home)
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	swept := false
	lockTaken = func(string) {
		if !swept {
			swept = true
			if err := os.RemoveAll(p.Dir); err != nil {
				t.Error(err)
			}
		}
	}
	defer func() { lockTaken = nil }()
	f, ok, err := elect(p)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer unlock(f)
	if !swept {
		t.Fatal("not tried")
	}
	if _, ok, err := tryLock(p.Lock); ok || err != nil {
		t.Errorf("the election is held on a file that is gone: a second daemon's try: %v %v", ok, err)
	}
}

// Stopping counts as using the files: a container's daemon that ran for a month is not swept the
// moment it stops.
func TestAStoppedDaemonsFilesStay(t *testing.T) {
	home := t.TempDir()
	useEnvironment(t, home, environment{id: "c", name: "c", mark: "c"})
	ln, err := Listen(ListenOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Paths()
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(p.Record, old, old); err != nil {
		t.Fatal(err)
	}
	ln.Close()
	useEnvironment(t, home, environment{mark: "h"})
	if got := SweepGone(home, time.Now()); len(got) != 0 {
		t.Errorf("swept %v right after it stopped", got)
	}
}
