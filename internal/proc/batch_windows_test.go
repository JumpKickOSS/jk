package proc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func commandLine() string { return windows.UTF16PtrToString(windows.GetCommandLine()) }

// systemSplit is CommandLineToArgvW's split of this process's command line.
func systemSplit() []string {
	var n int32
	p, err := windows.CommandLineToArgv(windows.GetCommandLine(), &n)
	if err != nil {
		return nil
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(p))))
	out := make([]string, n)
	for i := range out {
		out[i] = windows.UTF16PtrToString(&p[i][0])
	}
	return out
}

// echoScript prints each argument it gets on a line of its own, as cmd.exe split it (%1 keeps
// its quotes): set while delayed expansion is off, so the value is taken verbatim, and echoed
// through delayed expansion, so nothing in it is parsed again.
const echoScript = "@echo off\r\n" +
	"chcp 65001 >nul\r\n" +
	"setlocal DisableDelayedExpansion\r\n" +
	":loop\r\n" +
	"set x=%1\r\n" +
	"if not defined x goto :eof\r\n" +
	"setlocal EnableDelayedExpansion\r\n" +
	"echo(!x!\r\n" +
	"endlocal\r\n" +
	"shift\r\n" +
	"goto loop\r\n"

// forwardScript hands its arguments (%*) to the argv helper beside it, as a launcher shim does.
const forwardScript = "@\"%~dp0argv helper.exe\" %*\r\n"

// batchDir writes the two scripts and the argv helper into a directory whose name holds spaces,
// cmd.exe's operators and, when percent is set, a %.
func batchDir(t *testing.T, name string) (echo, forward string, env []string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	echo = filepath.Join(dir, "echo args.cmd")
	forward = filepath.Join(dir, "forward args.bat")
	for path, text := range map[string]string{echo: echoScript, forward: forwardScript} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	exe, err := os.Create(filepath.Join(dir, "argv helper.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(exe, self); err != nil {
		t.Fatal(err)
	}
	if err := exe.Close(); err != nil {
		t.Fatal(err)
	}
	_, env = helper("argv")
	return echo, forward, env
}

func runBatch(t *testing.T, script string, env []string, args []string) []string {
	t.Helper()
	var lines []string
	exit, err := Run(context.Background(), Spec{Argv: append([]string{script}, args...), Env: env,
		Stdout: func(l string) { lines = append(lines, l) }, Stderr: func(l string) { t.Logf("stderr: %s", l) }})
	if err != nil {
		t.Fatal(err)
	}
	if !exit.Success() {
		t.Fatalf("%s: %v; output %q", script, exit, lines)
	}
	return lines
}

func echoed(arg string) string {
	var b strings.Builder
	appendBatchArg(&b, arg, false)
	return b.String()
}

// TestBatchFileReceivesEveryArgument runs a real batch file from a directory with spaces over
// the whole table: each argument alone and all together, through Start and through Command.
func TestBatchFileReceivesEveryArgument(t *testing.T) {
	for _, dirName := range []string{"dir with spaces (x86) & co", "percent 100% dir"} {
		t.Run(dirName, func(t *testing.T) {
			echo, forward, env := batchDir(t, dirName)
			// A program built on the C runtime, where one is installed: node.exe.
			node, _ := exec.LookPath("node.exe")
			nodeForward := filepath.Join(filepath.Dir(echo), "forward to node.cmd")
			if node != "" {
				text := "@\"" + node + "\" -e \"console.log(JSON.stringify(process.argv.slice(1)))\" -- %*\r\n"
				if err := os.WriteFile(nodeForward, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Log("no node.exe on PATH: the round trip through a C runtime program is not run")
			}
			var all []string
			for _, c := range batchTable {
				all = append(all, c.arg)
			}
			check := func(t *testing.T, args []string) {
				t.Helper()
				lines := runBatch(t, echo, env, args)
				if len(lines) != len(args) {
					t.Fatalf("echo: %d lines for %d arguments: %q", len(lines), len(args), lines)
				}
				for i, a := range args {
					if lines[i] != echoed(a) {
						t.Errorf("echo: %%%d of %q is %s, want %s", i+1, a, lines[i], echoed(a))
					}
				}
				out := runBatch(t, forward, env, args)
				if len(out) != 1 {
					t.Fatalf("forward: want one line, got %q", out)
				}
				var r argvReport
				if err := json.Unmarshal([]byte(out[0]), &r); err != nil {
					t.Fatalf("forward: %v: %s", err, out[0])
				}
				if got := crtSplit(r.Line)[1:]; !equalStrings(got, args) {
					t.Errorf("forward: the C runtime reads %q, want %q (line %s)", got, args, r.Line)
				}
				// Go's runtime and CommandLineToArgvW read "" inside quotes by the rule before
				// 2008 (a quote, then the quoted part ends), so they agree on every argument
				// without a quote; the C runtime, node.exe and java.exe read it as above.
				if !strings.Contains(strings.Join(args, ""), `"`) {
					if !equalStrings(r.Args, args) {
						t.Errorf("forward: os.Args is %q, want %q (line %s)", r.Args, args, r.Line)
					}
					if !equalStrings(r.System[1:], args) {
						t.Errorf("forward: CommandLineToArgvW read %q, want %q (line %s)", r.System[1:], args, r.Line)
					}
				}
				if node != "" {
					out := runBatch(t, nodeForward, env, args)
					var got []string
					if len(out) != 1 || json.Unmarshal([]byte(out[0]), &got) != nil || !equalStrings(got, args) {
						t.Errorf("forward to node: got %q, want %q", out, args)
					}
				}
			}
			for _, c := range batchTable {
				t.Run(c.name, func(t *testing.T) { check(t, []string{c.arg}) })
			}
			t.Run("all at once", func(t *testing.T) { check(t, all) })
			t.Run("Command", func(t *testing.T) {
				cmd := Command(echo, all...)
				out, err := cmd.Output()
				if err != nil {
					t.Fatal(err)
				}
				lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\r\n")
				if len(lines) != len(all) {
					t.Fatalf("%d lines for %d arguments: %q", len(lines), len(all), lines)
				}
			})
		})
	}
}

// TestBatchFileRefusesWhatItCannotTake: an argument with a line break never reaches cmd.exe.
func TestBatchFileRefusesWhatItCannotTake(t *testing.T) {
	echo, _, env := batchDir(t, "refuse dir")
	marker := filepath.Join(t.TempDir(), "ran")
	_, err := Run(context.Background(), Spec{Argv: []string{echo, "ok", "x\r\ntype nul > " + marker}, Env: env})
	var be *BatchArgError
	if !errors.As(err, &be) || be.Index != 2 {
		t.Fatalf("got %v, want a BatchArgError for argument 2", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the refused command ran")
	}
	if err := Command(echo, "a\nb").Run(); !errors.As(err, &be) {
		t.Fatalf("Command: got %v, want a BatchArgError", err)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
