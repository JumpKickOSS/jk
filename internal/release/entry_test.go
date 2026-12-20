package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// IsEntry: a release's jk with ENTRY at its archive root, under any name a package manager links
// (jk, jkx), but never a version unpacked under a home's versions/ and never a binary without the
// marker (a development or test build).
func TestIsEntry(t *testing.T) {
	root := t.TempDir()
	lay := func(dir string, marker bool, exe string) string {
		t.Helper()
		bin := filepath.Join(root, dir, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(bin, exe)
		if err := os.WriteFile(p, []byte("jk"), 0o755); err != nil {
			t.Fatal(err)
		}
		if marker {
			if err := os.WriteFile(filepath.Join(root, dir, EntryFile), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	markerDir := lay("dirmarker", false, "jk")
	if err := os.Mkdir(filepath.Join(root, "dirmarker", EntryFile), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		exe  string
		want bool
	}{
		{"marker beside bin", lay("libexec", true, "jk"), true},
		{"jkx", lay("jkx", true, "jkx"), true},
		{"jk.exe", lay("exe", true, "jk.exe"), true},
		{"no marker", lay("nomarker", false, "jk"), false},
		{"a marker that is a directory", markerDir, false},
		{"another program", lay("other", true, "javac"), false},
		{"not in a bin", func() string { p := filepath.Join(root, "libexec", "jk"); _ = os.WriteFile(p, nil, 0o755); return p }(), false},
		{"a version under a home", lay(filepath.Join("home", "versions", "1.2.3"), true, "jk"), false},
		{"a versions directory that names no version", lay(filepath.Join("home", "versions", "latest"), true, "jk"), true},
	} {
		if got := IsEntry(tc.exe); got != tc.want {
			t.Errorf("%s: IsEntry(%s) = %v, want %v", tc.name, tc.exe, got, tc.want)
		}
	}
}

// EntryHome: JK_HOME when absolute (a relative one is refused), else .jk in the user's home
// directory; none: "" (the entry point runs as itself).
func TestEntryHome(t *testing.T) {
	user := t.TempDir()
	homeVar := "HOME"
	if runtime.GOOS == "windows" {
		homeVar = "USERPROFILE"
	}
	for _, tc := range []struct {
		name    string
		env     map[string]string
		want    string
		wantErr string
	}{
		{"JK_HOME", map[string]string{"JK_HOME": filepath.Join(user, "h")}, filepath.Join(user, "h"), ""},
		{"JK_HOME relative", map[string]string{"JK_HOME": "rel", homeVar: user}, "", "not an absolute path"},
		{"JK_HOME dot", map[string]string{"JK_HOME": ".jk"}, "", "not an absolute path"},
		{"JK_HOME empty", map[string]string{"JK_HOME": "", homeVar: user}, filepath.Join(user, ".jk"), ""},
		{"the user's home", map[string]string{homeVar: user}, filepath.Join(user, ".jk"), ""},
		{"a relative user's home", map[string]string{homeVar: "u"}, "", ""},
		{"neither", nil, "", ""},
	} {
		got, err := EntryHome(func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok })
		if got != tc.want || (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: EntryHome = %q, %v; want %q, %q", tc.name, got, err, tc.want, tc.wantErr)
		}
	}
}

// layHome makes an installed-looking home: versions/current naming v, bin/jk a file.
func layHome(t *testing.T, home, v string) string {
	t.Helper()
	for _, d := range []string{"bin", "versions"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if v != "" {
		if err := os.WriteFile(filepath.Join(home, "versions", "current"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(home, "bin", exeName("jk"))
	if err := os.WriteFile(exe, []byte("jk "+v), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

// Runnable: the home's bin/jk when installed and every check passes; "" when not installed; an
// error naming the path for each refusal.
func TestRunnable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lay     func(t *testing.T, home string) (named string)
		want    string // "exe": the home's bin/jk; "": not installed
		wantErr string
	}{
		{"no home", func(t *testing.T, home string) string { return filepath.Join(home, "absent") }, "", ""},
		{"an empty home", func(t *testing.T, home string) string { return home }, "", ""},
		{"installed", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, "exe", ""},
		{"nothing current", func(t *testing.T, home string) string { layHome(t, home, ""); return home }, "", ""},
		{"bin/jk missing but current set", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			_ = os.Remove(filepath.Join(home, "bin", exeName("jk")))
			return home
		}, "", ""},
		{"current names no version", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			_ = os.WriteFile(filepath.Join(home, "versions", "current"), []byte("../x\n"), 0o644)
			return home
		}, "", ""},
		{"bin/jk an entry point itself", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			_ = os.WriteFile(filepath.Join(home, EntryFile), nil, 0o644)
			return home
		}, "", "is itself a package manager's jk"},
		{"a relative home", func(t *testing.T, home string) string { return "rel" }, "", "not an absolute path"},
		{"bin/jk a directory", func(t *testing.T, home string) string {
			exe := layHome(t, home, "1.0.0")
			_ = os.Remove(exe)
			_ = os.Mkdir(exe, 0o755)
			return home
		}, "", "is not a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			named := tc.lay(t, home)
			got, err := Runnable(named)
			switch {
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != "" {
					t.Fatalf("Runnable = %q, %v; want an error with %q", got, err, tc.wantErr)
				}
			case err != nil:
				t.Fatalf("Runnable: %v", err)
			case tc.want == "exe":
				real, _ := RealHome(home)
				if got != filepath.Join(real, "bin", exeName("jk")) {
					t.Fatalf("Runnable = %q", got)
				}
			case got != "":
				t.Fatalf("Runnable = %q, want not installed", got)
			}
		})
	}
}

// fakeEntrySite serves versions on an httptest site, counting requests.
func fakeEntrySite(t *testing.T, priv ed25519.PrivateKey, versions ...string) (string, *atomic.Int64) {
	t.Helper()
	site := fakeRelease(t, priv, versions...)
	var n atomic.Int64
	fsrv := http.FileServer(http.Dir(site))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		fsrv.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

// files lists every path under dir, slash-separated and relative, directories with a trailing /.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		out = append(out, rel)
		return nil
	})
	return out
}

// InstallFiles writes only versions/<v> and versions/latest-issued (RecordCheck: last-check), never
// bin, packs or a pointer; it refuses a LATEST below the entry point's version, a replayed LATEST
// and a release signed by a key the home does not trust, writing no version then.
func TestInstallFiles(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	base, _ := fakeEntrySite(t, priv, "1.0.0", "1.1.0")
	ctx := context.Background()

	home := filepath.Join(t.TempDir(), "home")
	tg, err := PrepareInstall(home)
	if err != nil {
		t.Fatal(err)
	}
	v, err := InstallFiles(ctx, Config{Base: base, Keys: Keys{pub}, Installed: "1.0.0"}, tg)
	if err != nil || v != "1.1.0" {
		t.Fatalf("InstallFiles = %q, %v", v, err)
	}
	tg.RecordCheck(time.Now(), errors.New("for the record"))
	var top []string
	for _, f := range files(t, home) {
		if f == "versions/1.1.0/" || !strings.HasPrefix(f, "versions/1.1.0/") {
			top = append(top, f)
		}
	}
	if want := []string{"versions/", "versions/1.1.0/", "versions/last-check", "versions/latest-issued"}; !slices.Equal(top, want) {
		t.Errorf("an entry point's install wrote %v, want %v", top, want)
	}
	if err := VerifyInstalled(home, "1.1.0", Keys{pub}); err != nil {
		t.Errorf("the unpacked version does not verify: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "versions", "1.1.0", "bin", exeName("jk"))); string(b) != "jk 1.1.0" {
		t.Errorf("bin/jk: %q", b)
	}
	if st := State(home); st.Current != "" {
		t.Errorf("InstallFiles made %q current", st.Current)
	}
	if r := LastCheck(home, time.Now()); r.OK || r.Why != "for the record" {
		t.Errorf("last-check: %+v", r)
	}

	for _, tc := range []struct {
		name    string
		prep    func(home string)
		cfg     Config
		wantErr string
	}{
		{"LATEST below the entry point's version", nil, Config{Base: base, Keys: Keys{pub}, Installed: "1.2.0"}, "the site's latest release (1.1.0) is older than this jk (1.2.0): nothing was installed"},
		{"a replayed LATEST", func(home string) {
			_ = os.MkdirAll(filepath.Join(home, "versions"), 0o755)
			_ = os.WriteFile(filepath.Join(home, "versions", seenLatestFile), []byte("999999\n"), 0o644)
		}, Config{Base: base, Keys: Keys{pub}, Installed: "1.0.0"}, "stale or replayed"},
		{"a foreign key", nil, Config{Base: base, Keys: Keys{other.Public().(ed25519.PublicKey)}, Installed: "1.0.0"}, "LATEST"},
		{"no key", nil, Config{Base: base, Installed: "1.0.0"}, "LATEST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			if tc.prep != nil {
				tc.prep(home)
			}
			tg, err := PrepareInstall(home)
			if err != nil {
				t.Fatal(err)
			}
			v, err := InstallFiles(ctx, tc.cfg, tg)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("InstallFiles = %q, %v; want an error with %q", v, err, tc.wantErr)
			}
			for _, f := range files(t, home) {
				if strings.HasPrefix(f, "versions/1.") {
					t.Errorf("a refused install left %s", f)
				}
			}
		})
	}
}

// Two entry points installing into one home at once both succeed, and the version they leave is
// intact.
func TestInstallFilesTwoAtOnce(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	base, _ := fakeEntrySite(t, priv, "1.0.0")
	home := filepath.Join(t.TempDir(), "home")
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tg, err := PrepareInstall(home)
			if err == nil {
				_, err = InstallFiles(context.Background(), Config{Base: base, Keys: Keys{pub}}, tg)
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("install %d: %v", i, err)
		}
	}
	if err := VerifyInstalled(home, "1.0.0", Keys{pub}); err != nil {
		t.Errorf("after two at once: %v", err)
	}
	for _, f := range files(t, filepath.Join(home, "versions")) {
		if strings.Contains(f, ".part-") || strings.Contains(f, ".old-") {
			t.Errorf("left behind: %s", f)
		}
	}
}

// PrepareInstall refuses a home whose versions leads elsewhere, and writes nothing through it.
func TestPrepareInstallRefusesALinkedVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	home := filepath.Join(t.TempDir(), "home")
	elsewhere := t.TempDir()
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(home, "versions")); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareInstall(home); err == nil || !strings.Contains(err.Error(), "a link to") {
		t.Fatalf("PrepareInstall of a home whose versions is a link: %v", err)
	}
	if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
		t.Errorf("wrote through the link: %v", ents)
	}
	// Installed through it: Runnable refuses to run it.
	_ = os.WriteFile(filepath.Join(elsewhere, "current"), []byte("1.0.0\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "bin", exeName("jk")), nil, 0o755)
	if _, err := Runnable(home); err == nil || !strings.Contains(err.Error(), "a link to") {
		t.Fatalf("Runnable of a home whose versions is a link: %v", err)
	}
}
