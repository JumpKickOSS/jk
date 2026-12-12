package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/protocol"
)

// Entering a project sets its variables and puts its directories on PATH, remembering what was
// there; leaving puts every variable back and takes the directories off.
func TestHookLinesRoundTrip(t *testing.T) {
	syn, _ := syntaxFor("bash")
	env := map[string]string{"PATH": "/usr/bin:/bin", "JAVA_HOME": "/old/jdk"}
	get := func(k string) string { return env[k] }
	apply := func(lines []string) {
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "export "):
				k, v, _ := strings.Cut(strings.TrimPrefix(l, "export "), "=")
				env[k] = strings.Trim(v, "'")
			case strings.HasPrefix(l, "unset "):
				delete(env, strings.TrimPrefix(l, "unset "))
			}
		}
	}
	want := &protocol.ToolchainEnv{Path: []string{"/jdk25/bin"}, Set: map[string]string{"JAVA_HOME": "/jdk25"}, Unset: []string{"JDK_JAVA_OPTIONS"}}
	env["JDK_JAVA_OPTIONS"] = "-Xmx1g"
	apply(hookLines(syn, decodeDiff(get(diffVar)), want, "k1", get))
	if env["JAVA_HOME"] != "/jdk25" || env["PATH"] != "/jdk25/bin:/usr/bin:/bin" || env["JDK_JAVA_OPTIONS"] != "" || env[diffVar] == "" {
		t.Fatalf("entered: %v", env)
	}
	// Another project with a different JDK, then out of every project.
	other := &protocol.ToolchainEnv{Path: []string{"/jdk21/bin"}, Set: map[string]string{"JAVA_HOME": "/jdk21"}}
	apply(hookLines(syn, decodeDiff(get(diffVar)), other, "k2", get))
	if env["JAVA_HOME"] != "/jdk21" || env["PATH"] != "/jdk21/bin:/usr/bin:/bin" || env["JDK_JAVA_OPTIONS"] != "-Xmx1g" {
		t.Fatalf("moved: %v", env)
	}
	apply(hookLines(syn, decodeDiff(get(diffVar)), nil, "", get))
	if env["JAVA_HOME"] != "/old/jdk" || env["PATH"] != "/usr/bin:/bin" || env[diffVar] != "" || env["JDK_JAVA_OPTIONS"] != "-Xmx1g" {
		t.Fatalf("left: %v", env)
	}
}

func TestHookLinesPowerShell(t *testing.T) {
	pwshSyn, ok1 := syntaxFor("pwsh")
	psSyn, ok2 := syntaxFor("powershell")
	if !ok1 || !ok2 {
		t.Fatalf("syntaxFor pwsh=%v powershell=%v, want both true", ok1, ok2)
	}
	env := map[string]string{"PATH": `C:\Windows\System32`, "JAVA_HOME": `C:\old\jdk`}
	want := &protocol.ToolchainEnv{
		Path:  []string{`C:\O'Brien\jdk\bin`},
		Set:   map[string]string{"JAVA_HOME": `C:\O'Brien\jdk`},
		Unset: []string{"JDK_JAVA_OPTIONS"},
	}
	gotPwsh := strings.Join(hookLines(pwshSyn, envDiff{}, want, "k1", func(k string) string { return env[k] }), "\n")
	gotPS := strings.Join(hookLines(psSyn, envDiff{}, want, "k1", func(k string) string { return env[k] }), "\n")
	if gotPwsh != gotPS {
		t.Fatalf("pwsh and powershell hook lines differ:\npwsh:\n%s\npowershell:\n%s", gotPwsh, gotPS)
	}
	for _, sub := range []string{
		`$Env:JAVA_HOME = 'C:\O''Brien\jdk'`,
		`Remove-Item -ErrorAction SilentlyContinue -Path Env:/JDK_JAVA_OPTIONS`,
		`$Env:PATH = 'C:\O''Brien\jdk\bin` + pwshSyn.sep + `C:\Windows\System32'`,
	} {
		if !strings.Contains(gotPwsh, sub) {
			t.Errorf("missing %q in:\n%s", sub, gotPwsh)
		}
	}
}

func TestActivateShells(t *testing.T) {
	t.Run("pwsh and powershell match", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "O'Brien")
		h1 := newHarness(t, nil)
		h1.c.homeDir = home
		if code := h1.run("activate", "pwsh"); code != 0 {
			t.Fatalf("activate pwsh exit %d: %s", code, h1.err.String())
		}
		h2 := newHarness(t, nil)
		h2.c.homeDir = home
		if code := h2.run("activate", "powershell"); code != 0 {
			t.Fatalf("activate powershell exit %d: %s", code, h2.err.String())
		}
		if h1.out.String() != h2.out.String() {
			t.Fatalf("pwsh and powershell activate scripts differ:\npwsh:\n%s\npowershell:\n%s", h1.out.String(), h2.out.String())
		}
		if !strings.Contains(h1.out.String(), "O''Brien") {
			t.Errorf("expected single-quote escaping for PowerShell path:\n%s", h1.out.String())
		}
	})

	t.Run("supported and unsupported shells", func(t *testing.T) {
		for _, sh := range []string{"bash", "zsh", "fish", "pwsh", "powershell"} {
			h := newHarness(t, nil)
			if code := h.run("activate", sh); code != 0 || strings.TrimSpace(h.out.String()) == "" {
				t.Errorf("activate %s: code=%d out=%q err=%q", sh, code, h.out.String(), h.err.String())
			}
		}
		h := newHarness(t, nil)
		if code := h.run("activate", "tcsh"); code != args.ExitUsage {
			t.Errorf("activate tcsh: code=%d, want %d", code, args.ExitUsage)
		}
	})

	t.Run("no shell argument", func(t *testing.T) {
		tests := []struct {
			shell    string
			wantCode int
			wantSub  string
		}{
			{"/bin/zsh", 0, `eval "$(jk activate zsh)"`},
			{"/usr/bin/fish", 0, `jk activate fish | source`},
			{"pwsh", 0, `jk activate pwsh | Out-String | Invoke-Expression`},
			{"powershell", 0, `jk activate powershell | Out-String | Invoke-Expression`},
			{"", args.ExitUsage, `jk activate bash|zsh|fish|pwsh|powershell`},
		}
		for _, tc := range tests {
			h := newHarness(t, nil)
			h.c.environ = func() []string {
				if tc.shell == "" {
					return nil
				}
				return []string{"SHELL=" + tc.shell}
			}
			if code := h.run("activate"); code != tc.wantCode {
				t.Errorf("SHELL=%q: code=%d, want %d (err=%q)", tc.shell, code, tc.wantCode, h.err.String())
			}
			if !strings.Contains(h.err.String(), tc.wantSub) {
				t.Errorf("SHELL=%q: err=%q, want %q", tc.shell, h.err.String(), tc.wantSub)
			}
		}
	})
}

func TestEnvLookupWindowsCaseInsensitive(t *testing.T) {
	h := newHarness(t, nil)
	h.c.environ = func() []string { return []string{`Path=C:\Windows\System32`, `Java_Home=C:\jdk`} }

	h.c.windows = true
	if got := h.c.envLookup()("PATH"); got != `C:\Windows\System32` {
		t.Fatalf("windows PATH = %q, want C:\\Windows\\System32", got)
	}
	if got := h.c.envLookup()("JAVA_HOME"); got != `C:\jdk` {
		t.Fatalf("windows JAVA_HOME = %q, want C:\\jdk", got)
	}

	h.c.windows = false
	if got := h.c.envLookup()("PATH"); got != "" {
		t.Fatalf("unix PATH = %q, want empty for mixed-case Path", got)
	}
}

// TestActivatePowerShellExec runs the activation script emitted by `jk activate pwsh` and
// `jk activate powershell` in every installed PowerShell (pwsh and Windows PowerShell 5.1):
// verifies immediate activation, empty hook output under $ErrorActionPreference='Stop', stderr
// suppression, idempotent re-sourcing (no prompt recursion), $LASTEXITCODE preservation, and
// single-quoted paths.
func TestActivatePowerShellExec(t *testing.T) {
	type psHost struct {
		name  string
		shell string
		bin   string
	}
	var hosts []psHost
	if p, err := exec.LookPath("pwsh"); err == nil {
		hosts = append(hosts, psHost{name: "pwsh", shell: "pwsh", bin: p})
	}
	if p, err := exec.LookPath("powershell"); err == nil {
		hosts = append(hosts, psHost{name: "powershell", shell: "powershell", bin: p})
	}
	if len(hosts) == 0 {
		t.Skip("no PowerShell installed")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pq := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

	for _, host := range hosts {
		t.Run(host.name, func(t *testing.T) {
			probeArgs := []string{"-NoProfile", "-NonInteractive", "-Command", "exit 0"}
			if err := exec.Command(host.bin, probeArgs...).Run(); err != nil {
				t.Skipf("%s cannot start: %v", host.bin, err)
			}

			// Put both JK_HOME and the fake hook helper under a path with a single quote.
			base := filepath.Join(t.TempDir(), "O'Brien")
			if err := os.MkdirAll(filepath.Join(base, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			fakeHook := filepath.Join(base, "fake-jk.ps1")
			fakeBody := `param([Parameter(ValueFromRemainingArguments=$true)]$Rest)
switch ($Env:JK_TEST_MODE) {
    'set' {
        [Console]::Error.WriteLine('harmless stderr line')
        '$Env:JK_TEST_VAR = ''from-hook'''
    }
    'empty' {
        [Console]::Error.WriteLine('stderr on empty')
    }
    'clear' {
        'Remove-Item -ErrorAction SilentlyContinue -Path Env:/JK_TEST_VAR'
    }
}
`
			if err := os.WriteFile(fakeHook, []byte(fakeBody), 0o644); err != nil {
				t.Fatal(err)
			}

			h := newHarness(t, nil)
			h.c.homeDir = base
			if code := h.run("activate", host.shell); code != 0 {
				t.Fatalf("activate %s exit %d: %s", host.shell, code, h.err.String())
			}
			// Point the generated hook at fakeHook instead of the test binary.
			actScript := strings.ReplaceAll(h.out.String(), pq(exe), pq(fakeHook))
			actFile := filepath.Join(base, "activate.ps1")
			if err := os.WriteFile(actFile, []byte(actScript), 0o644); err != nil {
				t.Fatal(err)
			}

			failCmd := "sh -c 'exit 42'"
			if runtime.GOOS == "windows" {
				failCmd = "cmd.exe /c 'exit 42'"
			}
			sep := string(os.PathListSeparator)
			driver := `$ErrorActionPreference = 'Stop'
function global:prompt { 'ORIG> ' }
$Env:JK_TEST_MODE = 'set'
Get-Content -Raw -LiteralPath ` + pq(actFile) + ` | Invoke-Expression
"after_activate=$Env:JK_TEST_VAR"
$binDir = ` + pq(filepath.Join(base, "bin")) + `
"bin_count=$((($Env:PATH -split ` + pq(sep) + `) | Where-Object { $_ -eq $binDir }).Count)"

# Empty hook-env output on unchanged prompt must not fail under ErrorActionPreference=Stop.
$Env:JK_TEST_MODE = 'empty'
$p1 = prompt
"prompt1=$p1"

# Re-evaluating the activation script must not wrap prompt recursively or duplicate PATH.
Get-Content -Raw -LiteralPath ` + pq(actFile) + ` | Invoke-Expression
$p2 = prompt
"prompt2=$p2"
"bin_count2=$((($Env:PATH -split ` + pq(sep) + `) | Where-Object { $_ -eq $binDir }).Count)"

# $LASTEXITCODE must survive the prompt hook.
` + failCmd + `
$p3 = prompt
"exitcode=$LASTEXITCODE"

# Clearing removes the variable cleanly.
$Env:JK_TEST_MODE = 'clear'
$null = prompt
"after_clear=$(if ($Env:JK_TEST_VAR) { $Env:JK_TEST_VAR } else { 'none' })"
`
			psArgs := []string{"-NoProfile", "-NonInteractive"}
			if runtime.GOOS == "windows" {
				psArgs = append(psArgs, "-ExecutionPolicy", "Bypass")
			}
			psArgs = append(psArgs, "-Command", driver)
			cmd := exec.Command(host.bin, psArgs...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s failed: %v\noutput:\n%s\nactivation script:\n%s", host.name, err, out, actScript)
			}
			got := strings.ReplaceAll(string(out), "\r\n", "\n")
			for _, want := range []string{
				"after_activate=from-hook",
				"bin_count=1",
				"prompt1=ORIG> ",
				"prompt2=ORIG> ",
				"bin_count2=1",
				"exitcode=42",
				"after_clear=none",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("%s: missing %q in output:\n%s", host.name, want, got)
				}
			}
		})
	}
}
