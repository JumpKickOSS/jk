package e2e

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// childGo gives the tests' children a Go of their own when the one running the tests lies inside
// the owner's jk home, store or Maven repository (jk build on a machine whose only Go is the one jk
// installed: its toolchain's bin is first on the step's PATH). Children may not name those
// directories (javatest.Stores drops such a PATH entry), so without it every test's private home
// found no Go, and installed one: 57 s of each first build on the Windows Mini PC, from the
// network, enough to take the e2e package past go test's ten minutes. The Go is copied, not
// linked, into dir once per run (a hard link would let a child's write reach the owner's store);
// its documentation and test trees are left out. It returns the copy's bin directory, or "" when
// the tests' Go (goroot) is not in the owner's home.
func childGo(goroot, dir string) (string, error) {
	if goroot == "" || !ownersPath(goroot) {
		return "", nil
	}
	dst := filepath.Join(dir, "go")
	skip := map[string]bool{"test": true, "doc": true, "api": true}
	err := filepath.WalkDir(goroot, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(goroot, p)
		if err != nil {
			return err
		}
		if de.IsDir() && skip[filepath.ToSlash(rel)] {
			return filepath.SkipDir
		}
		to := filepath.Join(dst, rel)
		switch {
		case de.IsDir():
			return os.MkdirAll(to, 0o755)
		case de.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case de.Type().IsRegular():
			return copyGoFile(p, to)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("e2e: copying the Go at %s for the tests' children: %w", goroot, err)
	}
	return filepath.Join(dst, "bin"), nil
}

// ownersPath reports whether p lies in the owner's jk home, store or Maven repository.
func ownersPath(p string) bool {
	r := javatest.RealPaths()
	for _, d := range []string{r.Home, r.Store, r.M2, r.M2Dir} {
		if d != "" && javatest.Mentions(p, filepath.Clean(d)) {
			return true
		}
	}
	return false
}

func copyGoFile(from, to string) error {
	fi, err := os.Stat(from)
	if err != nil {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm()|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// useChildGo puts the copy (childGo) first on this process's PATH and makes it GOROOT, so the
// binaries TestMain builds, the tests' own go commands and every child's PATH find it.
func useChildGo(bin string) {
	os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	os.Setenv("GOROOT", filepath.Dir(bin))
	fmt.Printf("e2e: the tests' Go is in the owner's jk home; children get a copy at %s\n", filepath.Dir(bin))
}

func TestChildGoCopiesAGoInTheOwnersHome(t *testing.T) {
	owner := filepath.Join(t.TempDir(), "jkhome")
	t.Setenv("JK_HOME", owner)
	goroot := filepath.Join(owner, "toolchains", "go", "1.27.4-windows-amd64")
	for _, f := range []string{"bin/go", "src/fmt/print.go", "VERSION", "test/fixedbugs/x.go", "doc/go_spec.html"} {
		p := filepath.Join(goroot, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, goroot string
		copied       bool
	}{
		{"in the owner's home", goroot, true},
		{"elsewhere", filepath.Join(t.TempDir(), "go"), false},
		{"none", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bin, err := childGo(c.goroot, dir)
			if err != nil {
				t.Fatal(err)
			}
			if !c.copied {
				if bin != "" {
					t.Fatalf("copied a Go the children may see: %s", bin)
				}
				return
			}
			if bin != filepath.Join(dir, "go", "bin") || ownersPath(bin) {
				t.Fatalf("bin %q", bin)
			}
			if b, err := os.ReadFile(filepath.Join(bin, "go")); err != nil || string(b) != "bin/go" {
				t.Fatalf("go binary: %q %v", b, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "go", "src", "fmt", "print.go")); err != nil {
				t.Fatal(err)
			}
			for _, left := range []string{"test", "doc"} {
				if _, err := os.Stat(filepath.Join(dir, "go", left)); err == nil {
					t.Errorf("%s was copied", left)
				}
			}
			// A copy, not a link: writing it leaves the owner's file as it was.
			if err := os.WriteFile(filepath.Join(dir, "go", "VERSION"), []byte("changed"), 0o644); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(filepath.Join(goroot, "VERSION")); string(b) != "VERSION" {
				t.Fatalf("the owner's file changed: %q", b)
			}
		})
	}
}
