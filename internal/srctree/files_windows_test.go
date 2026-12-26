package srctree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A device and a named pipe have names of their own on Windows, which a plain open takes whatever
// the directory: each is refused, and neither is opened (the pipe's server would see it).
func TestDevicesAndPipes(t *testing.T) {
	tr, dir := tree(t, map[string]string{"a.txt": "a\n", "d/b.txt": "b\n"})
	pipe := `\\.\pipe\jk-srctree-` + filepath.Base(filepath.Dir(dir))
	name, err := windows.UTF16PtrFromString(pipe)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_NOWAIT, 1, 512, 512, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, rel := range []string{
			"NUL", "nul", "CON", "PRN", "AUX", "COM1", "LPT1", "CONIN$", "CONOUT$", "d/NUL", "NUL/a.txt", "NUL.txt", `\\.\NUL`, "//./NUL",
			`\\.\C:`, `\\?\C:\Windows\win.ini`, "//?/C:/Windows/win.ini", `\\.\PhysicalDrive0`,
			pipe, filepath.ToSlash(pipe), "/" + filepath.ToSlash(pipe), `\\?\` + strings.TrimPrefix(pipe, `\\.\`),
			`\\localhost\` + strings.TrimPrefix(pipe, `\\.\`),
		} {
			if got, err := tr.Text(rel); err == nil {
				t.Errorf("Text(%q) = %+v", rel, got)
			}
			if f, err := tr.Raw(rel); err == nil {
				f.Close()
				t.Errorf("Raw(%q) was served", rel)
			}
			if l, err := tr.List(rel); err == nil {
				t.Errorf("List(%q) = %+v", rel, l)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("a device or a pipe was opened, and waited on")
	}
	// ERROR_PIPE_LISTENING: nobody has connected.
	if err := windows.ConnectNamedPipe(h, nil); err != windows.ERROR_PIPE_LISTENING {
		t.Errorf("the pipe was opened: %v", err)
	}
}

// The names Windows opens as another's: a file the rules leave out is not served by an alias of its
// own, nor any file by a name its directory does not list.
func TestAliases(t *testing.T) {
	tr, dir := tree(t, map[string]string{
		"a.txt": "a\n", ".env.production": "K=v\n", "tls/server-certificate.pem": "k\n", "a long name.txt": "a\n",
	})
	for _, rel := range []string{"a.txt.", "a.txt ", "a.txt. .", "a.txt::$DATA", "a.txt:x", "tls./server-certificate.pem", "tls/server-certificate.pem.",
		"tls/server-certificate.pem ", ".env.production.", ".ENV.PRODUCTION"} {
		if got, err := tr.Text(rel); err == nil {
			t.Errorf("Text(%q) = %+v", rel, got)
		}
	}
	for i, rel := range []string{".env.production", "tls/server-certificate.pem", "a long name.txt"} {
		long := filepath.Join(dir, filepath.FromSlash(rel))
		short := shortName(t, long)
		if short == filepath.Base(long) {
			// This volume makes none: it is given one, which an elevated account may do.
			short = "ALIAS~" + strconv.Itoa(i+1)
			if out, err := exec.Command("fsutil", "file", "setshortname", long, short).CombinedOutput(); err != nil {
				t.Skipf("%s has no short name, and cannot be given one: %s", rel, out)
			}
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(long), short)); err != nil {
			t.Fatalf("the short name %s of %s: %v", short, rel, err)
		}
		alias := strings.TrimSuffix(rel, filepath.Base(long)) + short
		if got, err := tr.Text(alias); err == nil {
			t.Errorf("Text(%q) = %+v, by the short name of %s", alias, got, rel)
		}
	}
}

// shortName is the 8.3 name of the file at p, its own name where it has none.
func shortName(t *testing.T, p string) string {
	t.Helper()
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}
