package e2e

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Nothing the daemon starts opens a console window on the user's desktop (internal/proc,
// console.go). A window exists, and is found here, whether or not anyone sees the desktop it is
// on, so these hold over ssh and on a CI runner too.

// consoleClasses are the window classes a console window has: the classic console's, and the one
// that stands for a console a terminal program shows.
var consoleClasses = map[string]bool{"ConsoleWindowClass": true, "PseudoConsoleWindow": true}

// consoleWindow is one window and the process it belongs to: a console window's is the program the
// console was made for, not the console host.
type consoleWindow struct {
	hwnd  windows.HWND
	pid   int
	class string
}

var (
	enumMu    sync.Mutex
	enumFound []consoleWindow
	enumEach  = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
			var name [64]uint16
			if n, err := windows.GetClassName(h, &name[0], int32(len(name))); err == nil && n > 0 {
				if class := windows.UTF16ToString(name[:n]); consoleClasses[class] {
					var pid uint32
					_, _ = windows.GetWindowThreadProcessId(h, &pid)
					enumFound = append(enumFound, consoleWindow{h, int(pid), class})
				}
			}
			return 1
		})
	})
)

func consoleWindows() []consoleWindow {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFound = nil
	_ = windows.EnumWindows(enumEach(), unsafe.Pointer(nil))
	return enumFound
}

// procTree remembers every process it has seen, so a program that has ended still has its place.
type procTree struct {
	all map[int]procEntry
	old map[int]bool // there before the watch began
}

func (p procTree) look() {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(h, &e); err == nil; err = windows.Process32Next(h, &e) {
		p.all[int(e.ProcessID)] = procEntry{pid: int(e.ProcessID), ppid: int(e.ParentProcessID), comm: windows.UTF16ToString(e.ExeFile[:])}
	}
}

// chain is the programs from pid up, and whether they reach root; known is false when they end at
// one that was never seen, above a program started since the watch began (an old program's parent
// may be long gone).
func (p procTree) chain(pid, root int) (names string, under, known bool) {
	var all []string
	old := false
	for i := 0; i < 64; i++ {
		r, ok := p.all[pid]
		if !ok {
			return strings.Join(all, " < "), false, old
		}
		old = p.old[pid]
		all = append(all, r.comm)
		if pid == root {
			return strings.Join(all, " < "), true, true
		}
		pid = r.ppid
	}
	return strings.Join(all, " < "), false, true
}

// watchWindows looks for console windows of root's descendants until the returned stop, which
// gives the programs that had one. A window whose program was gone before it could be seen counts:
// nothing else on the machine is shown to have opened it.
func watchWindows(root int) (stop func() []string) {
	tree, seen := procTree{all: map[int]procEntry{}, old: map[int]bool{}}, map[windows.HWND]bool{}
	tree.look()
	for pid := range tree.all {
		tree.old[pid] = true
	}
	for _, w := range consoleWindows() {
		seen[w.hwnd] = true // there before root's work began
	}
	var found []string
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			tree.look()
			for _, w := range consoleWindows() {
				if seen[w.hwnd] {
					continue
				}
				seen[w.hwnd] = true
				if _, ok := tree.all[w.pid]; !ok {
					tree.look()
				}
				switch names, under, known := tree.chain(w.pid, root); {
				case !known:
					found = append(found, fmt.Sprintf("%s < a program that had ended before it was seen (pid %d, %s)", names, w.pid, w.class))
				case under:
					found = append(found, names+" ("+w.class+")")
				}
			}
			select {
			case <-quit:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	return func() []string { close(quit); <-done; return found }
}

// noWindows runs the verbs in dir and fails when a program under the home's daemon had a console
// window meanwhile.
func noWindows(t *testing.T, e *env, dir string, verbs ...[]string) {
	t.Helper()
	if r := e.jk(e.user, "daemon", "start"); r.code != 0 {
		t.Fatalf("jk daemon start: %s", r)
	}
	d := daemonStatus(t, e)
	if d.PID <= 0 {
		t.Fatalf("no daemon to watch: %+v", d)
	}
	stop := watchWindows(d.PID)
	for _, v := range verbs {
		if r := e.jk(dir, v...); r.code != 0 {
			t.Errorf("jk %s: %s", strings.Join(v, " "), r)
		}
	}
	for _, w := range stop() {
		t.Errorf("opened a console window: %s", w)
	}
	if after := daemonStatus(t, e); after.PID != d.PID {
		t.Fatalf("watched daemon %d, and %d answers now", d.PID, after.PID)
	}
}

// TestWatchSeesAWindow: the watch finds a console window when there is one (kept off the screen
// here), so finding none in the tests below means none was opened.
func TestWatchSeesAWindow(t *testing.T) {
	stop := watchWindows(windowsPid())
	cmd := exec.Command("ping", "-n", "2", "127.0.0.1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(stop(), "\n"); !strings.Contains(strings.ToLower(got), "ping.exe") {
		t.Fatalf("the watch saw %q, not ping's window", got)
	}
}

func windowsPid() int { return int(windows.GetCurrentProcessId()) }

// ownWindow is a Go test that fails when the process it runs in has a console window.
const ownWindow = `package calc

import (
	"syscall"
	"testing"
)

func TestOwnWindow(t *testing.T) {
	if h, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow").Call(); h != 0 {
		t.Fatalf("this test runs in a console window (%#x)", h)
	}
}
`

func TestGoOpensNoWindow(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	writeFile(t, filepath.Join(dir, "calc", "window_test.go"), ownWindow)
	noWindows(t, e, dir, []string{"build"}, []string{"test"})
}

func TestNodeOpensNoWindow(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := nodeMono(t, "1.0.0", false)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	noWindows(t, e, dir, []string{"build"}, []string{"test"})
}

func TestJavaOpensNoWindow(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	noWindows(t, e, dir, []string{"build"}, []string{"test"})
}
