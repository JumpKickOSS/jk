package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// powershell runs a script made of install.ps1's named functions and body, under each PowerShell
// here, with args; it skips where there is none.
func powershell(t *testing.T, heads []string, body string, args ...string) {
	t.Helper()
	script := "$ErrorActionPreference = 'Stop'\n"
	for _, h := range heads {
		script += scriptFunc(t, filepath.Join("..", "..", "install.ps1"), "function "+h+"(") + "\n"
	}
	ran := false
	for _, ps := range []string{"pwsh", "powershell"} {
		exe, err := exec.LookPath(ps)
		if err != nil {
			continue
		}
		cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-Command", "exit 0")
		env := append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
		if root := filepath.Dir(filepath.Dir(exe)); os.Getenv("DOTNET_ROOT") == "" {
			if _, err := os.Stat(filepath.Join(root, "dotnet")); err == nil {
				env = append(env, "DOTNET_ROOT="+root)
			}
		}
		if cmd.Env = env; cmd.Run() != nil {
			continue // a pwsh that does not start (no .NET beside it)
		}
		ran = true
		file := filepath.Join(t.TempDir(), "edge.ps1")
		if err := os.WriteFile(file, []byte(script+body), 0o644); err != nil {
			t.Fatal(err)
		}
		argv := []string{"-NoProfile", "-NonInteractive"}
		if runtime.GOOS == "windows" {
			argv = append(argv, "-ExecutionPolicy", "Bypass")
		}
		cmd = exec.Command(exe, append(append(argv, "-File", file), args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", ps, err, out)
		}
	}
	if !ran {
		t.Skip("no PowerShell that starts")
	}
}

// The processor is found in each PowerShell, and in a Windows PowerShell 5.1 that has loaded
// PSReadLine as its window does: a script on its input makes it (none given by -Command or -File
// does). There the type's bare name is PSReadLine's copy, and 0.75.0's installer found no build.
func TestInstallPs1FindsTheProcessor(t *testing.T) {
	want := map[string]string{"amd64": "^(X64|AMD64)$", "arm64": "^ARM64$"}[runtime.GOARCH]
	check := "$cpu = Get-HostCpu\nif ($cpu -notmatch '" + want + "') { throw \"processor: [$cpu]\" }\n"
	if runtime.GOOS == "windows" {
		cmd := exec.Command("powershell", "-NoProfile", "-Command", "-")
		cmd.Stdin = strings.NewReader(scriptFunc(t, filepath.Join("..", "..", "install.ps1"), "function Get-HostCpu(") + "\n\n" +
			"$cpu = Get-HostCpu\n\"cpu=[$cpu] window=$([bool](Get-Module PSReadLine))\"\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !regexp.MustCompile(`cpu=\[(X64|AMD64|Arm64)\] window=`).Match(out) {
			t.Errorf("a Windows PowerShell window: %v\n%s", err, out)
		}
		t.Logf("%s", out)
	}
	powershell(t, []string{"Get-HostCpu"}, check)
}

// A version that cannot be moved into place leaves the one that was there (JK-6NE7X C17); one that
// can replaces it, and nothing is left beside it.
func TestInstallPs1KeepsTheOldVersionWhenTheMoveFails(t *testing.T) {
	powershell(t, []string{"Move-IntoPlace"}, `
$root = $args[0] + '/' + [Guid]::NewGuid().ToString('N')
$dest = "$root/1.0.0"
New-Item -ItemType Directory -Path $dest, "$root/1.0.0.part-7" | Out-Null
Set-Content "$dest/which" 'old'
Set-Content "$root/1.0.0.part-7/which" 'new'
$failed = $false
try { Move-IntoPlace "$root/not-there" $dest "$dest.old-7" } catch { $failed = "$_" -match 'cannot put .* in place' }
if (-not $failed) { throw 'the failed move was not told' }
if ((Get-Content "$dest/which") -ne 'old') { throw 'the old version did not come back' }
if (Test-Path "$dest.old-7") { throw 'the old version is aside too' }
Move-IntoPlace "$root/1.0.0.part-7" $dest "$dest.old-7"
if ((Get-Content "$dest/which") -ne 'new') { throw 'the new version is not in place' }
if (@(Get-ChildItem $root).Count -ne 1) { throw "left behind: $(Get-ChildItem $root)" }
`, t.TempDir())
}

// Two runs share no directory: each unpacks under a name of its own.
func TestInstallersUnpackUnderTheirOwnName(t *testing.T) {
	for file, want := range map[string]string{"install.ps1": `$part = "$dest.part-$PID"`, "install.sh": `part="$dest.part-${tmp##*.}"`} {
		b, err := os.ReadFile(filepath.Join("..", "..", file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s has no %s", file, want)
		}
	}
}

// What a timeout ends: the processes below the one started, and never one that names it as its parent
// by an id that was another's before (JK-CAGXZ).
func TestInstallPs1EndsOnlyWhatItStarted(t *testing.T) {
	powershell(t, []string{"Select-Tree", "Stop-Tree"}, `
$t0 = [DateTime]'2026-01-01T12:00:00'
function P($id, $parent, $seconds) { [pscustomobject]@{ ProcessId = $id; ParentProcessId = $parent; CreationDate = $t0.AddSeconds($seconds) } }
$all = @((P 100 1 0), (P 200 100 1), (P 300 200 2), (P 400 100 -3600), (P 500 200 0.5), (P 600 400 5), (P 0 0 -9000), (P 700 9 1))
$got = (@(Select-Tree $all 100 $t0) | ForEach-Object { $_.ProcessId }) -join ' '
if ($got -ne '200 300') { throw "would end: $got" }
if ($env:OS -eq 'Windows_NT') {
    $p = Start-Process cmd.exe -ArgumentList '/d', '/c', 'ping.exe -n 300 127.0.0.1 >NUL' -WindowStyle Hidden -PassThru
    $kids = @()
    for ($i = 0; $i -lt 600 -and -not $kids; $i++) {
        Start-Sleep -Milliseconds 100
        $kids = @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$($p.Id) AND Name='PING.EXE'")
    }
    if (-not $kids) { throw 'cmd.exe started nothing' }
    Stop-Tree $p
    $p.WaitForExit()
    for ($i = 0; $i -lt 600 -and (Get-Process -Id $kids[0].ProcessId -ErrorAction SilentlyContinue); $i++) { Start-Sleep -Milliseconds 100 }
    if (Get-Process -Id $kids[0].ProcessId -ErrorAction SilentlyContinue) { throw 'what cmd.exe started still runs' }
}
`)
	root := filepath.Join("..", "..")
	for _, head := range []string{"function Stop-Tree(", "function Select-Tree("} {
		a, b := scriptFunc(t, filepath.Join(root, "install.ps1"), head), scriptFunc(t, filepath.Join(root, "scripts", "ci", "remote-windows.ps1"), head)
		if a != b {
			t.Errorf("%s) of install.ps1 and scripts/ci/remote-windows.ps1 differ", head)
		}
	}
}

// A signal sent to the shell alone ends install.sh with the signal's code and its directories gone;
// it does not go on to the next step (JK-6NE7X C18).
func TestInstallShEndsOnASignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for Linux and macOS")
	}
	for _, tool := range []string{"sh", "ssh-keygen", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	for sig, code := range map[os.Signal]int{syscall.SIGTERM: 143, syscall.SIGINT: 130} {
		t.Run(sig.String(), func(t *testing.T) {
			base := t.TempDir()
			bin, tmp := filepath.Join(base, "bin"), filepath.Join(base, "tmp")
			for _, d := range []string{bin, tmp} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			// A download under way: it says so, waits to be let go, and succeeds.
			curl := "#!/bin/sh\necho x >>\"$D/asked\"\nwhile [ ! -e \"$D/go\" ]; do sleep 0.02; done\nwhile [ $# -gt 1 ]; do [ \"$1\" = -o ] && : >\"$2\"; shift; done\n"
			if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curl), 0o755); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			cmd := exec.Command("sh", filepath.Join("..", "..", "install.sh"))
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + base, "JK_HOME=" + filepath.Join(base, "jk"), "TMPDIR=" + tmp, "D=" + base}
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(base, "asked")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("install.sh asked for nothing\n%s", out.String())
				}
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(base, "go"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			if got := cmd.ProcessState.ExitCode(); got != code || out.Len() > 0 {
				t.Errorf("exit %d saying %q, want %d and nothing", got, out.String(), code)
			}
			if b, _ := os.ReadFile(filepath.Join(base, "asked")); string(b) != "x\n" {
				t.Errorf("it went on to %d downloads", len(b)/2)
			}
			if left, _ := os.ReadDir(tmp); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
