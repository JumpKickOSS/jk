package creds

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestForgeResolveOrder(t *testing.T) {
	dir := privateDir(t)
	gh, _ := ForgeByID("GitHub")
	env := map[string]string{}
	cli := ""
	s := ForgeStore{Dir: dir, Getenv: func(k string) string { return env[k] }, CLIToken: func(argv []string) string {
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
			env[st.set] = st.val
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
	env = map[string]string{}
	if _, ok, _ := s.Resolve(gh, "ghe.corp.example"); ok {
		t.Error("gh's token was used for another host")
	}
}

func TestForgeStoreFiles(t *testing.T) {
	s := ForgeStore{Dir: privateDir(t), Getenv: func(string) string { return "" }, CLIToken: func([]string) string { return "" }}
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

func TestForgeCLIOff(t *testing.T) {
	gh, _ := ForgeByID("github")
	// No CLIToken: the real gh would run, unless the variable turns it off. It must not run here.
	s := ForgeStore{Dir: privateDir(t), Getenv: func(k string) string {
		if k == ForgeCLIEnv {
			return "0"
		}
		return ""
	}}
	if tok, ok, err := s.Resolve(gh, "github.com"); ok || err != nil {
		t.Fatalf("the forge CLI was asked: %v %v %v", tok, ok, err)
	}
}
