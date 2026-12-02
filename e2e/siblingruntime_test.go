package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// A member's runtime dependency reaches the members that depend on it: app depends on lib, lib
// declares commons-lang3 as a runtime dependency, and app's lock section pins it, app's program
// loads its class when `jk run` starts it, while app's own compile does not see it (a runtime edge
// never reaches a compile class path). hotel-reservations' rest lost service's PostgreSQL driver
// this way: ClassNotFoundException at start.
func TestJavaSiblingRuntimeDependency(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "duo"
version = "1.0.0"

[java]
group = "com.example.duo"
version = 25

[workspace]
members = ["lib", "app"]
`)
	writeAll(t, filepath.Join(dir, "lib", "jk.toml"), `name = "lib"

[java.runtime-dependencies]
commons-lang3 = "org.apache.commons:commons-lang3:3.21.0"
`)
	writeAll(t, filepath.Join(dir, "lib", "src/main/java/duo/lib/Lib.java"), "package duo.lib;\n\npublic final class Lib {\n    public static String name() { return \"lib\"; }\n}\n")
	writeAll(t, filepath.Join(dir, "app", "jk.toml"), `name = "app"

[java.dependencies]
lib.workspace = true

[java.application]
main = "duo.app.Main"
`)
	writeAll(t, filepath.Join(dir, "app", "src/main/java/duo/app/Main.java"), `package duo.app;

public final class Main {
    public static void main(String[] args) throws Exception {
        Class<?> c = Class.forName("org.apache.commons.lang3.StringUtils");
        System.out.println(duo.lib.Lib.name() + " loads " + c.getName());
    }
}
`)
	r := firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r = e.jk(dir, "run", "-m", "app")
	if r.code != 0 || !strings.Contains(r.stdout, "lib loads org.apache.commons.lang3.StringUtils") {
		t.Fatalf("jk run of app: lib's runtime dependency is not on app's class path\n%s", r)
	}
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	app := lockSection(t, lock, "app")
	if !strings.Contains(app, `name     = "org.apache.commons:commons-lang3:jar:"`) || !strings.Contains(app, `"runtime"`) {
		t.Errorf("app's lock section does not pin lib's runtime dependency at runtime scope:\n%s", app)
	}

	// The runtime edge stops at app's compile: a direct use does not compile.
	writeAll(t, filepath.Join(dir, "app", "src/main/java/duo/app/Direct.java"), "package duo.app;\n\nclass Direct {\n    String s = org.apache.commons.lang3.StringUtils.EMPTY;\n}\n")
	if r := e.jk(dir, "build"); r.code == 0 {
		t.Errorf("app compiled against lib's runtime dependency:\n%s", r)
	}
}

// lockSection is member's section of a jk lock (its [pack.java.members] text).
func lockSection(t *testing.T, text, member string) string {
	t.Helper()
	var doc struct {
		Pack struct {
			Java struct {
				Members map[string]string `toml:"members"`
			} `toml:"java"`
		} `toml:"pack"`
	}
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Pack.Java.Members[member]
}
