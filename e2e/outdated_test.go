package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A repository that could not be asked for newer versions is named by jk outdated and jk update,
// whether it refuses connections or answers an error: nothing is called up to date on its silence,
// jk update changes nothing, and --offline, which asks no repository, says that.
func TestJavaOutdatedNamesARepositoryItCouldNotAsk(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "app")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "one", "1.0.0", nil, nil)
	var broken atomic.Bool
	files := http.FileServer(http.Dir(repo))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			http.Error(w, "broken", http.StatusInternalServerError)
			return
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	for _, f := range []string{"one-1.0.0.pom", "one-1.0.0.jar"} {
		p := filepath.Join(repo, "com/example/g/one/1.0.0", f)
		writeAll(t, p+".sha256", sha256File(t, p))
	}
	manifest, lock := filepath.Join(dir, "jk.toml"), filepath.Join(dir, "jk-lock.toml")
	writeAll(t, manifest, "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\none = \""+g+":one:1.0.0\"\n\n"+
		"[java.repositories.fixtures]\nurl = \""+srv.URL+"/\"\nallow-insecure = true\ngroups = [\""+g+"\"]\n")
	writeAll(t, filepath.Join(dir, "src/main/java/app/Use.java"), "package app;\n\npublic final class Use {}\n")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	const newest = "every dependency is at its newest version"
	if r := e.jk(dir, "outdated"); r.code != 0 || !strings.Contains(r.stdout, newest) {
		t.Fatalf("jk outdated online: %s", r)
	}
	if r := e.jk(dir, "outdated", "--offline"); r.code != 0 || strings.Contains(r.stdout, newest) || !strings.Contains(r.stdout+r.stderr, "fixtures") {
		t.Errorf("jk outdated --offline: %s", r)
	}
	fixtureModule(t, repo, g, "one", "1.1.0", nil, nil)
	wasManifest, wasLock := read(t, manifest), read(t, lock)

	check := func(name, why string) {
		t.Helper()
		for _, args := range [][]string{{"outdated"}, {"update"}, {"update", "one"}} {
			r := e.jk(dir, args...)
			out := r.stdout + r.stderr
			if r.code == 0 || strings.Contains(out, newest) || !strings.Contains(out, "fixtures") || !strings.Contains(out, why) {
				t.Errorf("%s: jk %v does not say that fixtures could not be asked (%s): %s", name, args, why, r)
			}
		}
		if r := e.jk(dir, "-O", "jsonl", "outdated"); r.code == 0 || !strings.Contains(r.stdout, `"severity":"error"`) || !strings.Contains(r.stdout, "fixtures") {
			t.Errorf("%s: the records do not name fixtures: %s", name, r)
		}
		if read(t, manifest) != wasManifest || read(t, lock) != wasLock {
			t.Errorf("%s: jk update changed the project", name)
		}
	}
	broken.Store(true)
	check("HTTP 500", "HTTP 500")
	broken.Store(false)
	if r := e.jk(dir, "outdated"); r.code != 0 || !strings.Contains(r.stdout, "1.0.0 → 1.1.0") && !strings.Contains(r.stdout, "1.0.0 -> 1.1.0") {
		t.Fatalf("jk outdated online again: %s", r)
	}
	srv.Close()
	check("connections refused", "refused")
}

// A version list kept from an earlier day answers for a remote repository that cannot be reached:
// what it says is given, the repository is named, and nothing is called up to date on it.
func TestJavaOutdatedNamesARepositoryAnOldCopyAnswersFor(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "app")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "one", "1.0.0", nil, nil)
	srv, _ := remoteRepository(t, e, repo)
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\none = \""+g+":one:1.0.0\"\n\n"+
		"[java.repositories.fixtures]\nurl = \"http://repo.example.invalid/\"\nallow-insecure = true\ngroups = [\""+g+"\"]\n")
	writeAll(t, filepath.Join(dir, "src/main/java/app/Use.java"), "package app;\n\npublic final class Use {}\n")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	const newest = "every dependency is at its newest version"
	if r := e.jk(dir, "outdated"); r.code != 0 || !strings.Contains(r.stdout, newest) {
		t.Fatalf("jk outdated online: %s", r)
	}
	srv.Close()
	ageVersionLists(t, e, "one")
	if r := e.jk(dir, "outdated"); r.code != 0 || strings.Contains(r.stdout, newest) || !strings.Contains(r.stdout+r.stderr, "repository fixtures could not be asked") {
		t.Errorf("jk outdated over an old copy: %s", r)
	}
}

// A repository declared optional that is down keeps nobody from the rest: it is named by a warning,
// and jk update moves what the others list.
func TestJavaUpdateGoesOnWithoutAnOptionalRepository(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	remote, live, dir := filepath.Join(root, "remote"), filepath.Join(root, "live"), filepath.Join(root, "app")
	const g, h = "com.example.g", "com.example.h"
	fixtureModule(t, remote, g, "one", "1.0.0", nil, nil)
	fixtureModule(t, live, h, "two", "1.0.0", nil, nil)
	srv, _ := remoteRepository(t, e, remote)
	manifest := filepath.Join(dir, "jk.toml")
	writeAll(t, manifest, "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\none = \""+g+":one:1.0.0\"\ntwo = \""+h+":two:1.0.0\"\n\n"+
		"[java.repositories.spare]\nurl = \"http://repo.example.invalid/\"\nallow-insecure = true\noptional = true\ngroups = [\""+g+"\"]\n\n"+
		"[java.repositories.live]\nurl = \""+fileURL(live)+"/\"\ngroups = [\""+h+"\"]\n")
	writeAll(t, filepath.Join(dir, "src/main/java/app/Use.java"), "package app;\n\npublic final class Use {}\n")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	fixtureModule(t, live, h, "two", "1.1.0", nil, nil)
	srv.Close()
	const named = "repository spare could not be asked"
	if r := e.jk(dir, "outdated"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, named) || !strings.Contains(r.stdout, "1.1.0") {
		t.Errorf("jk outdated: %s", r)
	}
	r := e.jk(dir, "update")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, named) || !strings.Contains(read(t, manifest), h+":two:1.1.0") && !strings.Contains(read(t, manifest), "1.1.0") {
		t.Errorf("jk update: %s\n%s", r, read(t, manifest))
	}
	if v := lockedVersions(read(t, filepath.Join(dir, "jk-lock.toml")), h+":two"); len(v) != 1 || v[0] != "1.1.0" {
		t.Errorf("the lock holds two at %v", v)
	}
}

// ageVersionLists makes the copies e's store keeps of artifact's version list, asked for once a day,
// two days old.
func ageVersionLists(t *testing.T, e *env, artifact string) {
	t.Helper()
	aged := 0
	old := time.Now().Add(-48 * time.Hour)
	store := ""
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "JK_STORE_DIR="); ok {
			store = v
		}
	}
	_ = filepath.WalkDir(store, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Base(filepath.Dir(p)) == "metadata" {
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "<artifactId>"+artifact+"</artifactId>") {
				aged++
				return os.Chtimes(p, old, old)
			}
		}
		return nil
	})
	if aged == 0 {
		t.Fatal("no version list was kept: the case tests nothing")
	}
}
