package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestShellHookRealShells runs the hook jk activate prints in each real shell on the machine, as
// its prompt runs it, on a Go workspace under a path with a quote and a space: entering it puts
// its Go first on PATH and on GOROOT; a project nested in it with nothing to activate takes both
// away; a plain directory of it brings them back; leaving takes them away and gives PATH back; the
// exit status a prompt sees is the last command's. Each bash and zsh run also has a setting a
// user's startup file may have (set -u, an empty PATH, PROMPT_COMMAND as a string or an array).
// No daemon runs and the hook starts none. A shell CI has on its runner is required under CI.
func TestShellHookRealShells(t *testing.T) {
	e := newEnv(t)
	// A Go at a version no machine has, in the private home's ~/sdk, and a project asking for
	// it: a soft request takes the lowest install at or above it, so the choice is known whatever
	// Go runs the test.
	goHome := filepath.Join(e.user, "sdk", "go1.26.99")
	for p, body := range map[string]string{
		"VERSION": "go1.26.99\n", filepath.Join("bin", exe("go")): "",
		filepath.Join("pkg", "tool", runtime.GOOS+"_"+runtime.GOARCH, ".keep"): "",
	} {
		writeFile(t, filepath.Join(goHome, p), body)
	}
	base := filepath.Join(t.TempDir(), "it's a dir")
	mod := filepath.Join(base, "mod")
	writeFile(t, filepath.Join(mod, "jk.toml"), "name = \"g\"\n\n[go]\nversion = \"1.26.99\"\n")
	writeFile(t, filepath.Join(mod, "go.mod"), "module example.com/g\n\ngo 1.27\n")
	writeFile(t, filepath.Join(mod, "inner", "jk.toml"), "name = \"inner\"\n")
	writeFile(t, filepath.Join(mod, "sub", ".keep"), "")
	jk := filepath.Join(bin, exe("jk"))
	// GOROOT empty: the shell's own Go is no hint, and leaving the project unsets it.
	extra := []string{"W=" + mod, "GOROOT="}

	posix := `cd "$W"
echo "in=${GOROOT:-none}"
echo "first=${PATH%%:*}"
false
echo "status=$?"
cd inner
echo "inner=${GOROOT:-none}"
cd ../sub
echo "sub=${GOROOT:-none}"
cd /
echo "out=${GOROOT:-none}"
[ "$PATH" = "$p0" ] && echo "path=back" || echo "path=$PATH"
`
	type run struct {
		shell, name, setup string
		args               []string
	}
	var runs []run
	for _, setup := range []struct{ name, line string }{
		{"set -u, PROMPT_COMMAND a string", `set -u; PROMPT_COMMAND="true"`},
		{"PROMPT_COMMAND an array", `PROMPT_COMMAND=("true" "true")`},
		{"an empty PATH", `PATH=""`},
	} {
		runs = append(runs, run{"bash", setup.name, setup.line, []string{"--norc", "--noprofile", "-i"}})
	}
	for _, setup := range []struct{ name, line string }{
		{"nounset", `setopt nounset`},
		{"an empty PATH", `PATH=""`},
	} {
		runs = append(runs, run{"zsh", setup.name, setup.line, []string{"-f", "-i"}})
	}
	sep := string(os.PathListSeparator)
	ps := `$ErrorActionPreference = 'Stop'
function global:prompt { 'PS> ' }
& '` + strings.ReplaceAll(jk, "'", "''") + `' activate HOOK | Out-String | Invoke-Expression
$p0 = $Env:PATH
Set-Location -LiteralPath $Env:W
$global:LASTEXITCODE = 7
prompt | Out-Null
"in=$(if ($Env:GOROOT) { $Env:GOROOT } else { 'none' })"
"first=$(($Env:PATH -split '` + sep + `')[0])"
"status=$LASTEXITCODE"
& '` + strings.ReplaceAll(jk, "'", "''") + `' activate HOOK | Out-String | Invoke-Expression
prompt | Out-Null
Set-Location inner; prompt | Out-Null
"inner=$(if ($Env:GOROOT) { $Env:GOROOT } else { 'none' })"
Set-Location ../sub; prompt | Out-Null
"sub=$(if ($Env:GOROOT) { $Env:GOROOT } else { 'none' })"
Set-Location ([IO.Path]::GetPathRoot((Get-Location).Path)); prompt | Out-Null; prompt | Out-Null
"out=$(if ($Env:GOROOT) { $Env:GOROOT } else { 'none' })"
if ($Env:PATH -eq $p0) { 'path=back' } else { "path=$Env:PATH" }
`
	for _, host := range []string{"pwsh", "powershell"} {
		runs = append(runs, run{host, "pwsh hook", "pwsh", nil}, run{host, "powershell hook", "powershell", nil})
	}

	// Under CI, the shells its runners have (ci.yml): bash and pwsh everywhere, zsh on macOS,
	// Windows PowerShell on Windows.
	wanted := map[string]bool{"bash": runtime.GOOS != "windows", "pwsh": true,
		"zsh": runtime.GOOS == "darwin", "powershell": runtime.GOOS == "windows"}
	for _, r := range runs {
		t.Run(r.shell+"/"+r.name, func(t *testing.T) {
			path, err := exec.LookPath(r.shell)
			if err != nil || (r.shell == "bash" && runtime.GOOS == "windows") {
				if os.Getenv("CI") != "" && wanted[r.shell] {
					t.Fatalf("CI is set and %s is not on PATH", r.shell)
				}
				t.Skipf("no %s", r.shell)
			}
			var res result
			if r.args == nil {
				vars := extra
				if root := dotnetRoot(path); root != "" {
					vars = append(append([]string{}, extra...), "DOTNET_ROOT="+root, "PATH="+os.Getenv("PATH")+sep+root)
				}
				script := strings.ReplaceAll(ps, "activate HOOK", "activate "+r.setup)
				res = e.run(base, vars, path, "-NoProfile", "-NonInteractive", "-Command", script)
			} else {
				e.stdin = "PS1=''\n" + r.setup + "\n" + `eval "$('` + strings.ReplaceAll(jk, "'", `'\''`) + `' activate ` + r.shell + `)"` +
					"\np0=\"$PATH\"\n" + posix + "exit 0\n"
				res = e.run(base, extra, path, r.args...)
				e.stdin = ""
			}
			got := map[string]string{}
			for _, l := range strings.Split(strings.ReplaceAll(res.stdout, "\r", ""), "\n") {
				if k, v, ok := strings.Cut(l, "="); ok {
					got[k] = v
				}
			}
			status := "1"
			if r.args == nil {
				status = "7"
			}
			want := map[string]string{"in": goHome, "first": filepath.Join(goHome, "bin"), "status": status,
				"inner": "none", "sub": goHome, "out": "none", "path": "back"}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("%s=%q, want %q", k, got[k], v)
				}
			}
			if t.Failed() {
				t.Logf("%s", res)
			}
		})
	}
	if st := e.run(t.TempDir(), nil, jk, "-O", "jsonl", "status"); !strings.Contains(st.stdout, `"running":false`) {
		t.Fatalf("the hook started a daemon: %s", st)
	}
}
