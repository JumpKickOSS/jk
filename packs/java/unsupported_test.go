package javapack_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaSaysWhatItDoesNotBuild proves no module is built as plain Java in silence: a language
// other than Java (by key or by sources), a generator or a framework battery leaves the module
// unbuilt and fails the plan with an error naming the table (never exit 0 with nothing built); an
// extra artifact or check builds the module and warns that the artifact is missing; an artifact
// another verb builds (jk image's, jk native's) is never said. Every row is a member of one
// workspace, planned on one manager (one host), as jkd plans a workspace's members.
func TestJavaSaysWhatItDoesNotBuild(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	b := newBuilder(t, f, filepath.Join(root, "plain"))
	cases := []struct {
		name string
		// key is a line added to [java]; table is a [java.<name>] table appended; file a source.
		key, table, file string
		built            bool
		says             string
		// fails: the diagnostic is an error (a language's sources no compile ran), not a warning.
		fails bool
		// offline: the case holds offline only (with JK_PACK_JAVA_NETWORK=1 the compiler resolves).
		offline bool
		// network: the case needs JK_PACK_JAVA_NETWORK=1 (what it plans is fetched, not seeded).
		network bool
		// plans is an action kind of the member's the plan must hold (the artifact is built).
		plans string
		// verb is the verb planned (build when empty); lacks an action kind the plan must not hold.
		verb, lacks string
		// root: the member is the workspace's root (its own manager), not one member of the rows'.
		root bool
	}{
		// Kotlin, Scala and Groovy are compiled (branch langs; e2e TestJavaOtherLanguages*): a
		// pin without sources compiles nothing more, as under jk. With sources the language's compile
		// is planned (the seeded store holds the default compilers since the wave C merge; a member
		// whose compiler cannot be had is an error, e2e TestJavaOtherLanguagesNeverFalseGreen).
		{name: "kotlin key", key: `kotlin = "2.2.0"`, built: true},
		{name: "kotlin sources", file: "src/main/kotlin/demo/Main.kt", built: true, plans: ":java:compile-kotlin"},
		{name: "scala", key: `scala = "3.7.3"`, built: true},
		{name: "groovy", key: `groovy = "5.0.2"`, built: true},
		{name: "groovy sources", file: "src/test/groovy/demo/ThingSpec.groovy", built: true, plans: ":java:compile-test-groovy"},
		// Multi-release jars are built (TestJavaMultiReleaseJar).
		{name: "multi-release", table: "[java.multi-release]\n17 = \"src/main/java17\"", built: true, plans: ":java:jar"},
		// protobuf, antlr, openapi and the other source generators run through the plugin bridge
		// (e2e TestJavaPlugin*); a battery the bridge does not carry is still refused.
		// Micronaut is carried by the bridge (its BOM, -parameters) since branch langs.
		{name: "helidon", table: "[java.helidon]\nversion = \"27.0.1\"", says: "not built: the [helidon] battery"},
		// Android is refused for this release (the owner's decision, 2026-12-01): the member named,
		// the reason, and what to do meanwhile.
		{name: "android", table: "[java.android]\nnamespace = \"com.example\"\ncompile-sdk = 36\nmin-sdk = 24", says: ": not built: Android is not built by this release of JumpKick (its [android] table): build it with Gradle and the Android Gradle Plugin meanwhile"},
		// JavaFX and Hibernate are carried (branch batteries2): JavaFX declares no step (its JVM
		// modules ride the test JVMs and jk run); Hibernate's enhancer replaces the compiled classes.
		{name: "javafx", table: "[java.javafx]\nmodules = [\"javafx.controls\"]", built: true, plans: ":java:jar"},
		{name: "hibernate", table: "[java.hibernate]\nenhance = true", built: true, plans: ":java:plugin:hibernate-enhance"},
		// Grails is carried (branch batteries3): its grails-app roots, BOM and boot-jar packager;
		// the BOM and the Boot loader are fetched, not seeded. IntelliJ is carried too; its lock
		// pins the IDE distribution (about 1 GiB), so it is e2e TestJavaIntellij's, not a case here.
		{name: "grails", table: "[java.grails]\nversion = \"8.0.0\"", built: true, plans: ":java:jar", network: true},
		// Spring Boot's jar is carried; its AOT step reads the compiled classes, which the bridge
		// does not run yet: built, and said.
		{name: "spring boot aot", table: "[java.spring-boot]\nversion = \"3.5.6\"\naot = true", built: true, says: "built without [spring-boot] step spring-aot contributes classes"},
		// jk's model refuses a battery table no installed plugin reads: the member is said not
		// built for what the pack lacks, never told to add a plugin under [plugins].
		// Checkstyle, PMD, SpotBugs and detekt run through the plugin bridge as checks after the
		// compile, under jk guard (e2e TestJavaLint*): a build plans none unless run-on = "build".
		// The lock pins the tools whatever the verb, and they are not seeded: every case needs the
		// network.
		{name: "lint", table: "[java.lint]\ncheckstyle = \"config/checkstyle.xml\"", built: true, plans: ":java:jar", lacks: ":java:plugin:lint-checkstyle", network: true},
		{name: "lint guard", verb: "guard", table: "[java.lint]\ncheckstyle = \"config/checkstyle.xml\"", built: true, plans: ":java:plugin:lint-checkstyle", network: true},
		{name: "lint run-on build", table: "[java.lint]\ncheckstyle = \"config/checkstyle.xml\"\nrun-on = \"build\"", built: true, plans: ":java:plugin:lint-checkstyle", network: true},
		// Quarkus is carried (branch quarkus): its augmentation after the compile and the fast-jar
		// packager; its bootstrap tools and the extensions' closure are fetched, not seeded.
		{name: "quarkus", table: "[java.quarkus]\nversion = \"3.26.0\"", built: true, plans: ":java:plugin:quarkus-augment", network: true},
		// The native and OCI images are their own verbs' (jk native, jk image): a build is not
		// degraded for lacking them, and says nothing of them.
		{name: "native image", table: "[java.native]\nenabled = \"always\"\n\n[java.application]\nmain = \"com.example.Greeter\"", built: true},
		{name: "javadoc", key: "javadoc = true", built: true, plans: ":java:javadoc"},
		{name: "war", table: "[java.war]\nwebapp = \"src/main/webapp\"", built: true, plans: ":java:war"},
		{name: "oci image", table: "[java.image]\nbase = \"eclipse-temurin:25-jre\"", built: true},
		// What only the tests miss is said when they run (a build runs them), never by a verb
		// that runs none.
		{name: "node", key: "node = 24", built: true, says: "built without node"},
		{name: "node without tests", verb: "compile", key: "node = 24", built: true},
		// [deny] is checked by jk deny, never by a build (as under jk): no warning at all.
		{name: "deny", table: "[java.deny.licenses]\nallow = [\"Apache-2.0\"]", built: true},
		// A front end beside the JVM sources that no node member builds: an error, never a jar
		// without it beside a green build.
		{name: "node front end", key: "node = 24", file: "package.json", says: "not built: the front end"},
		{name: "jlink", table: "[java.jlink]\nmodules = [\"java.base\"]", built: true, plans: ":java:jlink"},
		// A module's build-logic scripts run, one action each (e2e TestJavaBuildLogic); a Kotlin
		// one plans without fetching (its host is provisioned when it runs). A project's guard
		// stem runs under jk test -g only (e2e TestJavaBuildLogicRoot): a build plans the module.
		{name: "build logic", file: ".jk/scripts/after-resources.kts", built: true, plans: ":java:logic:after-resources"},
		{name: "guard script", file: ".jk/scripts/guard.groovy", built: true, root: true},
		{name: "plain java", built: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.offline && os.Getenv("JK_PACK_JAVA_NETWORK") == "1" {
				t.Skip("the compiler resolves with the network")
			}
			if c.network && os.Getenv("JK_PACK_JAVA_NETWORK") != "1" {
				t.Skip("JK_PACK_JAVA_NETWORK=1: the case fetches what the seed lacks")
			}
			if c.name == "spring boot aot" && os.Getenv("JK_PACK_JAVA_NETWORK") != "1" {
				// Boot's BOM, the JUnit it pins and its loader are not in the seed (the owner's
				// ~/.m2 holds the loader without its POM); offline this case only passed by
				// reaching Maven Central, which offline no longer does.
				t.Skip("JK_PACK_JAVA_NETWORK=1: Spring Boot's BOM and loader are not seeded")
			}
			id := strings.ReplaceAll(c.name, " ", "-")
			dir := filepath.Join(root, id)
			fixtureIn(t, dir)
			toml := strings.Replace(fixtureToml, `name = "app"`, `name = "`+id+`"`, 1)
			if c.key != "" {
				toml = strings.Replace(toml, "group = \"com.example\"\n", "group = \"com.example\"\n"+c.key+"\n", 1)
			}
			if c.table != "" {
				toml += "\n" + c.table + "\n"
			}
			write(t, filepath.Join(dir, "jk.toml"), toml)
			if c.file != "" {
				write(t, filepath.Join(dir, c.file), "package demo\n")
			}
			member, m := pack.Member{ID: id, Dir: dir, Pack: "java", Tables: tables}, b.m
			if c.root {
				rb := newBuilder(t, f, dir)
				member, m, id = rb.member, rb.m, rb.member.ID
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			verb := c.verb
			if verb == "" {
				verb = "build"
			}
			plan, err := m.Plan(ctx, pack.PlanRequest{Verb: verb, Members: []pack.Member{member}, ResolveMode: protocol.ResolveLock})
			var pe *pack.PlanError
			if errors.As(err, &pe) && !c.built {
				// A battery's table jk's model refuses outright (no plugin is installed in the
				// pack): the read fails, naming the battery as not built.
				for _, dg := range pe.Diagnostics {
					if dg.Code == "java:unsupported" && strings.Contains(dg.Message, c.says) {
						return
					}
				}
				t.Fatalf("plan error %v, want a java:unsupported diagnostic with %q", pe.Diagnostics, c.says)
			}
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			if !c.built {
				t.Fatalf("a member planned nothing and the plan has no error: %+v", plan.Diagnostics)
			}
			actions, planned := 0, false
			for _, a := range plan.Actions {
				if a.Member == id {
					actions++
					planned = planned || (c.plans != "" && strings.HasSuffix(a.ID, c.plans))
					if c.lacks != "" && strings.HasSuffix(a.ID, c.lacks) {
						t.Errorf("%s planned %s", verb, a.ID)
					}
				}
			}
			if c.plans != "" && !planned {
				t.Errorf("no %s action planned", c.plans)
			}
			if c.built != (actions > 0) {
				var ids []string
				for _, a := range plan.Actions {
					ids = append(ids, a.ID)
				}
				t.Errorf("planned %d actions, want built=%v: %v", actions, c.built, ids)
			}
			var said []string
			for _, dg := range plan.Diagnostics {
				if dg.Code == "java:unsupported" {
					said = append(said, dg.Message)
					if strings.Contains(dg.Message, c.says) && c.fails != (dg.Severity == "error") {
						t.Errorf("%q has severity %s, want error=%v", dg.Message, dg.Severity, c.fails)
					}
				}
			}
			if c.says == "" {
				if len(said) > 0 {
					t.Errorf("warned %q for a plain Java module", said)
				}
				return
			}
			found := false
			for _, s := range said {
				if strings.Contains(s, c.says) {
					found = true
				}
			}
			if !found {
				t.Errorf("warnings %q, want one with %q", said, c.says)
			}
		})
	}
}
