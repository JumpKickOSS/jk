// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ManagedOverride;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.function.BiConsumer;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.ValueSource;

/** An imported pin below what the graph needs is raised where it is written; a project that locks is left alone. */
class ImportPinsTest {

    @TempDir
    Path dir;

    private int solves;

    /** What each member's POM declares, in its order. */
    private Map<String, List<String>> declared = Map.of();

    @BeforeEach
    void repository() throws Exception {
        // What the lock adds to run tests.
        ResolutionsTest.put(
                dir.resolve("repo"), "org.junit.jupiter", "junit-jupiter", "6.1.0", List.of(), List.of(), "jar", null);
        ResolutionsTest.put(
                dir.resolve("repo"),
                "org.junit.platform",
                "junit-platform-launcher",
                "6.1.0",
                List.of(),
                List.of(),
                "jar",
                null);
        publish("leaf", "1.0");
        publish("leaf", "1.5");
        publish("leaf", "2.0");
        publish("middle", "1.0", "org.demo:leaf:2.0");
        publish("deep", "1.0", "org.demo:middle:1.0");
        publish("half", "1.0", "org.demo:leaf:1.5");
        publish("closed", "1.0", "org.demo:leaf:[1.0]");
    }

    private void publish(String artifact, String version, String... deps) throws Exception {
        ResolutionsTest.put(dir.resolve("repo"), "org.demo", artifact, version, List.of(deps), List.of(), "jar", null);
    }

    private List<String> raise(Path root, ManagedOverride... overrides) throws Exception {
        RepoGroup.clearProcessFetchCache();
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "fx",
                dir.resolve("repo").toUri(),
                new Http(),
                new Cas(dir.resolve("cas")),
                RepoCredential.ANONYMOUS,
                false));
        return over(repos, (member, lock) -> solves++).raise(root, List.of(overrides), declared, ImportProgress.NONE);
    }

    /** The import's pins, each member solved from {@code repos} and told to {@code solved}. */
    static ImportPins over(RepoGroup repos, BiConsumer<String, Lockfile> solved) {
        return new ImportPins(members -> {
            Resolutions resolutions = new Resolutions(members);
            return new ImportPins.Solves() {
                @Override
                public Lockfile solve(Members.Member m, boolean floors) throws Exception {
                    WorkspaceMerge.Applied applied = resolutions.applied(m);
                    Lockfile lock = MemberSolve.orchestrator(
                                    repos,
                                    m,
                                    applied,
                                    resolutions.siblingModules(m),
                                    MemberSolve.settings(applied.manifest(), m.dir()),
                                    LanguageRuntimeInject.ToolVersions.NONE)
                            .withPinsAsFloors(floors)
                            .lock(applied.manifest());
                    solved.accept(m.id(), lock);
                    return lock;
                }

                @Override
                public RepoGroup repositories(Members.Member m) {
                    return repos;
                }
            };
        });
    }

    private Path manifest(String at, String tables) throws Exception {
        Path d = Files.createDirectories(dir.resolve("p").resolve(at).normalize());
        String name = at.equals(".") ? "root" : at;
        return Files.writeString(
                d.resolve("jk.toml"),
                "name = \"" + name + "\"\nversion = \"1\"\n\n[java]\nversion = 25\ngroup = \"x\"\n\n" + tables);
    }

    /** A front end's files are on a class path by a dependency on it, and no repository is asked for it. */
    @Test
    void a_dependency_on_a_front_end_is_none_a_solve_looks_for() throws Exception {
        manifest(".", "[workspace]\nmembers = [\"app\", \"ui\"]\n");
        manifest("app", "[java.dependencies]\nui.workspace = true\nmiddle = \"org.demo:middle:1.0\"\n");
        Files.writeString(
                Files.createDirectories(dir.resolve("p/ui")).resolve("jk.toml"),
                "name     = \"ui\"\nversion  = \"1\"\npack     = \"node\"\n\n[node]\nversion = \"=22.12.0\"\n");

        assertThat(raise(dir.resolve("p"))).isEmpty();
    }

    /** HikariCP pins commons-compress 1.27.1 and a library three steps down asks for 1.28.0. */
    @ParameterizedTest
    @CsvSource({
        "middle, dependencies, dependencies",
        "deep, dependencies, dependencies",
        "deep, test-dependencies, test-dependencies",
        "deep, provided-dependencies, dependencies",
    })
    void a_pin_below_what_the_graph_needs_is_raised_and_said(String by, String byTable, String table) throws Exception {
        String other = by + " = \"org.demo:" + by + ":1.0\"\n";
        String leaf = "leaf = \"org.demo:leaf:1.0\"\n";
        Path toml = manifest(
                ".",
                byTable.equals(table)
                        ? "[java." + table + "]\n" + other + leaf
                        : "[java." + byTable + "]\n" + other + "\n[java." + table + "]\n" + leaf);

        assertThat(raise(toml.getParent()))
                .containsExactly("org.demo:leaf 1.0 raised to 2.0: org.demo:middle 1.0 needs it. Maven runs on the"
                        + " older one, jk on the highest that is asked for");
        assertThat(Files.readString(toml))
                .contains("leaf = \"org.demo:leaf:2.0\"")
                .contains(other);
        assertThat(raise(toml.getParent())).as("it locks now").isEmpty();
    }

    @Test
    void a_project_that_locks_is_solved_once_and_left_alone() throws Exception {
        Path toml = manifest(
                ".",
                "[java.dependencies]\nleaf = \"org.demo:leaf:1.0\" # kept\n"
                        + "middle = { group = \"org.demo\", version = \"1.0\", exclude = [\"org.demo:leaf\"] }\n");
        String before = Files.readString(toml);

        assertThat(raise(toml.getParent())).isEmpty();
        assertThat(Files.readString(toml)).isEqualTo(before);
        assertThat(solves).isEqualTo(1);
    }

    /** A version the workspace shares rises once, to what the member that needs most asks for. */
    @Test
    void a_shared_version_and_a_members_own_are_raised_where_they_are_written() throws Exception {
        Path root = manifest(
                ".",
                "[workspace]\nmembers = [\"one\", \"two\", \"three\", \"web\"]\n\n"
                        + "[workspace.java.dependencies]\nleaf = \"org.demo:leaf:1.0\"\n");
        Path one = manifest("one", "[java.dependencies]\nhalf = \"org.demo:half:1.0\"\nleaf.workspace = true\n");
        manifest("two", "[java.dependencies]\ndeep = \"org.demo:deep:1.0\"\nleaf.workspace = true\n");
        Path three =
                manifest("three", "[java.dependencies]\nhalf = \"org.demo:half:1.0\"\nleaf = \"org.demo:leaf:1.0\"\n");
        Files.createDirectories(dir.resolve("p/web"));
        Files.writeString(dir.resolve("p/web/jk.toml"), "name = \"web\"\npack = \"node\"\n");
        String before = Files.readString(one);

        assertThat(raise(root.getParent()))
                .satisfiesExactlyInAnyOrder(
                        l -> assertThat(l).startsWith("org.demo:leaf 1.0 raised to 2.0: org.demo:middle 1.0 needs it."),
                        l -> assertThat(l)
                                .startsWith("org.demo:leaf 1.0 raised to 1.5 in three: org.demo:half 1.0 needs it."));
        assertThat(Files.readString(root)).contains("leaf = \"org.demo:leaf:2.0\"");
        assertThat(Files.readString(one)).isEqualTo(before);
        assertThat(Files.readString(three)).contains("leaf = \"org.demo:leaf:1.5\"");
    }

    @Test
    void what_no_raise_settles_is_said_and_nothing_changes() throws Exception {
        Path toml = manifest(
                ".", "[java.dependencies]\nclosed = \"org.demo:closed:1.0\"\nmiddle = \"org.demo:middle:1.0\"\n");
        String before = Files.readString(toml);

        assertThat(raise(toml.getParent()))
                .singleElement()
                .asString()
                .startsWith("root: jk lock will find no versions that fit, change them in jk.toml: org.demo:")
                .contains("org.demo:closed 1.0 depends on org.demo:leaf")
                .doesNotContain("\n");
        assertThat(Files.readString(toml)).isEqualTo(before);
    }

    /**
     * spring-framework-petclinic: mockito-junit-jupiter among the program's dependencies brings
     * mockito-core, which the POM declares for the tests. Maven then has it in no war.
     */
    @Test
    void what_the_pom_declares_for_the_tests_is_excluded_from_what_brings_it() throws Exception {
        Path toml = manifest(
                ".",
                "[java.dependencies]\nmiddle = \"org.demo:middle:1.0\"\nhalf = \"org.demo:half:1.0\"\n\n"
                        + "[java.test-dependencies]\nleaf = \"org.demo:leaf:2.0\"\n");

        assertThat(raise(toml.getParent()))
                .containsExactlyInAnyOrder(
                        "root: half excludes org.demo:leaf, which the POM declares for the tests: Maven then ships none"
                                + " of it, whatever brings it",
                        "root: middle excludes org.demo:leaf, which the POM declares for the tests: Maven then ships"
                                + " none of it, whatever brings it");
        assertThat(Files.readString(toml))
                .contains("middle = { group = \"org.demo\", version = \"1.0\", exclude = [\"org.demo:leaf\"] }")
                .contains("leaf = \"org.demo:leaf:2.0\"");
        assertThat(raise(toml.getParent())).as("nothing is left to exclude").isEmpty();
    }

    /**
     * A library's test-jar and its classified jars are artifacts of their own to Maven: declared for the
     * tests, they take no main jar out of the program (log4j-slf4j-impl beside log4j-core's test-jar).
     */
    @ParameterizedTest
    @ValueSource(strings = {"kind = \"tests\"", "classifier = \"linux\""})
    void another_jar_of_the_library_declared_for_the_tests_excludes_nothing(String jar) throws Exception {
        classified("leaf", "2.0", jar.contains("tests") ? "tests" : "linux");
        Path toml = manifest(
                ".",
                "[java.dependencies]\nmiddle = \"org.demo:middle:1.0\"\n\n[java.test-dependencies]\n"
                        + "leaf-other = { group = \"org.demo\", name = \"leaf\", version = \"2.0\", " + jar + " }\n");
        String before = Files.readString(toml);

        assertThat(raise(toml.getParent())).isEmpty();
        assertThat(Files.readString(toml)).isEqualTo(before);
    }

    /** The main jar declared for the tests beside a classified one the program declares: still the tests' alone. */
    @Test
    void the_main_jar_is_the_tests_alone_whatever_other_jar_the_program_declares() throws Exception {
        classified("leaf", "2.0", "linux");
        Path toml = manifest(
                ".",
                "[java.dependencies]\nmiddle = \"org.demo:middle:1.0\"\n"
                        + "leaf-linux = { group = \"org.demo\", name = \"leaf\", version = \"2.0\", classifier = \"linux\" }\n\n"
                        + "[java.test-dependencies]\nleaf = \"org.demo:leaf:2.0\"\n");

        assertThat(raise(toml.getParent()))
                .singleElement()
                .asString()
                .startsWith("root: middle excludes org.demo:leaf, which the POM declares for the tests");
    }

    /** An exclusion takes every jar of a library: none is written where that would take one the program ships. */
    @Test
    void a_library_brought_in_two_jars_of_which_the_tests_declare_one_is_said() throws Exception {
        classified("leaf", "2.0", "linux");
        publish("native", "1.0", "org.demo:leaf:2.0", "org.demo:leaf:2.0:linux");
        Path toml = manifest(
                ".",
                "[java.dependencies]\nnative = \"org.demo:native:1.0\"\n\n"
                        + "[java.test-dependencies]\nleaf = \"org.demo:leaf:2.0\"\n");
        String before = Files.readString(toml);

        assertThat(raise(toml.getParent()))
                .singleElement()
                .asString()
                .startsWith("root: native brings org.demo:leaf in more than one jar");
        assertThat(Files.readString(toml)).isEqualTo(before);
    }

    private void classified(String artifact, String version, String classifier) throws Exception {
        Path at = dir.resolve("repo/org/demo").resolve(artifact).resolve(version);
        Files.copy(
                at.resolve(artifact + "-" + version + ".jar"),
                at.resolve(artifact + "-" + version + "-" + classifier + ".jar"));
    }

    /**
     * Boot's starters: web excludes the logging starter, and log4j2, validation or the tests' starter
     * brings the base starter again. Maven takes the base starter from what is declared first, so
     * what web excludes is out in every order that has web first, and in where another is first.
     */
    @ParameterizedTest
    @CsvSource({
        "'web,other', dependencies, true, false",
        "'other,web', dependencies, false, false",
        "'web,other', test-dependencies, false, false",
        "'other,web', test-dependencies, false, true",
    })
    void what_the_pom_excludes_is_excluded_from_all_that_brings_it_where_maven_has_none(
            String order, String table, boolean written, boolean said) throws Exception {
        publish("logging", "1.0");
        publish("base", "1.0", "org.demo:logging:1.0");
        publish("web", "1.0", "org.demo:base:1.0");
        publish("other", "1.0", "org.demo:base:1.0");
        String web = "web = { group = \"org.demo\", version = \"1.0\", exclude = [\"org.demo:logging\"] }\n";
        String other = "other = \"org.demo:other:1.0\"\n";
        Path toml = manifest(
                ".",
                table.equals("dependencies")
                        ? "[java.dependencies]\n" + other + web
                        : "[java.dependencies]\n" + web + "\n[java.test-dependencies]\n" + other);
        declared = Map.of(
                ".", Arrays.stream(order.split(",")).map(a -> "org.demo:" + a).toList());

        List<String> lines = raise(toml.getParent());

        if (written)
            assertThat(lines)
                    .containsExactly(
                            "root: other excludes org.demo:logging, which the POM excludes from what Maven takes"
                                    + " first: Maven then has none of it, whatever else brings it");
        else if (said)
            assertThat(lines).singleElement().asString().startsWith("root: Maven has org.demo:logging, which it meets");
        else assertThat(lines).isEmpty();
        assertThat(Files.readString(toml)
                        .contains("other = { group = \"org.demo\", version = \"1.0\", exclude = ["
                                + "\"org.demo:logging\"] }"))
                .isEqualTo(written);
        assertThat(raise(toml.getParent())).as("nothing is left to exclude").hasSize(said ? 1 : 0);
    }

    /** The same through a member: it is settled first, and what uses it needs no exclusion of its own. */
    @Test
    void what_a_member_excludes_is_settled_in_the_member() throws Exception {
        publish("logging", "1.0");
        publish("base", "1.0", "org.demo:logging:1.0");
        publish("web", "1.0", "org.demo:base:1.0");
        publish("other", "1.0", "org.demo:base:1.0");
        Path root =
                manifest(".", "[workspace]\nmembers = [\"app\", \"core\"]\n").getParent();
        Path app = manifest("app", "[java.dependencies]\ncore.workspace = true\nother = \"org.demo:other:1.0\"\n");
        Path core = manifest(
                "core",
                "[java.dependencies]\nother = \"org.demo:other:1.0\"\n"
                        + "web = { group = \"org.demo\", version = \"1.0\", exclude = [\"org.demo:logging\"] }\n");
        declared =
                Map.of("core", List.of("org.demo:web", "org.demo:other"), "app", List.of("x:core", "org.demo:other"));

        assertThat(raise(root)).singleElement().asString().startsWith("core: other excludes org.demo:logging");
        assertThat(Files.readString(core)).contains("exclude = [\"org.demo:logging\"] }\nweb");
        assertThat(Files.readString(app))
                .as("app's own other is one step away, and brings it in Maven too")
                .doesNotContain("exclude");
    }

    /** eladmin: the workspace leaves a library out below another, and a module's pin is too low. */
    @Test
    void a_managed_entry_that_only_excludes_is_no_pin_to_raise() throws Exception {
        String entry = "leaf = { group = \"org.demo\", exclude = [\"org.demo:other\"] }\n";
        Path root = manifest(".", "[workspace]\nmembers = [\"app\"]\n\n[java.managed-dependencies]\n" + entry)
                .getParent();
        Path app = manifest(
                "app", "[java.dependencies]\nleaf = \"org.demo:leaf:1.0\"\nmiddle = \"org.demo:middle:1.0\"\n");

        assertThat(raise(root)).singleElement().asString().contains("org.demo:leaf 1.0 raised to ");
        assertThat(Files.readString(app)).doesNotContain("org.demo:leaf:1.0");
        assertThat(Files.readString(root.resolve("jk.toml"))).contains(entry);
    }

    /** The one gives the version, the other what the library is without: a member has both. */
    @Test
    void a_member_s_managed_exclusions_leave_the_workspace_s_version() throws Exception {
        publish("brings", "1.0", "org.demo:leaf:1.0");
        publish("brings", "1.1", "org.demo:leaf:1.0");
        publish("top", "1.0", "org.demo:brings:1.1");
        Path root = manifest(
                        ".",
                        "[workspace]\nmembers = [\"app\"]\n\n[java.managed-dependencies]\nbrings = \"org.demo:brings:1.0\"\n")
                .getParent();
        manifest(
                "app",
                "[java.dependencies]\ntop = \"org.demo:top:1.0\"\n\n[java.managed-dependencies]\n"
                        + "brings = { group = \"org.demo\", exclude = [\"org.demo:leaf\"] }\n");
        Map<String, Lockfile> locks = new HashMap<>();
        RepoGroup.clearProcessFetchCache();
        RepoGroup repos = RepoGroup.of(new MavenRepo(
                "fx",
                dir.resolve("repo").toUri(),
                new Http(),
                new Cas(dir.resolve("cas")),
                RepoCredential.ANONYMOUS,
                false));

        over(repos, locks::put).raise(root, List.of(), Map.of(), ImportProgress.NONE);

        assertThat(Objects.requireNonNull(locks.get("app")).artifacts())
                .extracting(a -> a.moduleArtifact() + " " + a.version())
                .contains("top 1.0", "brings 1.0")
                .noneMatch(a -> a.startsWith("leaf"));
    }

    /** From 4.12 on the lock adds the engine by itself; below it none runs the tests. */
    @Test
    void a_junit_4_that_a_library_brings_is_raised_only_where_its_engine_refuses_it() throws Exception {
        for (String version : List.of("4.11", "4.13.2"))
            ResolutionsTest.put(dir.resolve("repo"), "junit", "junit", version, List.of(), List.of(), "jar", null);
        ResolutionsTest.put(
                dir.resolve("repo"),
                "org.junit.vintage",
                "junit-vintage-engine",
                "6.1.0",
                List.of("junit:junit:4.13.2"),
                List.of(),
                "jar",
                null);
        publish("testlib", "1.0", "junit:junit:4.13.2");
        publish("oldlib", "1.0", "junit:junit:4.11");
        String jupiter = "junit-jupiter = \"org.junit.jupiter:junit-jupiter:6.1.0\"\n";
        Path held = manifest("held", "[java.test-dependencies]\ntestlib = \"org.demo:testlib:1.0\"\n" + jupiter);
        Path old = manifest(
                "old", "[java.dependencies]\noldlib = \"org.demo:oldlib:1.0\"\n\n[java.test-dependencies]\n" + jupiter);
        for (Path toml : List.of(held, old)) {
            Path test = Files.createDirectories(toml.resolveSibling("src/test/java"))
                    .resolve("ATest.java");
            Files.writeString(test, "import org.junit.jupiter.api.Test;\nclass ATest {}\n");
        }
        assertThat(raise(old.getParent())).as("no test of it uses JUnit 4").isEmpty();
        for (Path toml : List.of(held, old))
            Files.writeString(
                    toml.resolveSibling("src/test/java/ATest.java"),
                    "public class ATest extends junit.framework.TestCase {}\n");

        String before = Files.readString(held);
        assertThat(raise(held.getParent())).as("the lock adds Vintage").isEmpty();
        assertThat(Files.readString(held)).isEqualTo(before);
        assertThat(raise(old.getParent()))
                .singleElement()
                .asString()
                .contains("junit:junit 4.11, which its tests use, raised to 4.13.2 in [java.managed-dependencies]");
        assertThat(raise(old.getParent())).as("raised now").isEmpty();
    }

    /** mall-tiny: Boot 2.7's BOM holds a Lombok that does not start in jk's javac. */
    @Test
    void a_lombok_that_a_library_or_a_bom_holds_too_old_is_said() throws Exception {
        for (String version : List.of("1.18.24", "1.18.42"))
            ResolutionsTest.put(
                    dir.resolve("repo"), "org.projectlombok", "lombok", version, List.of(), List.of(), "jar", null);
        publish("old", "1.0", "org.projectlombok:lombok:1.18.24");
        publish("new", "1.0", "org.projectlombok:lombok:1.18.42");
        assertThat(raise(manifest("a", "[java.dependencies]\nold = \"org.demo:old:1.0\"\n")
                        .getParent()))
                .singleElement()
                .asString()
                .startsWith("Lombok 1.18.24 does not run in the javac of JDK 25");
        assertThat(raise(manifest("b", "[java.dependencies]\nnew = \"org.demo:new:1.0\"\n")
                        .getParent()))
                .isEmpty();
    }

    /** core's tests declare what core brings: in Maven app still has it from core, and runs with it. */
    @Test
    void what_a_member_that_others_use_declares_for_its_tests_is_not_excluded_in_it() throws Exception {
        Path root =
                manifest(".", "[workspace]\nmembers = [\"app\", \"core\"]\n").getParent();
        manifest("app", "[java.dependencies]\ncore.workspace = true\n");
        Path core = manifest(
                "core",
                "[java.dependencies]\nhalf = \"org.demo:half:1.0\"\n\n[java.test-dependencies]\nleaf = \"org.demo:leaf:1.5\"\n");

        assertThat(raise(root)).isEmpty();
        assertThat(Files.readString(core)).doesNotContain("exclude");
    }

    /** An exclusion on a member's edge leaves it the member's. */
    @Test
    void what_the_pom_declares_for_the_tests_is_excluded_from_a_member_that_brings_it() throws Exception {
        Path root =
                manifest(".", "[workspace]\nmembers = [\"app\", \"core\"]\n").getParent();
        manifest("core", "[java.dependencies]\nleaf = \"org.demo:leaf:1.0\"\n");
        Path app = manifest(
                "app",
                "[java.dependencies]\ncore.workspace = true\n\n[java.test-dependencies]\nleaf = \"org.demo:leaf:2.0\"\n");

        assertThat(raise(root))
                .singleElement()
                .asString()
                .startsWith("app: core excludes org.demo:leaf, which the POM");
        assertThat(Files.readString(app)).contains("core = { workspace = true, exclude = [\"org.demo:leaf\"] }");
        assertThat(raise(root)).as("nothing is left to exclude").isEmpty();
    }

    /** What no POM of the project pins: Maven has what the nearest asks for, jk the highest. */
    @Test
    void a_shipped_library_that_is_newer_than_with_maven_is_said() throws Exception {
        Path toml = manifest(".", "[java.dependencies]\nhalf = \"org.demo:half:1.0\"\ndeep = \"org.demo:deep:1.0\"\n");

        assertThat(raise(toml.getParent()))
                .singleElement()
                .asString()
                .startsWith("root: newer than with Maven")
                .contains("org.demo:leaf 2.0 (1.5)")
                .contains("[java.managed-dependencies]");
    }

    /** A property of the POM moved these over the parent's versions; only what the class path has is kept. */
    @Test
    void a_version_the_build_sets_over_its_parents_stays_where_the_class_path_meets_it() throws Exception {
        Path toml = manifest(
                ".",
                "[java.dependencies]\nmiddle = \"org.demo:middle:1.0\"\n\n"
                        + "[java.managed-dependencies]\nleaf = \"org.demo:leaf:1.5\"\nhalf = \"org.demo:half:1.0\"\n");

        assertThat(raise(
                        toml.getParent(),
                        new ManagedOverride(Scope.MANAGED, "org.demo:leaf", "1.5", "2.0"),
                        new ManagedOverride(Scope.MANAGED, "org.demo:half", "1.0", "0.9")))
                .singleElement()
                .asString()
                .contains("org.demo:leaf 1.5 (over 2.0)")
                .doesNotContain("half");
        assertThat(Files.readString(toml))
                .contains("leaf = \"org.demo:leaf:1.5\"")
                .doesNotContain("half");
    }

    /** Nothing the program uses is under the property: no row, and no table. */
    @Test
    void an_override_no_class_path_meets_leaves_nothing() throws Exception {
        Path toml = manifest(
                ".",
                "[java.dependencies]\nleaf = \"org.demo:leaf:1.0\"\n\n"
                        + "[java.managed-dependencies]\nhalf = \"org.demo:half:1.0\"\n");

        assertThat(raise(toml.getParent(), new ManagedOverride(Scope.MANAGED, "org.demo:half", "1.0", "0.9")))
                .isEmpty();
        assertThat(Files.readString(toml)).doesNotContain("managed-dependencies");
    }

    /** Maven has the version it manages though a library takes another only, and so has jk. */
    @Test
    void a_version_held_against_what_a_library_takes_stays() throws Exception {
        Path toml = manifest(
                ".",
                "[java.dependencies]\nclosed = \"org.demo:closed:1.0\"\n\n"
                        + "[java.managed-dependencies]\nleaf = \"org.demo:leaf:1.5\"\n");

        assertThat(raise(toml.getParent(), new ManagedOverride(Scope.MANAGED, "org.demo:leaf", "1.5", "1.0")))
                .singleElement()
                .asString()
                .contains("org.demo:leaf 1.5 (over 1.0)");
    }

    /** jk keeps the JUnit artifacts at one release, say: what it has instead is said. */
    @Test
    void a_version_jk_does_not_keep_is_said() throws Exception {
        Path toml = manifest(".", "[java.managed-dependencies]\nleaf = \"org.demo:leaf:1.5\"\n");
        Lockfile lock = LockRows.lock(LockRows.jar("org.demo:leaf", "2.0", "0".repeat(64), Scope.MAIN));

        assertThat(ImportPins.overridden(
                        Map.of(".", toml.getParent()),
                        Map.of(".", lock),
                        List.of(new ManagedOverride(Scope.MANAGED, "org.demo:leaf", "1.5", "2.0"))))
                .containsExactly("org.demo:leaf 1.5, which the build sets, cannot be kept: jk has 2.0");
        assertThat(Files.readString(toml)).doesNotContain("leaf");
    }
}
