// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.guard.eval.FixtureCheck;
import cc.jumpkick.guard.eval.GuardSuites;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.Callable;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Fixtures compile once per owning module, are judged per rule, and a second run is a cache hit. */
class GuardFixturesTest {

    private static void project(Path root) throws IOException {
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"m\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\njdk = { version = \"25\" }\n");
        Files.writeString(root.resolve("jk-guards.toml"), """
                [guards.no-sysprop]
                kind       = "forbid"
                signatures = ["java.lang.System#getProperty"]
                instead    = "EnvValues"
                fixture    = "guard-fixtures/no-sysprop"
                why        = "w"

                [guards.no-exit]
                kind       = "forbid"
                signatures = ["java.lang.System#exit"]
                instead    = "Exit"
                fixture    = "guard-fixtures/no-exit"
                why        = "w"

                [guards.silent]
                kind       = "forbid"
                signatures = ["java.lang.Runtime#halt"]
                instead    = "Exit"
                fixture    = "guard-fixtures/silent"
                why        = "w"

                [guards.wide]
                kind       = "forbid"
                signatures = ["java.lang.String#trim"]
                instead    = "strip"
                fixture    = "guard-fixtures/wide"
                why        = "w"
                """);
        fixture(
                root,
                "no-sysprop",
                "class Bad { String x = System.getProperty(\"os.name\"); }",
                "class Ok { String x = \"linux\"; }");
        fixture(root, "no-exit", "class Bad { void f() { System.exit(1); } }", null);
        fixture(root, "silent", "class Bad { void f() { System.exit(1); } }", null); // never calls Runtime.halt
        fixture(
                root,
                "wide",
                "class Bad { String f(String s) { return s.trim(); } }",
                "class Ok { String f(String s) { return s.trim(); } }");
    }

    private static void fixture(Path root, String id, String bad, @Nullable String ok) throws IOException {
        Path dir = Files.createDirectories(root.resolve("guard-fixtures").resolve(id));
        String pkg = "package fx." + id.replace('-', '_') + ";\n";
        Files.writeString(dir.resolve("Bad.java"), pkg + bad + "\n");
        if (ok != null) Files.writeString(dir.resolve("Ok.java"), pkg + ok + "\n");
    }

    @Test
    void one_javac_per_module_and_a_verdict_per_rule(@TempDir Path root, @TempDir Path store) throws Exception {
        project(root);
        int before = GuardFixtures.COMPILES.get();
        GuardFixtures.Result r = GuardFixtures.run(root, new Cas(store));
        assertThat(r.loadErrors()).isEmpty();
        assertThat(GuardFixtures.COMPILES.get() - before)
                .as("four rules, one owning module, one javac")
                .isEqualTo(1);
        assertThat(r.verdicts())
                .extracting(FixtureCheck.Verdict::id)
                .containsExactly("no-exit", "no-sysprop", "silent", "wide");
        assertThat(r.verdicts())
                .extracting(FixtureCheck.Verdict::outcome)
                .containsExactly("bites", "bites", "Bad silent", "Ok fires");
        assertThat(r.ok()).isFalse();
        assertThat(r.failures()).isEqualTo(2);
        assertThat(r.text())
                .contains("no-sysprop  bites")
                .contains("silent      Bad silent")
                .contains("wide        Ok fires")
                .contains("4 fixtures, 2 not proven");

        GuardFixtures.Result again = GuardFixtures.run(root, new Cas(store));
        assertThat(GuardFixtures.COMPILES.get() - before)
                .as("unchanged fixtures: no second javac")
                .isEqualTo(1);
        assertThat(again.verdicts()).hasSize(4);

        Files.writeString(
                root.resolve("guard-fixtures/silent/Bad.java"),
                "package fx.silent;\nclass Bad { void f() { Runtime.getRuntime().halt(1); } }\n");
        GuardFixtures.Result fixed = GuardFixtures.run(root, new Cas(store));
        assertThat(GuardFixtures.COMPILES.get() - before)
                .as("a changed fixture recompiles once")
                .isEqualTo(2);
        assertThat(fixed.verdicts().stream()
                        .filter(v -> v.id().equals("silent"))
                        .findFirst()
                        .orElseThrow()
                        .outcome())
                .isEqualTo("bites");
    }

    @Test
    void parallel_verdicts_keep_submission_order_and_carry_the_session() throws Exception {
        List<Callable<FixtureCheck.Verdict>> jobs = new ArrayList<>();
        for (int n = 0; n < 12; n++) {
            String id = "case-" + n;
            long pause = 12 - n;
            jobs.add(() -> {
                Thread.sleep(pause);
                return new FixtureCheck.Verdict(id, SessionContext.current().lanesOnly() ? "bites" : "no session", "");
            });
        }
        List<FixtureCheck.Verdict> out =
                SessionContext.where(SessionContext.current().withLanesOnly(true), () -> GuardFixtures.parallel(jobs));
        assertThat(out)
                .extracting(FixtureCheck.Verdict::id)
                .containsExactly(
                        "case-0", "case-1", "case-2", "case-3", "case-4", "case-5", "case-6", "case-7", "case-8",
                        "case-9", "case-10", "case-11");
        assertThat(out).extracting(FixtureCheck.Verdict::outcome).containsOnly("bites");
    }

    @Test
    void a_case_that_throws_fails_the_run() {
        List<Callable<FixtureCheck.Verdict>> jobs = List.of(() -> new FixtureCheck.Verdict("a", "bites", ""), () -> {
            throw new IOException("fork died");
        });
        assertThatThrownBy(() -> GuardFixtures.parallel(jobs))
                .isInstanceOf(IOException.class)
                .hasMessage("fork died");
    }

    @Test
    void the_key_moves_with_a_fixture_and_stays_put_without_one(@TempDir Path root, @TempDir Path store)
            throws Exception {
        project(root);
        Cas cas = new Cas(store);
        List<String> first = GuardFixtures.keyTokens(root, cas);
        assertThat(first).isNotNull().isEqualTo(GuardFixtures.keyTokens(root, cas));
        Files.writeString(root.resolve("guard-fixtures/wide/Ok.java"), "package fx.wide;\nclass Ok {}\n");
        assertThat(GuardFixtures.keyTokens(root, cas)).isNotEqualTo(first);
    }

    /**
     * The owning module's classes key the proof by their ABI: a method body edited in the module
     * leaves the key where it was, a signature added moves it.
     */
    @Test
    void the_key_holds_across_a_body_edit_in_the_owning_module(@TempDir Path root, @TempDir Path store)
            throws Exception {
        project(root);
        Cas cas = new Cas(store);
        compileDep(root, "public class Dep { public int f() { return 1; } }");
        List<String> first = GuardFixtures.keyTokens(root, cas);
        compileDep(root, "public class Dep { public int f() { return 2 + Integer.parseInt(\"3\"); } }");
        assertThat(GuardFixtures.keyTokens(root, cas))
                .as("a body edit leaves the key")
                .isEqualTo(first);
        compileDep(root, "public class Dep { public int f() { return 1; } public int g() { return 0; } }");
        assertThat(GuardFixtures.keyTokens(root, cas))
                .as("a new signature moves the key")
                .isNotEqualTo(first);
    }

    private static void compileDep(Path root, String source) throws IOException {
        Path src = Files.createDirectories(root.resolve("dep-src"));
        Path file = Files.writeString(src.resolve("Dep.java"), source);
        Path classes = BuildLayout.classesDir(root);
        Files.createDirectories(classes);
        int exit = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler())
                .run(null, null, null, "-d", classes.toString(), file.toString());
        assertThat(exit).isZero();
    }

    /**
     * The compile key names classpath entries by ABI. The owning module's classes dir keeps its
     * path across builds, so a path-keyed entry would reuse fixtures compiled against a signature
     * that is gone; a bytes-keyed one would recompile them on every method body edited in it.
     */
    @Test
    void the_fixtures_recompile_on_a_classpath_signature_change_alone(@TempDir Path root) throws Exception {
        Path src = Files.createDirectories(root.resolve("fx"));
        Path ok = Files.writeString(src.resolve("Ok.java"), "class Ok {}\n");
        Path moduleClasses = Files.createDirectories(root.resolve("target/classes/main"));
        compileInto(root, moduleClasses, "public class Dep { public int f() { return 1; } }");
        Path out = root.resolve("target/jk-guards/fixtures/classes");
        int before = GuardFixtures.COMPILES.get();

        assertThat(GuardFixtures.compile(List.of(ok), List.of(moduleClasses), out))
                .isNull();
        assertThat(GuardFixtures.compile(List.of(ok), List.of(moduleClasses), out))
                .isNull();
        assertThat(GuardFixtures.COMPILES.get() - before)
                .as("same sources, same classpath: one javac")
                .isEqualTo(1);

        compileInto(root, moduleClasses, "public class Dep { public int f() { return 2 + Integer.parseInt(\"3\"); } }");
        assertThat(GuardFixtures.compile(List.of(ok), List.of(moduleClasses), out))
                .isNull();
        assertThat(GuardFixtures.COMPILES.get() - before)
                .as("a body edit on the classpath leaves the compiled fixtures")
                .isEqualTo(1);

        compileInto(
                root, moduleClasses, "public class Dep { public int f() { return 1; } public int g() { return 0; } }");
        assertThat(GuardFixtures.compile(List.of(ok), List.of(moduleClasses), out))
                .isNull();
        assertThat(GuardFixtures.COMPILES.get() - before)
                .as("the same path holding a new signature is a different classpath")
                .isEqualTo(2);
    }

    private static void compileInto(Path root, Path classes, String source) throws IOException {
        Path src = Files.createDirectories(root.resolve("dep-src"));
        Path file = Files.writeString(src.resolve("Dep.java"), source);
        int exit = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler())
                .run(null, null, null, "-d", classes.toString(), file.toString());
        assertThat(exit).isZero();
    }

    /** Break a fixture, then revert it: the reverted sources compile again rather than trust the emptied dir. */
    @Test
    void a_failed_compile_does_not_leave_the_last_good_key_behind(@TempDir Path root) throws Exception {
        Path src = Files.createDirectories(root.resolve("fx"));
        Path ok = Files.writeString(src.resolve("Ok.java"), "class Ok {}\n");
        Path out = root.resolve("target/jk-guards/fixtures/classes");
        assertThat(GuardFixtures.compile(List.of(ok), List.of(), out)).isNull();

        Files.writeString(ok, "class Ok {\n");
        assertThat(GuardFixtures.compile(List.of(ok), List.of(), out)).isNotNull();

        Files.writeString(ok, "class Ok {}\n");
        assertThat(GuardFixtures.compile(List.of(ok), List.of(), out)).isNull();
        assertThat(out.resolve("Ok.class"))
                .as("the reverted fixture's class is there to load")
                .exists();
    }

    /** A tree case is the suite's text view rooted at the case; a TOML rule has no suite to fork, so it is judged over files only. */
    @Test
    void a_tree_fixture_on_a_toml_rule_is_an_error_and_compiles_nothing(@TempDir Path root, @TempDir Path store)
            throws Exception {
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"m\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\njdk = { version = \"25\" }\n");
        Files.writeString(root.resolve("jk-guards.toml"), """
                [guards.no-exit]
                kind       = "forbid"
                signatures = ["java.lang.System#exit"]
                instead    = "Exit"
                fixture    = "guard-fixtures/no-exit"
                why        = "w"
                """);
        Path bad = Files.createDirectories(root.resolve("guard-fixtures/no-exit/Bad-tree"));
        Files.writeString(bad.resolve("Bad.java"), "class Bad { void f() { System.exit(1); } }\n");
        int before = GuardFixtures.COMPILES.get();
        GuardFixtures.Result r = GuardFixtures.run(root, new Cas(store));
        assertThat(r.verdicts()).singleElement().satisfies(v -> {
            assertThat(v.outcome()).isEqualTo("error");
            assertThat(v.note()).contains("a tree fixture needs a guard test");
        });
        assertThat(GuardFixtures.COMPILES.get()).isEqualTo(before);
    }

    /** The verb judges from the compiled suite; a suite with no compiled index is named, not reported as "no fixtures". */
    @Test
    void a_guard_suite_without_its_compiled_index_is_named(@TempDir Path root, @TempDir Path store) throws Exception {
        Files.writeString(
                root.resolve("jk.toml"), "name = \"m\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\nversion = 25\n");
        Files.writeString(
                root.resolve("jk-guards.toml"),
                "[guards.a]\nkind = \"text\"\npattern = \"x\"\ninstead = \"y\"\nwhy = \"w\"\n");
        Path suite = Files.createDirectories(root.resolve("src/guard/java/g"));
        Files.writeString(suite.resolve("Rules.java"), "package g;\nfinal class Rules {}\n");
        int before = GuardFixtures.COMPILES.get();
        GuardFixtures.Result r = GuardFixtures.run(root, new Cas(store));
        assertThat(r.loadErrors()).singleElement().satisfies(e -> assertThat(e)
                .contains("the workspace root declares a guard suite")
                .contains("target/incremental/guard-guard.idx is missing")
                .contains("compiled to no classes")
                .doesNotContain("run `jk guard`"));
        assertThat(r.ok()).isFalse();
        assertThat(r.text()).startsWith("load error  ");
        assertThat(GuardFixtures.COMPILES.get()).isEqualTo(before);
    }

    @Test
    void load_errors_are_all_listed_and_nothing_compiles(@TempDir Path root, @TempDir Path store) throws Exception {
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"m\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\njdk = { version = \"25\" }\n");
        Files.writeString(
                root.resolve("jk-guards.toml"),
                "[guards.a]\nkind = \"forbid\"\nwhy = \"w\"\n\n[guards.b]\nkind = \"nope\"\nwhy = \"w\"\n");
        int before = GuardFixtures.COMPILES.get();
        GuardFixtures.Result r = GuardFixtures.run(root, new Cas(store));
        assertThat(r.loadErrors()).hasSizeGreaterThanOrEqualTo(2);
        assertThat(r.failures()).isEqualTo(r.loadErrors().size());
        assertThat(r.text()).startsWith("load error  ");
        assertThat(GuardFixtures.COMPILES.get()).isEqualTo(before);
        Files.writeString(
                root.resolve("jk-guards.toml"),
                "[guards.a]\nkind = \"text\"\npattern = \"x\"\ninstead = \"y\"\nwhy = \"w\"\n");
        assertThat(GuardFixtures.run(root, new Cas(store)).text()).startsWith("no fixtures");
    }

    @Test
    void a_suite_guards_fixture_keys_the_digest_before_anything_is_compiled(@TempDir Path root) throws Exception {
        Files.writeString(
                root.resolve("jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n");
        Path suite = Files.createDirectories(root.resolve("src/guard/java/g")).resolve("Rules.java");
        Files.writeString(suite, """
                package g;
                class Rules {
                    @Guard(id = "no-exit")
                    @Fixture("fixtures/no-exit")
                    void noExit() {}
                }
                """);
        Path bad = Files.createDirectories(root.resolve("fixtures/no-exit/bad")).resolve("Bad.java");
        Files.writeString(bad, "class Bad {}");
        String before = GuardFixtures.digest(root);

        Files.writeString(bad, "class Bad { void f() { System.exit(1); } }");

        assertThat(GuardFixtures.digest(root))
                .as("no target dir anywhere: the suite's fixture is read from its source")
                .isNotEqualTo(before);
    }

    @Test
    void a_pack_the_build_unpacks_leaves_the_digest_as_it_was_before_the_first_build(@TempDir Path root)
            throws Exception {
        Files.writeString(
                root.resolve("jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"g\"\nversion = 25\n");
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), """
                [guards]
                extends = ["com.acme:house-rules:2.0.0"]

                [guards.no-todo]
                kind    = "text"
                pattern = "TODO"
                hit     = "TODO"
                instead = "file a ticket"
                why     = "todo rots"
                fixture = "guard-fixtures/no-todo"
                """);
        Files.createDirectories(root.resolve("guard-fixtures/no-todo/bad"));
        Path todo = Files.writeString(root.resolve("guard-fixtures/no-todo/bad/Todo.java"), "// TODO\n");
        String before = GuardFixtures.digest(root);

        // What the first build does: unpack the pinned pack, its fixtures beside its fragment, under target/.
        Path pack = GuardPacks.unpackedDir(
                root, Objects.requireNonNull(GuardPacks.Coordinate.parse("com.acme:house-rules:2.0.0")));
        Files.createDirectories(pack.resolve("guard-fixtures/no-system-out"));
        Files.writeString(GuardPacks.fragment(pack), """
                [guards.no-system-out]
                kind       = "forbid"
                signatures = ["java.lang.System#out"]
                instead    = "a logger"
                why        = "stdout is not a log"
                fixture    = "guard-fixtures/no-system-out"
                """);
        Files.writeString(pack.resolve("guard-fixtures/no-system-out/Bad.java"), "class Bad {}\n");

        assertThat(GuardRules.load(root, GuardsConfig.ABSENT).rules().ids()).contains("no-system-out");
        assertThat(GuardFixtures.digest(root))
                .as("the preflight memo of a first build is taken before the pack is unpacked")
                .isEqualTo(before);
        Files.writeString(todo, "// TODO: more\n");
        assertThat(GuardFixtures.digest(root))
                .as("the root rule's own fixture still keys it")
                .isNotEqualTo(before);
    }

    /** A rule edited and its suite recompiled: the guards read are the ones the classes declare now. */
    @Test
    void an_index_older_than_the_compiled_suite_is_rebuilt_before_its_guards_are_read(
            @TempDir Path root, @TempDir Path src) throws Exception {
        Files.writeString(
                root.resolve("jk.toml"), "name = \"m\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\nversion = 25\n");
        Path classes = BuildLayout.guardClassesDir(root);
        compileSuite(src, classes, "first");
        FactsIndexing.ensure(classes, FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root), "guard"));
        assertThat(GuardSuites.declaredAcrossWorkspace(root)).containsOnlyKeys("first");

        compileSuite(src, classes, "second");
        GuardFixtures.indexSuites(root);

        assertThat(GuardSuites.declaredAcrossWorkspace(root)).containsOnlyKeys("second");
    }

    private static void compileSuite(Path src, Path out, String id) throws IOException {
        Path file = Files.createDirectories(src.resolve("fx")).resolve("Rules.java");
        Files.writeString(file, """
                package fx;

                import cc.jumpkick.guard.api.Guard;
                import cc.jumpkick.guard.api.GuardSuite;
                import cc.jumpkick.guard.api.Violations;

                @GuardSuite
                final class Rules {
                    @Guard(id = "%s", why = "a rule the suite declares")
                    void rule(Violations v) {
                        v.population(1);
                    }
                }
                """.formatted(id));
        Files.createDirectories(out);
        int rc = ToolProvider.getSystemJavaCompiler()
                .run(
                        null,
                        null,
                        null,
                        "-d",
                        out.toString(),
                        "-cp",
                        System.getProperty("java.class.path"),
                        file.toString());
        assertThat(rc).as("javac").isZero();
    }
}
