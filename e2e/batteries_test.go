package e2e

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Hibernate's bytecode enhancement through jkd ([java.hibernate] enhance = true,
// docs/user/java/README.md): a model member's entity is enhanced after the compile by the
// project's own hibernate-core, and the enhanced class is what the member's tests load, what its
// jar holds, and what the tests of a member that depends on it load; the compile still writes the
// class as javac made it. A no-op build replays the step. hibernate-core comes from Maven
// Central: JK_E2E_NETWORK=1.
func TestJavaHibernate(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("hibernate-core and its closure come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := pluginEnv(t, "hibernate", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "shelf"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[workspace]
members = ["model", "app"]
`)
	writeAll(t, filepath.Join(dir, "model/jk.toml"), `name = "model"

[java.hibernate]
enhance = true

[java.dependencies]
hibernate-core = { group = "org.hibernate.orm", name = "hibernate-core", version = "7.4.13.Final" }

[java.test-dependencies]
junit-jupiter = "6.1.3"
`)
	writeAll(t, filepath.Join(dir, "model/src/main/java/shelf/model/Book.java"), `package shelf.model;

import jakarta.persistence.Basic;
import jakarta.persistence.Entity;
import jakarta.persistence.FetchType;
import jakarta.persistence.GeneratedValue;
import jakarta.persistence.Id;

@Entity
public class Book {
    @Id
    @GeneratedValue
    private Long id;

    private String title;

    @Basic(fetch = FetchType.LAZY)
    private String text;

    public String getTitle() {
        return title;
    }

    public void setTitle(String title) {
        this.title = title;
    }
}
`)
	enhanced := `import static org.junit.jupiter.api.Assertions.assertTrue;

import org.hibernate.engine.spi.ManagedEntity;
import org.hibernate.engine.spi.SelfDirtinessTracker;
import org.junit.jupiter.api.Test;
import shelf.model.Book;

class %sTest {
    @Test
    void theEntityIsEnhanced() {
        assertTrue(ManagedEntity.class.isAssignableFrom(Book.class), "Book is not enhanced");
        assertTrue(SelfDirtinessTracker.class.isAssignableFrom(Book.class), "Book tracks no changes");
    }
}
`
	writeAll(t, filepath.Join(dir, "model/src/test/java/shelf/model/ModelTest.java"), "package shelf.model;\n\n"+strings.Replace(enhanced, "%s", "Model", 1))
	writeAll(t, filepath.Join(dir, "app/jk.toml"), `name = "app"

[java.dependencies]
model.workspace = true

[java.test-dependencies]
junit-jupiter = "6.1.3"
`)
	writeAll(t, filepath.Join(dir, "app/src/main/java/shelf/app/Shelf.java"), "package shelf.app;\n\npublic final class Shelf {\n    public static shelf.model.Book first() {\n        return new shelf.model.Book();\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "app/src/test/java/shelf/app/AppTest.java"), "package shelf.app;\n\n"+strings.Replace(enhanced, "%s", "App", 1))

	enhance := "model java:plugin:hibernate-enhance"
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jk build of an enhanced entity failed:\n%s", r)
	}
	if st := stepStatuses(t, r.stdout); st[enhance] != "succeeded" {
		t.Fatalf("Hibernate's enhancer did not run: %v\n%s", st, r)
	}
	// Both members' tests load the enhanced Book (each fails against javac's class).
	if n := passedCases(t, r.stdout); n != 2 {
		t.Fatalf("jk build passed %d tests, want 2 (the model's and its dependent's):\n%s", n, r)
	}
	if strings.Contains(r.stdout+r.stderr, "built without") {
		t.Errorf("an enhanced member said it was built without something:\n%s", r)
	}
	// The jar holds the enhanced class; the compile's own output is javac's.
	jar := findFile(t, e.out(dir), "model-1.0.0-SNAPSHOT.jar")
	if !bytes.Contains(zipEntry(t, jar, "shelf/model/Book.class"), []byte("$$_hibernate_")) {
		t.Errorf("the model's jar holds Book as javac wrote it, not enhanced: %s", jar)
	}
	var javac, enhancedTrees int
	_ = filepath.WalkDir(e.out(dir), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "Book.class" {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("$$_hibernate_")) {
				enhancedTrees++
			} else {
				javac++
			}
		}
		return nil
	})
	if javac == 0 || enhancedTrees != 1 {
		t.Errorf("want Book.class as javac wrote it (the compile's output, its incremental state) and once enhanced (the step's), got %d and %d", javac, enhancedTrees)
	}
	r = e.jk(dir, "-O", "jsonl", "build", "-S")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[enhance] == "succeeded" {
		t.Errorf("a no-op build ran the enhancer again (%v): %s", st, r)
	}
	// The first jk test after the build replays both members' results.
	r = e.jk(dir, "-O", "jsonl", "test")
	if got := testStatuses(t, r.stdout); r.code != 0 || got["model"] != "cached" || got["app"] != "cached" {
		t.Errorf("the first jk test after jk build: test steps %v, want both cached\n%s", got, notCachedLines(r.stdout+r.stderr))
	}
	// A body edit changes the enhanced class: the planned key moves, both suites run again.
	book := filepath.Join(dir, "model/src/main/java/shelf/model/Book.java")
	src, err := os.ReadFile(book)
	if err != nil {
		t.Fatal(err)
	}
	writeAll(t, book, strings.Replace(string(src), "return title;", "return title == null ? \"\" : title;", 1))
	r = e.jk(dir, "-O", "jsonl", "test")
	if got := testStatuses(t, r.stdout); r.code != 0 || got["model"] != "succeeded" || got["app"] != "succeeded" {
		t.Errorf("after an edit of the enhanced entity: test steps %v, want both run again\n%s", got, r)
	}
}

// testStatuses maps each member to its java:test step's status in a -O jsonl run.
func testStatuses(t *testing.T, out string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for k, v := range stepStatuses(t, out) {
		if m, _, ok := strings.Cut(k, " "); ok && strings.HasSuffix(k, "java:test") {
			got[m] = v
		}
	}
	return got
}

// JavaFX's OpenJFX modules through jkd ([java.javafx] modules, docs/user/java/README.md): the
// lock pins this host's platform jar, the test JVM finds javafx.base as a named module on its
// module path, and jk run starts the program with the launch layout's modules/ directory as its
// module path (a program that opens no window: this machine has no display). OpenJFX comes from
// Maven Central: JK_E2E_NETWORK=1.
func TestJavaJavaFX(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("OpenJFX comes from Maven Central: JK_E2E_NETWORK=1")
	}
	e := pluginEnv(t, "javafx", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "fx"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[java.application]
main = "fx.Main"

[java.javafx]
modules = ["javafx.base"]

[java.dependencies]
javafx-base = { group = "org.openjfx", version = "27.0.1" }

[java.test-dependencies]
junit-jupiter = "6.1.3"
`)
	writeAll(t, filepath.Join(dir, "src/main/java/fx/Main.java"), `package fx;

import javafx.beans.property.SimpleStringProperty;

public final class Main {
    public static void main(String[] args) {
        var p = new SimpleStringProperty("ready");
        System.out.println("module=" + SimpleStringProperty.class.getModule().getName() + " value=" + p.get());
    }
}
`)
	writeAll(t, filepath.Join(dir, "src/test/java/fx/ModuleTest.java"), `package fx;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import javafx.beans.property.SimpleIntegerProperty;
import org.junit.jupiter.api.Test;

class ModuleTest {
    @Test
    void javafxIsANamedModule() {
        assertTrue(ModuleLayer.boot().findModule("javafx.base").isPresent(), "javafx.base is not on the module path");
        assertEquals("javafx.base", SimpleIntegerProperty.class.getModule().getName());
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jk build of a JavaFX member failed:\n%s", r)
	}
	if n := passedCases(t, r.stdout); n != 1 {
		t.Fatalf("jk build passed %d tests, want the one that finds javafx.base on the module path:\n%s", n, r)
	}
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	if !strings.Contains(lock, `"org.openjfx:javafx-base:jar:`+hostJavafxPlatform(t)+`"`) {
		t.Errorf("the lock does not pin this host's OpenJFX platform jar (%s):\n%s", hostJavafxPlatform(t), lock)
	}
	// Every platform OpenJFX publishes for, each row marked with its platform: the lock builds on all of them.
	for platform, word := range map[string]string{"linux-amd64": "linux", "linux-arm64": "linux-aarch64", "darwin-amd64": "mac", "darwin-arm64": "mac-aarch64", "windows-amd64": "win"} {
		if !strings.Contains(lock, `name     = "org.openjfx:javafx-base:jar:`+word+`"`) || !strings.Contains(lock, `platforms = ["`+platform+`"]`) {
			t.Errorf("the lock does not pin OpenJFX's %s jar for %s:\n%s", word, platform, lock)
		}
	}
	r = e.jk(dir, "run")
	if r.code != 0 || !strings.Contains(r.stdout, "module=javafx.base value=ready") {
		t.Errorf("jk run did not start the program with javafx.base on its module path: %s", r)
	}
	// An OCI image would start it with java -cp, without the module path: refused, never built.
	r = e.jk(dir, "image", "--tarball", filepath.Join(dir, "fx.tar"))
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "not built: the OCI image of a [javafx] application") {
		t.Errorf("jk image of a JavaFX application: want a refusal naming [javafx], got %s", r)
	}
}

// hostJavafxPlatform is OpenJFX's classifier for this host (HostClassifiers).
func hostJavafxPlatform(t *testing.T) string {
	t.Helper()
	arm := runtime.GOARCH == "arm64"
	switch runtime.GOOS {
	case "linux":
		if arm {
			return "linux-aarch64"
		}
		return "linux"
	case "darwin":
		if arm {
			return "mac-aarch64"
		}
		return "mac"
	case "windows":
		return "win"
	}
	t.Skipf("OpenJFX publishes no platform jar for %s/%s", runtime.GOOS, runtime.GOARCH)
	return ""
}

// findFile is the first file named name below root.
func findFile(t *testing.T, root, name string) string {
	t.Helper()
	var found string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == name && found == "" {
			found = p
		}
		return nil
	})
	if found == "" {
		t.Fatalf("no %s below %s", name, root)
	}
	return found
}

// zipEntry is the content of one entry of a jar.
func zipEntry(t *testing.T, jar, name string) []byte {
	t.Helper()
	zr, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Fatalf("%s holds no %s", jar, name)
	return nil
}
