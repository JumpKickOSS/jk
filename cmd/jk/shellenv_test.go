package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/transport"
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

func TestHookLinesFish(t *testing.T) {
	syn, ok := syntaxFor("fish")
	if !ok {
		t.Fatal("syntaxFor(fish) = false")
	}
	env := map[string]string{"PATH": "/usr/bin:/bin", "JAVA_HOME": "/old/jdk"}
	want := &protocol.ToolchainEnv{
		Path:  []string{`/opt/O'Brien\jdk/bin`},
		Set:   map[string]string{"JAVA_HOME": `/opt/O'Brien\jdk`},
		Unset: []string{"JDK_JAVA_OPTIONS"},
	}
	got := strings.Join(hookLines(syn, envDiff{}, want, "k1", func(k string) string { return env[k] }), "\n")
	for _, sub := range []string{
		`set -gx JAVA_HOME '/opt/O\'Brien\\jdk'`,
		`set -eg JDK_JAVA_OPTIONS`,
		`set -gx PATH '/opt/O\'Brien\\jdk/bin' '/usr/bin' '/bin'`,
	} {
		if !strings.Contains(got, sub) {
			t.Errorf("missing %q in:\n%s", sub, got)
		}
	}
	// Leaving when PATH would otherwise be empty must not emit `set -gx PATH ''` (which adds `.`).
	cleared := strings.Join(hookLines(syn, envDiff{Path: []string{"/jdk/bin"}, Key: "k1"}, nil, "", func(k string) string {
		if k == "PATH" {
			return "/jdk/bin"
		}
		return ""
	}), "\n")
	if !strings.Contains(cleared, "set -gx PATH\n") || strings.Contains(cleared, "set -gx PATH ''") {
		t.Errorf("empty fish PATH:\n%s", cleared)
	}
	if !strings.Contains(cleared, "set -eg "+diffVar) {
		t.Errorf("expected global-only erase for %s:\n%s", diffVar, cleared)
	}
}

func TestActivateUnixScripts(t *testing.T) {
	home := filepath.Join(t.TempDir(), "O'Brien $x")
	bin := filepath.Join(home, "bin")
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	fq := func(v string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'" }

	for _, sh := range []string{"bash", "zsh"} {
		t.Run(sh, func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.homeDir = home
			if code := h.run("activate", sh); code != 0 {
				t.Fatalf("activate %s exit %d: %s", sh, code, h.err.String())
			}
			got := h.out.String()
			for _, sub := range []string{
				`case ":${PATH:-}:" in *` + q(":"+bin+":") + `*) ;; *) export PATH=` + q(bin) + `"${PATH:+:$PATH}" ;; esac`,
				`local s=$?`,
				`return $s`,
			} {
				if !strings.Contains(got, sub) {
					t.Errorf("%s: missing %q in:\n%s", sh, sub, got)
				}
			}
		})
	}

	t.Run("bash PROMPT_COMMAND array and scalar", func(t *testing.T) {
		h := newHarness(t, nil)
		if code := h.run("activate", "bash"); code != 0 {
			t.Fatalf("activate bash exit %d: %s", code, h.err.String())
		}
		got := h.out.String()
		for _, sub := range []string{
			`declare -p PROMPT_COMMAND`,
			`PROMPT_COMMAND=(_jk_hook`,
			`${PROMPT_COMMAND#;}`,
		} {
			if !strings.Contains(got, sub) {
				t.Errorf("bash: missing %q in:\n%s", sub, got)
			}
		}
	})

	t.Run("fish", func(t *testing.T) {
		h := newHarness(t, nil)
		h.c.homeDir = home
		if code := h.run("activate", "fish"); code != 0 {
			t.Fatalf("activate fish exit %d: %s", code, h.err.String())
		}
		got := h.out.String()
		if !strings.Contains(got, `contains -- `+fq(bin)+` $PATH`) {
			t.Errorf("fish: missing quoted `contains --` in:\n%s", got)
		}
	})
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

// TestActivateUnixExec executes the activation scripts emitted for bash, zsh and fish in every
// installed Unix shell (skipped on Windows, where system32/bash.exe is WSL).
func TestActivateUnixExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell execution test skipped on Windows")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	fq := func(v string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'" }

	t.Run("bash", func(t *testing.T) {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash not installed")
		}
		base := filepath.Join(t.TempDir(), "O'Brien $x")
		if err := os.MkdirAll(filepath.Join(base, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		fake := filepath.Join(base, "fake-jk")
		fakeBody := "#!/bin/sh\n" +
			"case \"${JK_TEST_MODE:-}\" in\n" +
			"  set) echo \"export JK_TEST_VAR='from-hook'\" ;;\n" +
			"  clear) echo \"unset JK_TEST_VAR\" ;;\n" +
			"esac\n"
		if err := os.WriteFile(fake, []byte(fakeBody), 0o755); err != nil {
			t.Fatal(err)
		}
		h := newHarness(t, nil)
		h.c.homeDir = base
		if code := h.run("activate", "bash"); code != 0 {
			t.Fatalf("activate bash exit %d: %s", code, h.err.String())
		}
		act := strings.ReplaceAll(h.out.String(), q(exe), q(fake))
		actFile := filepath.Join(base, "activate.sh")
		if err := os.WriteFile(actFile, []byte(act), 0o644); err != nil {
			t.Fatal(err)
		}
		driver := `set -u
export JK_TEST_MODE=set
# Empty PATH must not gain a trailing colon.
PATH=""
. ` + q(actFile) + `
echo "empty_path=$PATH"
echo "after_activate=$JK_TEST_VAR"

# Leading semicolon in scalar PROMPT_COMMAND must not produce ;;.
PROMPT_COMMAND=";other_cmd"
. ` + q(actFile) + `
echo "scalar_pc=$PROMPT_COMMAND"
# Re-sourcing must not duplicate.
. ` + q(actFile) + `
echo "scalar_pc2=$PROMPT_COMMAND"

# Array PROMPT_COMMAND must prepend without clobbering or duplicating, even with custom IFS.
PROMPT_COMMAND=(first_cmd second_cmd)
IFS=:
. ` + q(actFile) + `
. ` + q(actFile) + `
IFS=$' \t\n'
echo "array_pc=${PROMPT_COMMAND[*]}"

# $? must survive _jk_hook.
export JK_TEST_MODE=empty
(exit 42); _jk_hook; echo "status=$?"

export JK_TEST_MODE=clear
_jk_hook
echo "after_clear=${JK_TEST_VAR:-none}"
`
		out, err := exec.Command(bash, "--noprofile", "--norc", "-c", driver).CombinedOutput()
		if err != nil {
			t.Fatalf("bash failed: %v\noutput:\n%s\nscript:\n%s", err, out, act)
		}
		got := string(out)
		for _, want := range []string{
			"empty_path=" + filepath.Join(base, "bin") + "\n",
			"after_activate=from-hook\n",
			"scalar_pc=_jk_hook;other_cmd\n",
			"scalar_pc2=_jk_hook;other_cmd\n",
			"array_pc=_jk_hook first_cmd second_cmd\n",
			"status=42\n",
			"after_clear=none\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("bash: missing %q in output:\n%s", want, got)
			}
		}
	})

	t.Run("zsh", func(t *testing.T) {
		zsh, err := exec.LookPath("zsh")
		if err != nil {
			t.Skip("zsh not installed")
		}
		base := filepath.Join(t.TempDir(), "O'Brien $x")
		if err := os.MkdirAll(filepath.Join(base, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		fake := filepath.Join(base, "fake-jk")
		fakeBody := "#!/bin/sh\n" +
			"case \"${JK_TEST_MODE:-}\" in\n" +
			"  set) echo \"export JK_TEST_VAR='from-hook'\" ;;\n" +
			"  clear) echo \"unset JK_TEST_VAR\" ;;\n" +
			"esac\n"
		if err := os.WriteFile(fake, []byte(fakeBody), 0o755); err != nil {
			t.Fatal(err)
		}
		h := newHarness(t, nil)
		h.c.homeDir = base
		if code := h.run("activate", "zsh"); code != 0 {
			t.Fatalf("activate zsh exit %d: %s", code, h.err.String())
		}
		act := strings.ReplaceAll(h.out.String(), q(exe), q(fake))
		actFile := filepath.Join(base, "activate.zsh")
		if err := os.WriteFile(actFile, []byte(act), 0o644); err != nil {
			t.Fatal(err)
		}
		driver := `setopt nounset
export JK_TEST_MODE=set
PATH=""
source ` + q(actFile) + `
echo "empty_path=$PATH"
echo "after_activate=$JK_TEST_VAR"
source ` + q(actFile) + `
export JK_TEST_MODE=empty
(exit 42); _jk_hook; echo "status=$?"
export JK_TEST_MODE=clear
_jk_hook
echo "after_clear=${JK_TEST_VAR:-none}"
`
		out, err := exec.Command(zsh, "-f", "-c", driver).CombinedOutput()
		if err != nil {
			t.Fatalf("zsh failed: %v\noutput:\n%s\nscript:\n%s", err, out, act)
		}
		got := string(out)
		for _, want := range []string{
			"empty_path=" + filepath.Join(base, "bin") + "\n",
			"after_activate=from-hook\n",
			"status=42\n",
			"after_clear=none\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("zsh: missing %q in output:\n%s", want, got)
			}
		}
	})

	t.Run("fish", func(t *testing.T) {
		fish, err := exec.LookPath("fish")
		if err != nil {
			t.Skip("fish not installed")
		}
		base := filepath.Join(t.TempDir(), "O'Brien")
		if err := os.MkdirAll(filepath.Join(base, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		fake := filepath.Join(base, "fake-jk")
		fakeBody := "#!/bin/sh\n" +
			"case \"${JK_TEST_MODE:-}\" in\n" +
			"  set) echo \"set -gx JK_TEST_VAR 'from-hook'\" ;;\n" +
			"  clear) echo \"set -eg JK_TEST_VAR\" ;;\n" +
			"esac\n"
		if err := os.WriteFile(fake, []byte(fakeBody), 0o755); err != nil {
			t.Fatal(err)
		}
		h := newHarness(t, nil)
		h.c.homeDir = base
		if code := h.run("activate", "fish"); code != 0 {
			t.Fatalf("activate fish exit %d: %s", code, h.err.String())
		}
		act := strings.ReplaceAll(h.out.String(), fq(exe), fq(fake))
		actFile := filepath.Join(base, "activate.fish")
		if err := os.WriteFile(actFile, []byte(act), 0o644); err != nil {
			t.Fatal(err)
		}
		driver := `set -gx JK_TEST_MODE set
source ` + fq(actFile) + `
echo "after_activate=$JK_TEST_VAR"
set -gx JK_TEST_MODE empty
_jk_hook
source ` + fq(actFile) + `
set -gx JK_TEST_MODE clear
_jk_hook
if set -q JK_TEST_VAR; echo "after_clear=$JK_TEST_VAR"; else; echo "after_clear=none"; end
`
		cmd := exec.Command(fish, "--no-config", "-c", driver)
		cmd.Env = append(os.Environ(), "HOME="+base, "XDG_CONFIG_HOME="+filepath.Join(base, "cfg"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fish failed: %v\noutput:\n%s\nscript:\n%s", err, out, act)
		}
		got := string(out)
		for _, want := range []string{
			"after_activate=from-hook\n",
			"after_clear=none\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("fish: missing %q in output:\n%s", want, got)
			}
		}
	})
}

// A prompt is answered from the workspace's cache without a daemon: what it activates, nothing
// when there is nothing to activate, and nothing when the shell already has it (the hook's own
// values are no hint that the cache was computed for another environment).
func TestHookEnvReadsCacheWithoutDaemon(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	toolHome := filepath.Join(root, "tool")
	toolBin := filepath.Join(toolHome, "bin")
	for _, d := range []string{ws, toolBin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manifest := filepath.Join(ws, "jk.toml")
	if err := os.WriteFile(manifest, []byte("name = \"demo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	active := protocol.ToolchainEnv{Path: []string{toolBin}, Set: map[string]string{"RT_HOME": toolHome}}
	keyOf := func(e protocol.ToolchainEnv) string {
		b, _ := json.Marshal(e)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	applied := envDiff{Prev: map[string]*string{"RT_HOME": nil}, Path: []string{toolBin}, Key: keyOf(active)}.encode()
	for _, tc := range []struct {
		name    string
		env     protocol.ToolchainEnv
		environ []string
		want    string // "" for no output
	}{
		{"activates", active, []string{"PATH=/usr/bin"}, "export RT_HOME='" + toolHome + "'"},
		{"nothing to activate", protocol.ToolchainEnv{}, []string{"PATH=/usr/bin"}, ""},
		{"already active", active, []string{"PATH=" + toolBin + ":/usr/bin", "RT_HOME=" + toolHome, diffVar + "=" + applied}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.getwd = func() (string, error) { return ws, nil }
			h.c.environ = func() []string { return tc.environ }
			realWS := osfile.RealPath(ws)
			sum := sha256.Sum256([]byte(realWS))
			cacheFile := filepath.Join(h.c.homeDir, "activation", hex.EncodeToString(sum[:12])+".json")
			cache := pipeline.ActivationCache{
				Root:    realWS,
				Binary:  pipeline.ExecutableStamp(),
				Stamps:  []pipeline.ActivationStamp{{Path: manifest, Size: fi.Size(), ModUnix: fi.ModTime().UnixNano()}},
				Hints:   map[string]string{"RT_HOME": ""},
				Default: pipeline.ActivationEntry{Env: tc.env, Homes: []string{toolHome}},
			}
			data, err := json.Marshal(cache)
			if err != nil {
				t.Fatal(err)
			}
			if err := transport.WriteOwnerOnly(cacheFile, data); err != nil {
				t.Fatal(err)
			}
			if code := h.run("hook-env", "-s", "bash"); code != 0 {
				t.Fatalf("hook-env exit %d: %s", code, h.err.String())
			}
			if h.d.dials != 0 {
				t.Fatalf("hook-env dialled the daemon (%d dials) despite a fresh cache", h.d.dials)
			}
			out := h.out.String()
			if (tc.want == "") != (out == "") || !strings.Contains(out, tc.want) {
				t.Fatalf("hook-env printed:\n%s\nwant %q", out, tc.want)
			}
		})
	}
}

func TestBaseEnviron(t *testing.T) {
	java := "/old/jdk"
	// PATH's entries are joined as the host joins them, as baseEnviron splits them.
	both := "/jdk/bin" + string(os.PathListSeparator) + "/usr/bin"
	for _, tc := range []struct {
		name    string
		environ []string
		diff    envDiff
		windows bool
		want    []string
	}{
		{"no diff", []string{"A=1", "PATH=/usr/bin"}, envDiff{}, false, []string{"A=1", "PATH=/usr/bin"}},
		{"set by the hook, unset before", []string{"JAVA_HOME=/jdk", "PATH=" + both, diffVar + "=x"},
			envDiff{Prev: map[string]*string{"JAVA_HOME": nil}, Path: []string{"/jdk/bin"}}, false, []string{"PATH=/usr/bin"}},
		{"set by the hook over the shell's", []string{"JAVA_HOME=/jdk", "PATH=" + both},
			envDiff{Prev: map[string]*string{"JAVA_HOME": &java}, Path: []string{"/jdk/bin"}}, false, []string{"PATH=/usr/bin", "JAVA_HOME=/old/jdk"}},
		{"Windows names in any case", []string{"java_home=/jdk", "Path=" + both},
			envDiff{Prev: map[string]*string{"JAVA_HOME": nil}, Path: []string{"/jdk/bin"}}, true, []string{"Path=/usr/bin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := baseEnviron(tc.environ, tc.diff, tc.windows); !slices.Equal(got, tc.want) {
				t.Fatalf("baseEnviron = %q, want %q", got, tc.want)
			}
		})
	}
}
