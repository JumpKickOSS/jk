package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// foldedRangePOM has commons-text's shape: a profile active on JDK 11 to 21 and its complement
// from 22, each configuring the tests (commons-text's pin GraalJS 22.3.5 and 25.0.1). The import
// reads it as JDK 17 (release 8, jk's floor), folds in java-11-21, and its one test passes only on
// a JDK of that range.
const foldedRangePOM = `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>ranged</artifactId>
  <version>1.0.0</version>
  <properties>
    <maven.compiler.release>8</maven.compiler.release>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>6.1.3</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <profiles>
    <profile>
      <id>java-11-21</id>
      <activation><jdk>[11,22)</jdk></activation>
      <build><plugins><plugin><artifactId>maven-surefire-plugin</artifactId><configuration><systemPropertyVariables><engine.line>old</engine.line></systemPropertyVariables></configuration></plugin></plugins></build>
    </profile>
    <profile>
      <id>java-22-up</id>
      <activation><jdk>[22,)</jdk></activation>
      <build><plugins><plugin><artifactId>maven-surefire-plugin</artifactId><configuration><systemPropertyVariables><engine.line>new</engine.line></systemPropertyVariables></configuration></plugin></plugins></build>
    </profile>
  </profiles>
</project>
`

func foldedRangeProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), foldedRangePOM)
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Engine.java"), "package com.acme;\n\npublic final class Engine {\n    public static int line() {\n        String v = System.getProperty(\"java.specification.version\");\n        return Integer.parseInt(v.startsWith(\"1.\") ? v.substring(2) : v);\n    }\n}\n")
	// What java-11-21 brought works only on its JDKs, as commons-text's GraalJS 22 on 17 to 21.
	writeAll(t, filepath.Join(dir, "src/test/java/com/acme/EngineTest.java"), `package com.acme;

import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class EngineTest {
    @Test
    void runsOnAJdkOfTheFoldedProfile() {
        int line = Engine.line();
        assertTrue(line >= 11 && line <= 21, "java-11-21 was folded in; this is JDK " + line);
    }
}
`)
	return dir
}

var testJdkRange = regexp.MustCompile(`(?m)^jdk\s*=\s*\{ version = "17", through = "21", required = true \}$`)

// TestJavaImportFoldedJdkRange: the import folds in a profile Maven activates by a <jdk> range and
// holds the tests to that range (JK-Z0707, decided by the orchestrator: option (a)): the report says
// which profile and how to lift it, and with no JDK of the range to be had (discovery off, so only
// the store and the JDK 25 the pack host runs on are seen; downloads refused) the tests are refused
// naming the range and the command, never run on 25, where this test fails as commons-text's 4
// GraalJS tests did. With the line deleted they run on 25 and fail: the fixture tells the two apart.
// With JK_E2E_NETWORK=1 a JDK of the range is downloaded and the test passes.
func TestJavaImportFoldedJdkRange(t *testing.T) {
	e := javaEnv(t)
	e.timeout = 20 * time.Minute
	e.vars = append(e.vars, "JK_TOOLCHAIN_DISCOVER=off")
	e.storeJDK()
	dir := foldedRangeProject(t)
	r := e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	if out := r.stdout + r.stderr; !strings.Contains(out, "tests held to JDK 17 to 21") || !strings.Contains(out, "java-11-21 (jdk [11,22))") ||
		!strings.Contains(out, "delete that line") {
		t.Errorf("the import report does not say which profile holds the tests and how to lift it:\n%s", out)
	}
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	if !testJdkRange.MatchString(manifest) || !strings.Contains(manifest, "[java.test]") {
		t.Fatalf("the imported jk.toml does not hold the tests to 17-21:\n%s", manifest)
	}

	refused := append(append([]string(nil), e.vars...), "JK_TOOLCHAIN_DOWNLOAD=0")
	saved := e.vars
	e.vars = refused
	r = firstJavaBuild(t, e, dir, "test")
	if r.code == 0 {
		t.Fatalf("jk test with no JDK of 17-21 to be had passed:\n%s", r)
	}
	if out := r.stdout + r.stderr; !strings.Contains(out, "JDK 17 to 21") || !strings.Contains(out, "jk toolchain install jdk '>=17 <22'") {
		t.Errorf("the refusal does not name the range and the command:\n%s", out)
	}

	// The requirement deleted: the tests run on the newest JDK seen, 25, and fail.
	lifted := testJdkRange.ReplaceAllString(manifest, "")
	write(t, filepath.Join(dir, "jk.toml"), lifted)
	if r = e.jk(dir, "test"); r.code == 0 {
		t.Fatalf("without the requirement the test passed; the fixture tells nothing apart:\n%s", r)
	} else if !strings.Contains(r.stdout+r.stderr, "this is JDK") {
		t.Errorf("without the requirement: want the test's own failure:\n%s", r)
	}
	write(t, filepath.Join(dir, "jk.toml"), manifest)
	e.vars = saved
	e.stopDaemon() // jkd read JK_TOOLCHAIN_DOWNLOAD=0 from the environment it started in

	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Log("JK_E2E_NETWORK unset: the download of a JDK of 17-21 is not exercised")
		return
	}
	r = e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test with a JDK of 17-21 to download: %s", r)
	}
	if passed := passedCases(t, r.stdout); passed != 1 {
		t.Fatalf("ran %d passing tests, want 1:\n%s", passed, r)
	}
	jdks, _ := filepath.Glob(filepath.Join(e.home, "toolchains", "jdk", "*"))
	t.Logf("store after the download: %v", jdks)
}
