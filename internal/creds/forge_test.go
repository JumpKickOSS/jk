package creds

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestForgeResolveOrder(t *testing.T) {
	dir := privateDir(t)
	gh, _ := ForgeByID("GitHub")
	cli := ""
	s := ForgeStore{Dir: dir, CLIToken: func(argv []string) string {
		if !slices.Equal(argv, []string{"gh", "auth", "token"}) {
			t.Errorf("cli %v", argv)
		}
		return cli
	}}
	if _, ok, err := s.Resolve(gh, "github.com"); ok || err != nil {
		t.Fatalf("nothing configured: %v %v", ok, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path("github.com"), []byte("stored-made-up\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		set, val, source, token string
	}{
		{"", "", SourceStore, "stored-made-up"},
		{"cli", "cli-made-up", SourceNativeCLI, "cli-made-up"},
		{"GITHUB_TOKEN", "gh2-made-up", SourceNativeEnv, "gh2-made-up"},
		{"GH_TOKEN", "gh1-made-up", SourceNativeEnv, "gh1-made-up"},
		{"JK_GITHUB_TOKEN", "jk-made-up", SourceJkEnv, "jk-made-up"},
	}
	for _, st := range steps {
		switch st.set {
		case "":
		case "cli":
			cli = st.val
		default:
			s.Env = append(s.Env, st.set+"="+st.val)
		}
		tok, ok, err := s.Resolve(gh, "github.com")
		if !ok || err != nil || tok.Source != st.source || tok.Token() != st.token {
			t.Errorf("after %s: %v %v %v %q", st.set, tok, ok, err, tok.Token())
		}
		if strings.Contains(tok.String(), st.token) {
			t.Errorf("String leaks the token: %s", tok)
		}
	}
	// The forge CLI answers for its public host only.
	s.Env = nil
	if _, ok, _ := s.Resolve(gh, "ghe.corp.example"); ok {
		t.Error("gh's token was used for another host")
	}
}

func TestForgeStoreFiles(t *testing.T) {
	s := ForgeStore{Dir: privateDir(t), CLIToken: func([]string) string { return "" }}
	gitea, _ := ForgeByID("gitea")
	if _, err := ForgeHost(gitea, ""); err == nil {
		t.Error("gitea needs a host")
	}
	h, err := ForgeHost(gitea, "https://Codeberg.org/some/repo")
	if err != nil || h != "codeberg.org" {
		t.Fatalf("host %q %v", h, err)
	}
	if got := filepath.Base(s.Path("git.corp.example:8443")); got != "git.corp.example_8443" {
		t.Errorf("file name %s", got)
	}
	if err := os.WriteFile(s.Path(h), []byte("keychain secret-service jk/forge/codeberg.org\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Resolve(gitea, h); err == nil || !strings.Contains(err.Error(), "keychain") {
		t.Errorf("keychain record: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(s.Path(h), []byte("tok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(s.Path(h), 0o644)
		if _, _, err := s.Read(h); err == nil {
			t.Error("a world-readable login was read")
		}
	}
	if hosts, _ := s.Hosts(); !slices.Equal(hosts, []string{"codeberg.org"}) {
		t.Errorf("hosts %v", hosts)
	}
	if ok, err := s.Clear(h); !ok || err != nil {
		t.Errorf("clear: %v %v", ok, err)
	}
	if ok, _ := s.Clear(h); ok {
		t.Error("cleared twice")
	}
	if _, err := ForgeByID("sourcehut"); err == nil {
		t.Error("unknown forge accepted")
	}
}

// The forge's CLI is found on the caller's PATH and runs with the caller's environment; the
// process's own PATH is never searched, and JK_FORGE_CLI=0 in the caller's environment keeps it
// from running at all. Each stub records its run.
func TestForgeCLIFromTheCallersEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stubs are shell scripts")
	}
	gh, _ := ForgeByID("github")
	stub := func(token string) (dir, ran string) {
		dir, ran = t.TempDir(), filepath.Join(t.TempDir(), "ran")
		script := "#!/bin/sh\necho \"$*:$FORGE_STUB_MARK\" >> '" + ran + "'\necho " + token + "\n"
		if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir, ran
	}
	procDir, procRan := stub("process-made-up")
	t.Setenv("PATH", procDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(ForgeCLIEnv, "")
	callerDir, callerRan := stub("caller-made-up")
	for _, c := range []struct {
		name, want string
		env        []string
	}{
		{"no PATH", "", nil},
		{"the caller's PATH", "caller-made-up", []string{"PATH=" + callerDir, "FORGE_STUB_MARK=caller"}},
		{"turned off", "", []string{"PATH=" + callerDir, ForgeCLIEnv + "=0"}},
	} {
		_ = os.Remove(callerRan)
		s := ForgeStore{Dir: privateDir(t), Env: c.env}
		tok, ok, err := s.Resolve(gh, "github.com")
		if err != nil || ok != (c.want != "") || tok.Token() != c.want {
			t.Errorf("%s: %v %v %v", c.name, tok, ok, err)
		}
		b, _ := os.ReadFile(callerRan)
		if want := map[bool]string{true: "auth token:caller\n", false: ""}[c.want != ""]; string(b) != want {
			t.Errorf("%s: the caller's gh recorded %q, want %q", c.name, b, want)
		}
	}
	if b, err := os.ReadFile(procRan); err == nil {
		t.Errorf("the gh on the process's PATH ran: %q", b)
	}
}

// A forge CLI that hangs is killed at its limit, and one that leaves a child holding its output
// still answers: neither keeps the caller, or anything of its own, waiting.
func TestForgeCLIThatHangs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stubs are shell scripts")
	}
	defer func(w, d time.Duration) { forgeCLIWait, forgeCLIDrain = w, d }(forgeCLIWait, forgeCLIDrain)
	forgeCLIWait, forgeCLIDrain = 300*time.Millisecond, 50*time.Millisecond
	dir := t.TempDir()
	pid := filepath.Join(dir, "pid")
	for _, c := range []struct{ name, script, want string }{
		{"it hangs", "echo $$ > '" + pid + "'\nexec sleep 30", ""},
		{"its child holds the output", "sleep 5 &\necho $! > '" + pid + "'\necho made-up", "made-up"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+c.script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		before, start := runtime.NumGoroutine(), time.Now()
		got := ForgeStore{Env: []string{"PATH=" + dir + ":/usr/bin:/bin"}}.runTokenCLI([]string{"gh", "auth", "token"})
		if took := time.Since(start); got != c.want || took > 4*time.Second {
			t.Errorf("%s: %q after %s", c.name, got, took)
		}
		for until := time.Now().Add(2 * time.Second); runtime.NumGoroutine() > before; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(until) {
				t.Errorf("%s: %d goroutines, %d before", c.name, runtime.NumGoroutine(), before)
				break
			}
		}
		b, _ := os.ReadFile(pid)
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		p, _ := os.FindProcess(n)
		if c.want != "" {
			_ = p.Kill()
		} else if p.Signal(syscall.Signal(0)) == nil {
			t.Errorf("%s: it still runs", c.name)
		}
	}
}
