package e2e

import (
	"archive/zip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
)

// TestJavaImportCompilerExcludes imports a POM whose compile leaves a source out (guava-gwt's
// <excludes> keep ForceGuavaCompilationEntryPoint, which needs gwt-user, a test dependency, out of
// the default compile): the import writes [java.build] exclude-src, and jk build and jk guard leave
// the file out as Maven does. Before (JK-XZP48) the import dropped the exclude with a row and both
// failed on "cannot find symbol class EntryPoint". The build runs on the pack host that imported.
func TestJavaImportCompilerExcludes(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>gwtish</artifactId>
  <version>1.0.0</version>
  <properties><maven.compiler.release>25</maven.compiler.release></properties>
  <dependencies>
    <dependency>
      <groupId>org.apache.commons</groupId>
      <artifactId>commons-lang3</artifactId>
      <version>3.21.0</version>
    </dependency>
  </dependencies>
  <build><plugins><plugin>
    <artifactId>maven-compiler-plugin</artifactId>
    <executions><execution>
      <id>default-compile</id>
      <configuration><excludes><exclude>**/ForceCompilation*</exclude></excludes></configuration>
    </execution></executions>
  </plugin>
  <plugin>
    <artifactId>maven-jar-plugin</artifactId>
    <configuration><excludes><exclude>**/ForceCompilation*</exclude></excludes></configuration>
  </plugin></plugins></build>
</project>
`)
	// guava-gwt copies its sources into the jar as resources; the jar plugin's <excludes> leave
	// the ForceGuavaCompilation ones out (JK-FH06R).
	writeAll(t, filepath.Join(dir, "src/main/resources/com/acme/ForceCompilation.gwt.xml"), "<module/>\n")
	writeAll(t, filepath.Join(dir, "src/main/resources/com/acme/Lib.gwt.xml"), "<module/>\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Lib.java"), "package com.acme;\n\npublic final class Lib {\n    public static String shout(String s) {\n        return org.apache.commons.lang3.StringUtils.upperCase(s);\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/ForceCompilationEntryPoint.java"), "package com.acme;\n\nclass ForceCompilationEntryPoint implements com.google.gwt.core.client.EntryPoint {}\n")
	r := e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	if manifest := read(t, filepath.Join(dir, "jk.toml")); !strings.Contains(manifest, "[java.build]") || !strings.Contains(manifest, `exclude-src = ["**/ForceCompilation*"]`) {
		t.Errorf("the imported jk.toml does not carry the compiler's exclude:\n%s", manifest)
	}
	if strings.Contains(r.stdout+r.stderr, "maven-compiler-plugin <excludes>") {
		t.Errorf("jk import still reports the exclude as skipped:\n%s", r)
	}
	if manifest := read(t, filepath.Join(dir, "jk.toml")); !strings.Contains(manifest, "[java.jar]") {
		t.Errorf("the imported jk.toml does not carry the jar plugin's excludes as [java.jar] exclude:\n%s", manifest)
	}
	if r = firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build of the imported project: %s", r)
	}
	// The import ran on the manager the build keeps: the jk.toml it wrote moved the output tree,
	// which used to replace the manager after it and restart the pack host that imported, so the
	// build began on a cold JVM (JK-T5W0C).
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), "its pack hosts restart") {
		t.Errorf("the pack host that imported was restarted after the import:\n%s", b)
	}
	jars, _ := filepath.Glob(filepath.Join(dir, "target", "*", "gwtish-1.0.0-SNAPSHOT.jar"))
	more, _ := filepath.Glob(filepath.Join(dir, "target", "gwtish-1.0.0-SNAPSHOT.jar"))
	jars = append(jars, more...)
	if len(jars) != 1 {
		t.Fatalf("want one gwtish-1.0.0-SNAPSHOT.jar under target/, found %v", jars)
	}
	entries := jarEntries(t, jars[0])
	if !slices.Contains(entries, "com/acme/Lib.gwt.xml") || slices.Contains(entries, "com/acme/ForceCompilation.gwt.xml") {
		t.Errorf("the jar should hold Lib.gwt.xml and not ForceCompilation.gwt.xml: %v", entries)
	}
	if r = e.jk(dir, "guard"); r.code != 0 {
		t.Fatalf("jk guard of the imported project: %s", r)
	}
}

// TestJavaImportLintAsMaven imports commons-io's and commons-text's lint shapes and builds with
// them, as Maven's checkstyle:check and pmd:check pass (JK-179XN): a <suppressionsLocation> holds
// though the rule set names no SuppressionFilter (maven-checkstyle-plugin adds it to the checker;
// commons-text's 2,643 findings), and PMD reads the main sources alone while Checkstyle reads the
// tests too (<includeTestSourceDirectory> is Checkstyle's; commons-io's 213 PMD findings were all
// in its tests).
func TestJavaImportLintAsMaven(t *testing.T) {
	e := pluginEnv(t, "lint", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>linted</artifactId>
  <version>1.0.0</version>
  <properties><maven.compiler.release>25</maven.compiler.release></properties>
  <build><plugins>
    <plugin>
      <groupId>org.apache.maven.plugins</groupId>
      <artifactId>maven-checkstyle-plugin</artifactId>
      <version>3.6.0</version>
      <configuration>
        <configLocation>checkstyle.xml</configLocation>
        <suppressionsLocation>checkstyle-suppressions.xml</suppressionsLocation>
        <includeTestSourceDirectory>true</includeTestSourceDirectory>
      </configuration>
      <executions><execution><goals><goal>check</goal></goals></execution></executions>
    </plugin>
    <plugin>
      <groupId>org.apache.maven.plugins</groupId>
      <artifactId>maven-pmd-plugin</artifactId>
      <version>3.28.0</version>
      <configuration><rulesets><ruleset>pmd.xml</ruleset></rulesets></configuration>
      <executions><execution><goals><goal>check</goal></goals></execution></executions>
    </plugin>
  </plugins></build>
</project>
`)
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), `<?xml version="1.0"?>
<!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN" "https://checkstyle.org/dtds/configuration_1_3.dtd">
<module name="Checker">
  <property name="severity" value="error"/>
  <module name="TreeWalker">
    <module name="ConstantName"/>
  </module>
</module>
`)
	writeAll(t, filepath.Join(dir, "checkstyle-suppressions.xml"), `<?xml version="1.0"?>
<!DOCTYPE suppressions PUBLIC "-//Checkstyle//DTD SuppressionFilter Configuration 1.2//EN" "https://checkstyle.org/dtds/suppressions_1_2.dtd">
<suppressions>
  <suppress checks="ConstantName" files="Lib.java"/>
</suppressions>
`)
	writeAll(t, filepath.Join(dir, "pmd.xml"), `<?xml version="1.0"?>
<ruleset name="r" xmlns="http://pmd.sourceforge.net/ruleset/2.0.0">
  <description>r</description>
  <rule ref="category/java/bestpractices.xml/UnusedPrivateField"/>
</ruleset>
`)
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Lib.java"), "package com.acme;\n\npublic final class Lib {\n    public static final int notAConstantName = 1;\n}\n")
	writeAll(t, filepath.Join(dir, "src/test/java/com/acme/LibTest.java"), "package com.acme;\n\nclass LibTest {\n    private int unused;\n}\n")
	r := e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(manifest, `checkstyle-sources = ["src/main/java", "src/test/java"]`) || strings.Contains(manifest, "\nsources =") {
		t.Errorf("the imported [java.lint] does not keep each tool's roots:\n%s", manifest)
	}
	r = firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("Checkstyle or PMD is not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
	if r.code != 0 {
		t.Fatalf("jk build of the imported project with its lint: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	for _, step := range []string{". linted:java:plugin:lint-checkstyle", ". linted:java:plugin:lint-pmd"} {
		if st[step] != "succeeded" {
			t.Errorf("%s did not run: %v", step, st)
		}
	}
}

// jarEntries are the names of a jar's entries.
func jarEntries(t *testing.T, jar string) []string {
	t.Helper()
	zr, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

// TestJavaImportJdkProfiles imports a reactor whose modules declare release 21 at most and whose
// aggregator lists a module only under a <jdk>(,24)</jdk> profile (assertj's groovy, kotlin and
// osgi integration modules): the import reads the build as on JDK 21, the oldest LTS for its
// levels, not as on the JDK the pack host runs on (25 or later), so the module is a member, as it
// is under Maven on 21 (JK-JADQ7, JK-REZ06); the import says which JDK it read the build as.
func TestJavaImportJdkProfiles(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	parent := "<parent><groupId>com.acme</groupId><artifactId>parent</artifactId><version>1.0.0</version></parent>"
	writeAll(t, filepath.Join(dir, "pom.xml"), `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>parent</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <properties><maven.compiler.release>17</maven.compiler.release></properties>
  <modules><module>core</module><module>tests</module></modules>
  <profiles>
    <profile>
      <id>java-ea-incompatible</id>
      <activation><jdk>(,24)</jdk></activation>
      <modules><module>kotlin</module></modules>
    </profile>
  </profiles>
</project>
`)
	for _, m := range []string{"core", "tests", "kotlin"} {
		props := ""
		if m == "tests" {
			props = "<properties><maven.compiler.release>21</maven.compiler.release></properties>"
		}
		writeAll(t, filepath.Join(dir, m, "pom.xml"), "<project xmlns=\"http://maven.apache.org/POM/4.0.0\">\n  <modelVersion>4.0.0</modelVersion>\n  "+parent+"\n  <artifactId>"+m+"</artifactId>\n  "+props+"\n</project>\n")
	}
	r := e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	root := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(root, `"kotlin"`) {
		t.Errorf("the module a (,24) profile lists is not a member of a build written for 21:\n%s", root)
	}
	if out := r.stdout + r.stderr; !strings.Contains(out, "evaluated as JDK 21") || !strings.Contains(out, "java-ea-incompatible (jdk (,24))") {
		t.Errorf("the import does not say which JDK it read the build as, and what that activated:\n%s", out)
	}
}
