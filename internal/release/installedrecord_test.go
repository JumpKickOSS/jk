package release

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestInstalledRecordSameEverywhere: jk, install.sh and install.ps1 write one INSTALLED record,
// byte for byte, for one unpacked tree. An installer keeps a copy jk fetched only when its own
// record is the same bytes; any difference moves an intact copy aside (from under a daemon reading
// its packs on Unix; a refused Move-Item on Windows). The names expose the orders that differ
// from a byte order: case (B before a), punctuation (- . / _ ~), a hidden file, FORM before bin.
func TestInstalledRecordSameEverywhere(t *testing.T) {
	order := []string{"FORM", "bin/.hidden", "bin/Readme", "bin/jk", "packs/B", "packs/a-b",
		"packs/a.b", "packs/a/b", "packs/a0", "packs/a_b", "packs/z~"}
	dir := t.TempDir()
	// Written in another order than the record's, so no writer can pass by keeping it.
	for i := len(order) - 1; i >= 0; i-- {
		p := filepath.Join(dir, filepath.FromSlash(order[i]))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(order[i]+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const archive, digest = "jk-9.9.9-linux-amd64.tar.gz", "0123abcd"
	if err := WriteInstalled(dir, archive, digest, []byte("sums\n"), []byte("sig\n")); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(dir, installedRecord))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(want), "\n"), "\n")
	if lines[0] != "archive "+archive+" "+digest || len(lines) != len(order)+1 {
		t.Fatalf("jk's record:\n%s", want)
	}
	for i, l := range lines[1:] {
		if _, p, _ := strings.Cut(l, "  "); p != order[i] {
			t.Fatalf("jk's record, line %d names %q, want %q:\n%s", i+2, p, order[i], want)
		}
	}
	root := filepath.Join("..", "..")
	// A locale whose collation is not a byte order: a writer that sorts by it fails here.
	run := func(name string, cmd *exec.Cmd, env ...string) {
		t.Helper()
		cmd.Env = append(append(os.Environ(), "LC_ALL=en_US.UTF-8", "LANG=en_US.UTF-8"), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		got, err := os.ReadFile(filepath.Join(dir, "INSTALLED."+name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s's record differs from jk's:\n%s\njk's:\n%s", name, got, want)
		}
	}
	ran := 0
	if sh, err := exec.LookPath("sh"); err == nil && runtime.GOOS != "windows" {
		fn := scriptFunc(t, filepath.Join(root, "install.sh"), "installed_record() {")
		script := `if command -v sha256sum >/dev/null 2>&1; then sha256() { sha256sum "$1" | cut -d' ' -f1; }; ` +
			`else sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }; fi` + "\n" + fn + "\n" +
			`installed_record "$1" "$2" "$3" >"$1/INSTALLED.sh"` + "\n"
		run("sh", exec.Command(sh, "-c", script, "sh", dir, archive, digest))
		ran++
	}
	for _, ps := range []string{"pwsh", "powershell"} {
		exe, err := exec.LookPath(ps)
		if err != nil {
			continue
		}
		fn := scriptFunc(t, filepath.Join(root, "install.ps1"), "function Write-InstalledRecord(")
		file := filepath.Join(t.TempDir(), "record.ps1")
		script := "$ErrorActionPreference = 'Stop'\n" + fn + "\n" +
			"Write-InstalledRecord $args[0] $args[1] $args[2]\n" +
			"Move-Item -Force (Join-Path $args[0] 'INSTALLED') (Join-Path $args[0] 'INSTALLED." + ps + "')\n"
		if err := os.WriteFile(file, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		var env []string
		if os.Getenv("DOTNET_ROOT") == "" {
			// A `dotnet tool install` pwsh lives in <dotnet>/tools and needs DOTNET_ROOT=<dotnet>.
			root := filepath.Dir(filepath.Dir(exe))
			if _, err := os.Stat(filepath.Join(root, "dotnet")); err == nil {
				env = append(env, "DOTNET_ROOT="+root)
			}
		}
		env = append(env, "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
		args := []string{"-NoProfile", "-NonInteractive"}
		if runtime.GOOS == "windows" {
			args = append(args, "-ExecutionPolicy", "Bypass")
		}
		// The ps run moved jk's record aside under its own name: put jk's back for the next.
		run(ps, exec.Command(exe, append(args, "-File", file, dir, archive, digest)...), env...)
		if err := os.WriteFile(filepath.Join(dir, installedRecord), want, 0o644); err != nil {
			t.Fatal(err)
		}
		ran++
	}
	if ran == 0 {
		t.Log("no sh and no PowerShell here: only jk's record was checked")
	}
}

// scriptFunc is the function of script file that starts at the line beginning with head and ends
// at the next line that is "}" alone.
func scriptFunc(t *testing.T, file, head string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(s, "\n"+head)
	if i < 0 {
		t.Fatalf("%s has no %q", file, head)
	}
	j := strings.Index(s[i:], "\n}\n")
	if j < 0 {
		t.Fatalf("%s: %q does not end", file, head)
	}
	return s[i+1 : i+j+2]
}
