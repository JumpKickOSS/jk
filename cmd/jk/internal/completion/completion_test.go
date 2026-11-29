package completion

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/args"
)

func fixture() args.Completion {
	return args.Completion{
		Program: "jk",
		Globals: []args.CompletionOption{
			{Names: []string{"-v", "--verbose"}, Help: "Say more"},
			{Names: []string{"--color"}, Help: "When to color", TakesValue: true, Label: "when", Choices: []string{"auto", "always", "never"}},
		},
		Commands: []args.CompletionCommand{
			{
				Name: "build", Aliases: []string{"b"}, Help: "Build the project's outputs",
				Options: []args.CompletionOption{
					{Names: []string{"-t", "--target"}, Help: "Which target", TakesValue: true, Label: "name", Choices: []string{"debug", "release"}},
					{Names: []string{"--out"}, Help: "Output directory", TakesValue: true, Complete: args.CompleteDir},
					{Names: []string{"--config"}, Help: "Config file", TakesValue: true, Complete: args.CompleteFile},
					{Names: []string{"--incremental"}, Help: "Reuse earlier work", Negatable: true},
					{Names: []string{"--tag"}, Help: "Add a tag", TakesValue: true, Repeatable: true},
				},
				Params: []args.CompletionParam{{Name: "paths", Variadic: true, Complete: args.CompleteFile}},
			},
			{
				Name: "repo", Help: "Manage repositories",
				Subcommands: []args.CompletionCommand{
					{Name: "add", Aliases: []string{"a"}, Help: "Add one", Params: []args.CompletionParam{{Name: "url"}}},
					{Name: "ls", Help: "List them", Options: []args.CompletionOption{{Names: []string{"--json"}, Help: "As JSON"}}},
				},
			},
			{Name: "run", Help: "Run a program", Passthrough: true},
			{
				Name: "test", Help: "Run tests",
				Params: []args.CompletionParam{{Name: "tier", Choices: []string{"unit", "integration"}}},
			},
		},
	}
}

func TestScriptContent(t *testing.T) {
	tests := []struct {
		shell string
		want  []string
	}{
		{"bash", []string{
			"complete -F _jk jk", "'build'|'b'", "'repo add|1'", "'add'|'a'", "--no-incremental",
			"--target", "choices debug release", "'dir'", "--color", "auto always never", "--verbose",
		}},
		{"zsh", []string{
			"#compdef jk", "_jk_repo_add()", "_jk_repo()", "'build:Build the project'\\''s outputs'", "'b:alias of build'",
			"'(-t --target)'{-t,--target}'[Which target]:name:(debug release)'", "'--no-incremental[Disable --incremental]'",
			"'--out[Output directory]:value:_files -/'", "'*--tag", "(auto always never)", "(unit integration)", "compdef _jk jk",
		}},
		{"fish", []string{
			"complete -c jk -f", "-a 'build' -d 'Build the project\\'s outputs'", "-a 'b' -d 'alias of build'",
			`-n '__jk_at \'repo\''`, `-n '__jk_at \'repo ls\''`, "-s 't' -l 'target' -d 'Which target' -x -a 'debug release'",
			"-l 'no-incremental'", "-l 'color'", "-x -a 'auto always never'", "__fish_complete_directories", "-a 'unit integration'",
		}},
		{"powershell", []string{
			"Register-ArgumentCompleter -Native -CommandName jk", "@{ Name = 'build'; Canon = 'build'", "@{ Name = 'b'; Canon = 'build'",
			"'repo add' = @{", "'--no-incremental'", "Choices = @('debug', 'release')", "Kind = 'dir'", "Passthrough = $true",
			"Choices = @('auto', 'always', 'never')", "Build the project''s outputs",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.shell, func(t *testing.T) {
			got, err := Script(tc.shell, fixture())
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%s script lacks %q\n%s", tc.shell, w, got)
				}
			}
			again, _ := Script(tc.shell, fixture())
			if got != again {
				t.Error("script is not deterministic")
			}
		})
	}
}

func TestEmptyTree(t *testing.T) {
	for _, sh := range Shells {
		if _, err := Script(sh, args.Completion{Program: "jk"}); err != nil {
			t.Errorf("%s: %v", sh, err)
		}
	}
}

func TestUnsupportedShell(t *testing.T) {
	_, err := Script("tcsh", fixture())
	if err == nil || err.Error() != "unsupported shell `tcsh` (supported: bash, zsh, fish, powershell, pwsh)" {
		t.Errorf("err = %v", err)
	}
	if _, err := FileName("tcsh", "jk"); err == nil {
		t.Error("FileName accepted tcsh")
	}
	if _, err := Subdir("tcsh"); err == nil {
		t.Error("Subdir accepted tcsh")
	}
	if got := InstallHint("tcsh", "jk", "x"); got != "" {
		t.Errorf("InstallHint(tcsh) = %q", got)
	}
}

func TestPwshAlias(t *testing.T) {
	a, _ := Script("pwsh", fixture())
	b, _ := Script("powershell", fixture())
	if a != b || a == "" {
		t.Error("pwsh and powershell differ")
	}
}

func TestFileNamesAndHints(t *testing.T) {
	tests := []struct {
		shell, file, dir, hint string
	}{
		{"bash", "jk", "bash", "[ -f \"$D/bash/jk\" ] && . \"$D/bash/jk\"\n"},
		{"zsh", "_jk", "zsh", "fpath=(\"$D/zsh\" $fpath)\n"},
		{"fish", "jk.fish", "fish", "if test -d \"$D/fish\"\n    set -gp fish_complete_path \"$D/fish\"\nend\n"},
		{"powershell", "jk.ps1", "pwsh", "if (Test-Path -LiteralPath \"$D/pwsh/jk.ps1\") { . \"$D/pwsh/jk.ps1\" }\n"},
		{"pwsh", "jk.ps1", "pwsh", "if (Test-Path -LiteralPath \"$D/pwsh/jk.ps1\") { . \"$D/pwsh/jk.ps1\" }\n"},
	}
	for _, tc := range tests {
		t.Run(tc.shell, func(t *testing.T) {
			if f, _ := FileName(tc.shell, "jk"); f != tc.file {
				t.Errorf("FileName = %q", f)
			}
			if d, _ := Subdir(tc.shell); d != tc.dir {
				t.Errorf("Subdir = %q", d)
			}
			if h := InstallHint(tc.shell, "jk", "$D"); h != tc.hint {
				t.Errorf("InstallHint = %q", h)
			}
		})
	}
}

func TestNegated(t *testing.T) {
	tests := []struct {
		o    args.CompletionOption
		want string
	}{
		{args.CompletionOption{Names: []string{"-i", "--incremental"}, Negatable: true}, "--no-incremental"},
		{args.CompletionOption{Names: []string{"--a", "--abc"}, Negatable: true}, "--no-abc"},
		{args.CompletionOption{Names: []string{"-i"}, Negatable: true}, ""},
		{args.CompletionOption{Names: []string{"--x"}}, ""},
	}
	for _, tc := range tests {
		if got := negated(tc.o); got != tc.want {
			t.Errorf("negated(%v) = %q, want %q", tc.o.Names, got, tc.want)
		}
	}
}

func generated(t *testing.T, shell string) string {
	t.Helper()
	s, err := Script(shell, fixture())
	if err != nil {
		t.Fatal(err)
	}
	f, _ := FileName(shell, "jk")
	path := filepath.Join(t.TempDir(), f)
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// pwsh finds the PowerShell host, or skips: a pwsh that cannot start (no .NET runtime) counts as
// absent.
func pwsh(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not installed")
	}
	if err := exec.Command(bin, "-NoProfile", "-NonInteractive", "-Command", "1").Run(); err != nil {
		t.Skipf("pwsh does not start: %v", err)
	}
	return bin
}

func run(t *testing.T, name string, argv ...string) string {
	t.Helper()
	return runEnv(t, name, nil, argv...)
}

func runEnv(t *testing.T, name string, env []string, argv ...string) string {
	t.Helper()
	cmd := exec.Command(name, argv...)
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Dir = t.TempDir()
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %v: %v\n%s%s", name, argv, err, out.String(), errb.String())
	}
	return out.String()
}

func TestSyntax(t *testing.T) {
	tests := []struct {
		shell, bin string
		flags      []string
	}{
		{"bash", "bash", []string{"-n"}},
		{"zsh", "zsh", []string{"-n"}},
		{"fish", "fish", []string{"--no-execute"}},
	}
	for _, tc := range tests {
		t.Run(tc.shell, func(t *testing.T) {
			if !haveShell(tc.bin) {
				t.Skipf("%s not installed", tc.bin)
			}
			run(t, tc.bin, append(tc.flags, generated(t, tc.shell))...)
		})
	}
	t.Run("powershell", func(t *testing.T) {
		bin := pwsh(t)
		path := generated(t, "powershell")
		out := runEnv(t, bin, []string{"JKT_SCRIPT=" + path}, "-NoProfile", "-NonInteractive", "-Command",
			"$e=$null; [void][System.Management.Automation.Language.Parser]::ParseFile($env:JKT_SCRIPT,[ref]$null,[ref]$e); $e.Count")
		if strings.TrimSpace(out) != "0" {
			t.Errorf("pwsh reports parse errors: %s", out)
		}
	})
}

// TestBashBehaviour drives the generated function the way bash's completion machinery does.
func TestBashBehaviour(t *testing.T) {
	if !haveShell("bash") {
		t.Skip("bash not installed")
	}
	script := generated(t, "bash")
	tests := []struct {
		name  string
		words []string // the last is the word under the cursor
		want  []string
		not   []string
	}{
		{"commands and aliases", []string{"jk", ""}, []string{"build", "b", "repo", "run", "test"}, []string{"add", "--target"}},
		{"command prefix", []string{"jk", "re"}, []string{"repo"}, []string{"build", "run"}},
		{"nested subcommands", []string{"jk", "repo", ""}, []string{"add", "a", "ls"}, []string{"build"}},
		{"nested prefix", []string{"jk", "repo", "l"}, []string{"ls"}, []string{"add"}},
		{"command options", []string{"jk", "build", "--"}, []string{"--target", "--out", "--incremental", "--no-incremental", "--verbose", "--color"}, []string{"--json"}},
		{"alias options", []string{"jk", "b", "--ta"}, []string{"--target"}, []string{"--tag-"}},
		{"nested options", []string{"jk", "repo", "ls", "--"}, []string{"--json", "--color"}, []string{"--target"}},
		{"choices", []string{"jk", "build", "--target", ""}, []string{"debug", "release"}, []string{"build"}},
		{"choices prefix", []string{"jk", "b", "-t", "re"}, []string{"release"}, []string{"debug"}},
		{"global choices", []string{"jk", "--color", ""}, []string{"auto", "always", "never"}, nil},
		{"global choices before command", []string{"jk", "-v", "build", "--color", "n"}, []string{"never"}, []string{"auto"}},
		{"equals form", []string{"jk", "build", "--target", "=", "re"}, []string{"release"}, []string{"debug"}},
		{"param choices", []string{"jk", "test", ""}, []string{"unit", "integration"}, nil},
		{"param choices prefix", []string{"jk", "test", "i"}, []string{"integration"}, []string{"unit"}},
		{"free text offers nothing", []string{"jk", "repo", "add", ""}, nil, []string{"add", "ls", "build"}},
		{"option value is not a subcommand", []string{"jk", "--color", "auto", ""}, []string{"build", "repo"}, nil},
		{"after a positional no subcommands", []string{"jk", "test", "unit", ""}, nil, []string{"build"}},
		{"unknown command offers nothing", []string{"jk", "nosuch", ""}, nil, []string{"build"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			argv := append([]string{"-c",
				`source "$1"; COMP_WORDS=("${@:2}"); COMP_CWORD=$((${#COMP_WORDS[@]} - 1)); _jk; printf '%s\n' "${COMPREPLY[@]}"`,
				"_", script}, tc.words...)
			out := run(t, "bash", argv...)
			got := map[string]bool{}
			for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
				if l != "" {
					got[l] = true
				}
			}
			for _, w := range tc.want {
				if !got[w] {
					t.Errorf("missing %q in %v", w, got)
				}
			}
			for _, w := range tc.not {
				if got[w] {
					t.Errorf("unexpected %q in %v", w, got)
				}
			}
			if tc.want == nil && len(got) != 0 {
				t.Errorf("expected no candidates, got %v", got)
			}
		})
	}
}

func TestBashFilesAndDirs(t *testing.T) {
	if !haveShell("bash") {
		t.Skip("bash not installed")
	}
	script := generated(t, "bash")
	work := t.TempDir()
	for _, d := range []string{"outdir", "other"} {
		if err := os.Mkdir(filepath.Join(work, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "outfile.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		words []string
		want  string
	}{
		{"dir option", []string{"jk", "build", "--out", "out"}, "outdir"},
		{"file option", []string{"jk", "build", "--config", "out"}, "outdir outfile.txt"},
		{"file param", []string{"jk", "build", "out"}, "outdir outfile.txt"},
		{"variadic param repeats", []string{"jk", "build", "a.go", "out"}, "outdir outfile.txt"},
		{"passthrough", []string{"jk", "run", "out"}, "outdir outfile.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-c",
				`source "$1"; COMP_WORDS=("${@:2}"); COMP_CWORD=$((${#COMP_WORDS[@]} - 1)); _jk; echo "${COMPREPLY[*]}"`,
				"_", script)
			cmd.Args = append(cmd.Args, tc.words...)
			cmd.Dir = work
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			// compgen lists files in directory order (APFS's is not sorted); bash sorts the menu.
			words := strings.Fields(string(out))
			slices.Sort(words)
			if got := strings.Join(words, " "); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestZshLoads(t *testing.T) {
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("zsh not installed")
	}
	script := generated(t, "zsh")
	home := t.TempDir()
	cmd := exec.Command("zsh", "-f", "-c",
		`autoload -Uz compinit && compinit -u -d "$1/dump" && source "$2" && print -r -- "${_comps[jk]}"; whence -w _jk_repo_add`,
		"_", home, script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "_jk\n") || !strings.Contains(string(out), "_jk_repo_add: function") {
		t.Errorf("zsh did not register the completion:\n%s", out)
	}
}

func TestPowerShellBehaviour(t *testing.T) {
	bin := pwsh(t)
	script := generated(t, "powershell")
	tests := []struct {
		line string
		want []string
		not  []string
	}{
		{"jk ", []string{"build", "b", "repo", "run", "test"}, []string{"add"}},
		{"jk repo ", []string{"add", "a", "ls"}, []string{"build"}},
		{"jk build --", []string{"--target", "--no-incremental", "--verbose"}, []string{"--json"}},
		{"jk build --target ", []string{"debug", "release"}, nil},
		{"jk --color ", []string{"auto", "always", "never"}, nil},
		{"jk test ", []string{"unit", "integration"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.line, func(t *testing.T) {
			out := runEnv(t, bin, []string{"JKT_SCRIPT=" + script, "JKT_LINE=" + tc.line}, "-NoProfile", "-NonInteractive", "-Command",
				`. $env:JKT_SCRIPT; $r = [System.Management.Automation.CommandCompletion]::CompleteInput($env:JKT_LINE, $env:JKT_LINE.Length, $null); $r.CompletionMatches | ForEach-Object { $_.CompletionText }`)
			got := map[string]bool{}
			for _, l := range strings.Fields(out) {
				got[l] = true
			}
			for _, w := range tc.want {
				if !got[w] {
					t.Errorf("missing %q in %v", w, got)
				}
			}
			for _, w := range tc.not {
				if got[w] {
					t.Errorf("unexpected %q", w)
				}
			}
		})
	}
}

// haveShell: bin is on PATH and runs here. On Windows the bash.exe in System32 or WindowsApps is
// WSL's launcher, which runs Linux's bash and cannot open the Windows paths a test hands it;
// Git's bash can.
func haveShell(bin string) bool {
	p, err := exec.LookPath(bin)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" && bin == "bash" {
		out, err := exec.Command(p, "-c", "uname -s").Output()
		if err != nil || strings.HasPrefix(string(out), "Linux") {
			return false
		}
	}
	return true
}
