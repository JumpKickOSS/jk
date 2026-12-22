package release

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestParseLatest(t *testing.T) {
	if l, err := ParseLatest([]byte("version 1.2.3\nissued 1767225600\n")); err != nil || l.Version != "1.2.3" || l.Issued.Unix() != 1767225600 {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []string{"version 1.2.3\nissued 1\nextra\n", "version 1.2\nissued 1\n", "version 1.2.3\r\nissued 1\n", "version 1.2.3\nissued x\n", "version ../1\nissued 1\n"} {
		if _, err := ParseLatest([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseSums(t *testing.T) {
	h := strings.Repeat("ab", 32)
	if m, err := ParseSums([]byte(h + "  jk-1.0.0-linux-amd64.tar.gz\n")); err != nil || m["jk-1.0.0-linux-amd64.tar.gz"] != h {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range []string{h + "  a\n" + h + "  a\n", h + " a\n", h + "  ../a\n", h + "  a"} {
		if _, err := ParseSums([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ks, err := ParseKeys(base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("version 1.0.0\nissued 1\n")
	sig := Sign(priv, data)
	if err := ks.Verify(data, sig); err != nil {
		t.Fatal(err)
	}
	// The armor's line endings are not part of the signature.
	if err := ks.Verify(data, []byte(strings.ReplaceAll(string(sig), "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		name string
		data []byte
		sig  []byte
		want string
	}{
		{"other bytes", []byte("version 9.9.9\nissued 1\n"), sig, "matches no trusted"},
		{"raw ed25519", data, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)) + "\n"), "not an SSH signature"},
		{"other namespace", data, signSSH(priv, "file", data), "matches no trusted"},
		{"cut short", data, sig[:len(sig)/2], "not an SSH signature"},
	} {
		err := ks.Verify(bad.data, bad.sig)
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: %v", bad.name, err)
		}
	}
	if err := (Keys{}).Verify(data, sig); err == nil || !strings.Contains(err.Error(), "no release key") {
		t.Fatalf("no keys: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := (Keys{other}).Verify(data, sig); err == nil {
		t.Fatal("another key verified")
	}
}

// TestSignMatchesOpenSSH checks both directions against the ssh-keygen the installers use.
func TestSignMatchesOpenSSH(t *testing.T) {
	ssh := sshKeygen(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte("version 1.0.0\nissued 1\n")
	dir := t.TempDir()
	msg := filepath.Join(dir, "msg")
	if err := os.WriteFile(msg, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sig := filepath.Join(dir, "msg.sig")
	if err := os.WriteFile(sig, Sign(priv, data), 0o644); err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(dir, "allowed")
	line := "release@jumpkick.build namespaces=\"" + sigNamespace + "\" " + openSSHPublic(pub) + "\n"
	if err := os.WriteFile(allowed, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ssh, "-Y", "verify", "-f", allowed, "-I", "release@jumpkick.build", "-n", sigNamespace, "-s", sig)
	// The message as a file, not a pipe: the Windows OpenSSH Client's ssh-keygen -Y verify never
	// returns on a piped stdin (install.ps1 hands it the file through cmd.exe's < for the same reason).
	in, err := os.Open(msg)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	cmd.Stdin = in
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen rejected a signature Sign wrote: %v\n%s", err, out)
	}

	// A second file: ssh-keygen -Y sign will not overwrite an existing .sig, and still exits 0.
	msg2 := filepath.Join(dir, "msg2")
	if err := os.WriteFile(msg2, data, 0o644); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "key")
	if out, err := exec.Command(ssh, "-t", "ed25519", "-f", key, "-N", "", "-q", "-C", "").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -t: %v\n%s", err, out)
	}
	if out, err := exec.Command(ssh, "-Y", "sign", "-f", key, "-n", sigNamespace, msg2).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -Y sign: %v\n%s", err, out)
	}
	theirPub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	theirKey, err := parseOpenSSHPublic(string(theirPub))
	if err != nil {
		t.Fatal(err)
	}
	theirSig, err := os.ReadFile(msg2 + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	if err := (Keys{theirKey}).Verify(data, theirSig); err != nil {
		t.Fatalf("a signature ssh-keygen wrote: %v", err)
	}
	// The same signature must not verify over one changed byte.
	changed := append([]byte{}, data...)
	changed[0] ^= 1
	if err := (Keys{theirKey}).Verify(changed, theirSig); err == nil {
		t.Fatal("a changed message verified")
	}
}

func parseOpenSSHPublic(line string) (ed25519.PublicKey, error) {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != sshEd25519 {
		return nil, errNotSSH
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return nil, err
	}
	return parseEd25519Key(blob)
}

func sshKeygen(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("ssh-keygen"); err == nil {
		return p
	}
	if _, err := os.Stat("/usr/bin/ssh-keygen"); err == nil {
		return "/usr/bin/ssh-keygen"
	}
	t.Fatal("ssh-keygen is not installed")
	return ""
}

func TestUnpackRefusesEscapes(t *testing.T) {
	for _, archive := range []string{"x.tar.gz", "x.zip"} {
		for _, name := range []string{"../evil", "/abs", "a/../../b", "..", "a/..", "C:evil", `a\..\..\b`} {
			data, err := pack(archive, []Entry{{Path: name, Data: []byte("x"), Mode: 0o644}})
			if err != nil {
				t.Fatal(err)
			}
			if err := unpack(data, archive, t.TempDir()); err == nil {
				t.Errorf("%s: %s unpacked", archive, name)
			}
		}
	}
}

// A release archive unpacks to at most maxUnpacked bytes, all entries together.
func TestUnpackIsBounded(t *testing.T) {
	old := maxUnpacked
	defer func() { maxUnpacked = old }()
	maxUnpacked = 1000
	for _, archive := range []string{"x.tar.gz", "x.zip"} {
		data, err := pack(archive, []Entry{{Path: "a", Data: make([]byte, 600), Mode: 0o644}, {Path: "b", Data: make([]byte, 600), Mode: 0o644}})
		if err != nil {
			t.Fatal(err)
		}
		if err := unpack(data, archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), "more than") {
			t.Errorf("%s: an archive past the bound: %v", archive, err)
		}
		data, _ = pack(archive, []Entry{{Path: "a", Data: make([]byte, 600), Mode: 0o644}})
		if err := unpack(data, archive, t.TempDir()); err != nil {
			t.Errorf("%s: an archive within the bound: %v", archive, err)
		}
	}
}

// UnpackFile unpacks an archive on disk by its name's kind, executables kept executable, and
// refuses an entry that escapes as unpack does.
func TestUnpackFile(t *testing.T) {
	for _, tt := range []struct {
		archive, entry, err string
	}{
		{"jk-1.0.0-linux-amd64.tar.gz", "bin/jk", ""},
		{"jk-1.0.0-windows-amd64.zip", "bin/jk.exe", ""},
		{"jk-1.0.0-linux-amd64.tar.gz", "../evil", "escapes"},
		{"jk-1.0.0-windows-amd64.zip", "C:evil", "escapes"},
	} {
		data, err := pack(tt.archive, []Entry{{Path: tt.entry, Data: []byte("x"), Mode: 0o755}})
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), tt.archive)
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "out")
		err = UnpackFile(file, dir)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("%s %s: %v, want %q", tt.archive, tt.entry, err, tt.err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tt.archive, err)
		}
		fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(tt.entry)))
		if err != nil {
			t.Fatalf("%s: %v", tt.archive, err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0 {
			t.Errorf("%s: %s unpacked %v, not executable", tt.archive, tt.entry, fi.Mode())
		}
	}
	if err := UnpackFile(filepath.Join(t.TempDir(), "missing.tar.gz"), t.TempDir()); err == nil {
		t.Error("a missing archive unpacked")
	}
}

func TestBuiltinKeysAreTrusted(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k := base64.StdEncoding.EncodeToString(pub)
	old := BuiltinKeys
	defer func() { BuiltinKeys = old }()
	BuiltinKeys = k
	ks, err := TrustedKeys(t.TempDir(), func(string) string { return "" })
	if err != nil || len(ks) != 1 || !ks[0].Equal(pub) {
		t.Fatalf("TrustedKeys with a built-in key: %v %v", ks, err)
	}
	BuiltinKeys = "not a key"
	if _, err := TrustedKeys(t.TempDir(), func(string) string { return "" }); err == nil {
		t.Error("a bad built-in key was accepted")
	}
}

// A release archive's download reports its steps: the first names the URL and the size the
// server gives, the last has every byte.
func TestDownloadProgress(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 3<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	var steps []Step
	c := Config{Base: srv.URL, Progress: func(s Step) { steps = append(steps, s) }}
	c.fill()
	got, err := c.download(context.Background(), "1.0.0/jk.tar.gz", 1<<30)
	if err != nil || len(got) != len(body) {
		t.Fatalf("download: %d bytes, %v", len(got), err)
	}
	if len(steps) < 2 || steps[0].From != srv.URL+"/1.0.0/jk.tar.gz" || steps[0].Total != int64(len(body)) || steps[0].Phase != "download" {
		t.Fatalf("steps %+v", steps)
	}
	if last := steps[len(steps)-1]; last.Done != int64(len(body)) {
		t.Errorf("last step %+v", last)
	}
}

// [release] in the home's config.toml is TOML: a key list over several lines, comments, either
// quoting; anything else in the file is not the update's. No file is the defaults; one that is
// there and does not read is an error, never the default site. The site needs no good key, nor the
// keys a good site.
func TestHomeRelease(t *testing.T) {
	k1 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	k2 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	built, err := ParseKeys(BuiltinKeys)
	if err != nil {
		t.Fatal(err)
	}
	file := func(body string) func(*testing.T, string) {
		return func(t *testing.T, p string) {
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name             string
		config           func(t *testing.T, p string)
		site             string // "" an error
		keys             int    // beside the built-in ones; -1 an error
		siteErr, keysErr string
	}{
		{name: "no file", config: func(*testing.T, string) {}, site: DefaultBase},
		{name: "multi-line keys, comments", config: file("[config]\nauto-update = true\n\n[release]\nsite = \"https://example.test/r\" # a mirror\ntrusted-keys = [\n  \"" + k1 + "\", # one\n  '" + k2 + "',\n]\n"), site: "https://example.test/r", keys: 2},
		{name: "another table's keys", config: file("[other]\ntrusted-keys = [\"" + k1 + "\"]\n"), site: DefaultBase},
		{name: "not TOML", config: file("[release\nsite = 1\n"), keys: -1, siteErr: "config.toml", keysErr: "config.toml"},
		{name: "a bad key", config: file("[release]\nsite = \"https://example.test/r\"\ntrusted-keys = [\"nope\"]\n"), site: "https://example.test/r", keys: -1, keysErr: "trusted-keys"},
		{name: "a login in the site", config: file("[release]\nsite = \"https://bob:hunter2@example.test/r\"\ntrusted-keys = [\"" + k1 + "\"]\n"), keys: 1, siteErr: "[release] site: the release site's URL carries a login"},
		{name: "a directory", config: func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}, keys: -1, siteErr: "config.toml", keysErr: "config.toml"},
		{name: "no permission", config: unreadable, keys: -1, siteErr: "config.toml", keysErr: "config.toml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			tc.config(t, filepath.Join(home, "config.toml"))
			site, err := HomeSite(home)
			if site != tc.site || !errSays(err, tc.siteErr) {
				t.Errorf("site %q, %v", site, err)
			}
			ks, kerr := HomeKeys(home)
			if (kerr == nil && len(ks) != tc.keys+len(built)) || (kerr != nil) != (tc.keys < 0) || !errSays(kerr, tc.keysErr) {
				t.Errorf("%d keys, %v", len(ks), kerr)
			}
			if _, _, both := HomeRelease(home); (both == nil) != (err == nil && kerr == nil) {
				t.Errorf("HomeRelease: %v, want an error when either has one (%v, %v)", both, err, kerr)
			}
		})
	}
}

// errSays reports whether err is nil exactly when want is "", and else says want.
func errSays(err error, want string) bool {
	if err == nil || want == "" {
		return err == nil && want == ""
	}
	return strings.Contains(err.Error(), want)
}

// unreadable writes a config.toml its owner cannot read, skipping where a mode does not stop a read.
func unreadable(t *testing.T, p string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a file's mode does not stop this user's read")
	}
	if err := os.WriteFile(p, []byte("[release]\nsite = \"https://example.test/r\"\n"), 0o000); err != nil {
		t.Fatal(err)
	}
}

// A site is an http or https URL without a login, and a refusal never repeats what it was given.
// A fetch asks nothing of any other.
func TestCheckSite(t *testing.T) {
	for _, ok := range []string{DefaultBase, "http://127.0.0.1:8080", "https://mirror.example/a/b/"} {
		if err := CheckSite(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"https://bob:hunter2@mirror.example/r", "https://hunter2@mirror.example/r", "bob:hunter2@mirror.example/r",
		"https://bob:hunter2%zz@mirror.example/r", "file:///srv/hunter2", "hunter2.example/r", ""} {
		if err := CheckSite(bad); err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "bob") {
			t.Errorf("%q: %v", bad, err)
		}
		if bad == "" {
			continue // Config's default site
		}
		if _, err := Resolve(context.Background(), Config{Base: bad, Keys: Keys{make([]byte, 32)}}); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("Resolve from %q: %v", bad, err)
		}
	}
}
