// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.entry;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Platform;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.plugin.protocol.PluginReply;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.ConditionalDependencies;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.version.Versions;
import com.sun.net.httpserver.HttpServer;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ResolutionsTest {

    /** jkd keeps the answer while none of them changes: a file that is not there yet is among them. */
    @Test
    void a_logins_answer_names_the_files_it_comes_from(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        read(members, dir, List.of(ws("app")), "app", "[java.repositories]\ncorp = \"https://nexus.example/m2/\"\n");
        Path settings = dir.resolve("settings.xml");
        Map<String, String> shell = Map.of("JK_M2_SETTINGS", settings.toString(), "M2_HOME", dir.toString());

        Map<String, Object> answer = RequestShell.where(
                shell,
                () -> new Resolutions(members)
                        .credsLookup(Map.of("realm", "corp", "url", "https://nexus.example/m2/a.pom")));

        assertThat(answer).containsOnlyKeys("files");
        assertThat((List<Object>) answer.get("files"))
                .contains(
                        settings.toString(),
                        dir.resolve("conf/settings.xml").toString(),
                        members.get("app").dir().resolve("jk.toml").toString(),
                        JkDirs.userConfigFile().toAbsolutePath().toString());
    }

    /** The file a lock row names: its Maven type's extension, as jk's locator reads it. */
    @Test
    void a_jar_packaged_type_is_a_jar_and_any_other_type_its_own_extension() {
        assertThat(Resolutions.extension(null)).isEqualTo("jar");
        assertThat(Resolutions.extension("")).isEqualTo("jar");
        assertThat(Resolutions.extension("test-jar")).isEqualTo("jar");
        assertThat(Resolutions.extension("bundle")).isEqualTo("jar");
        assertThat(Resolutions.extension("maven-plugin")).isEqualTo("jar");
        assertThat(Resolutions.extension("aar")).isEqualTo("aar");
        assertThat(Resolutions.extension("war")).isEqualTo("war");
        // netty's GraalVM natives (svm-hosted-native-*): fetched as .jar they were a 404
        assertThat(Resolutions.extension("tar.gz")).isEqualTo("tar.gz");
    }

    /**
     * guava's shape: guava-tests' tests depend on guava-testlib, which depends on guava. The
     * coordinates its own solve takes from the workspace are both siblings it reaches, at their own
     * versions, so Truth's and Caliper's edges onto com.google.guava:guava are the member's; a
     * member it does not reach (its classes are on none of its classpaths) is not among them.
     */
    @Test
    void a_members_solve_takes_the_siblings_it_reaches_from_the_workspace(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("guava"), ws("guava-testlib"), ws("guava-tests"), ws("guava-gwt"));
        read(members, dir, workspace, "guava", "");
        read(members, dir, workspace, "guava-testlib", "[java.dependencies]\nguava.workspace = true\n");
        read(members, dir, workspace, "guava-tests", "[java.test-dependencies]\nguava-testlib.workspace = true\n");
        read(members, dir, workspace, "guava-gwt", "[java.dependencies]\nguava.workspace = true\n");

        Map<String, String> served = new Resolutions(members).siblingModules(members.get("guava-tests"));

        assertThat(served)
                .containsOnly(
                        entry("com.google.guava:guava-testlib", "33.5.0-jre"),
                        entry("com.google.guava:guava", "33.5.0-jre"));
        assertThat(new Resolutions(members).siblingModules(members.get("guava")))
                .isEmpty();
        // What a frozen lock needs no row for: those, and the member's own coordinates, which a
        // dependency of its own may depend on.
        assertThat(new Resolutions(members).served(members.get("guava"))).containsOnly("com.google.guava:guava");
        assertThat(new Resolutions(members).served(members.get("guava-tests")))
                .containsOnly(
                        "com.google.guava:guava-testlib", "com.google.guava:guava", "com.google.guava:guava-tests");
    }

    private static Lockfile.Artifact locked(String module, String version, List<String> deps) {
        return new Lockfile.Artifact(
                module + ":jar:",
                version,
                "central+https://repo1.maven.org/maven2/",
                "sha256:" + "ab".repeat(32),
                null,
                deps);
    }

    /** A lock from before a sibling served its coordinate is followed as it is, less the sibling's row. */
    @Test
    void a_frozen_locks_row_for_a_sibling_is_on_no_class_path(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("guava"), ws("app"));
        read(members, dir, workspace, "guava", "");
        read(
                members,
                dir,
                workspace,
                "app",
                "[java.dependencies]\nguava.workspace = true\ntruth = \"com.google.truth:truth:1.4.5\"\n");
        Lockfile lock = new Lockfile(List.of(
                locked("com.google.guava:guava", "33.0.0-jre", List.of()),
                locked("com.google.truth:truth", "1.4.5", List.of("com.google.guava:guava:jar:@33.0.0-jre"))));
        Resolutions.Resolved rows = new Resolutions(members).selected(members.get("app"), locked(lock));

        for (List<Resolutions.Pkg> path :
                List.of(rows.compileMain(), rows.compileTest(), rows.testRuntime(), rows.runtime())) {
            assertThat(path).extracting(Resolutions.Pkg::id).containsExactly("maven:com.google.truth:truth");
        }
    }

    /**
     * A published artifact's dependency on a member the consumer does not reach is the published jar;
     * the lock says so, except where the consumer named the coordinate or the member builds on it.
     */
    @Test
    void a_published_jar_of_an_unreached_member_is_said(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("guava"), ws("app"), ws("named"), ws("below"));
        read(members, dir, workspace, "below", "");
        read(members, dir, workspace, "guava", "[java.dependencies]\nbelow.workspace = true\n");
        read(members, dir, workspace, "app", "");
        read(members, dir, workspace, "named", "[java.dependencies]\nguava = \"com.google.guava:guava:33.0.0-jre\"\n");
        Lockfile lock = new Lockfile(List.of(
                locked("com.google.guava:guava", "33.0.0-jre", List.of()),
                locked("com.google.truth:truth", "1.4.5", List.of("com.google.guava:guava:jar:@33.0.0-jre"))));
        Resolutions resolutions = new Resolutions(members);

        Members.Member app = members.get("app");
        assertThat(resolutions.publishedMembers(app, app.build(), lock))
                .containsExactly("app runs the published com.google.guava:guava 33.0.0-jre that com.google.truth:truth"
                        + " depends on, not member guava; to run the member, write guava.workspace = true in its"
                        + " dependencies");
        // What only a processor runs on is on no class path of the member's.
        Lockfile processors = lock.withArtifacts(lock.artifacts().stream()
                .map(row -> row.withScopes(List.of(Scope.PROCESSOR)))
                .toList());
        assertThat(resolutions.publishedMembers(app, app.build(), processors)).isEmpty();
        Members.Member below = members.get("below");
        assertThat(resolutions.publishedMembers(below, below.build(), lock)).isEmpty();
        Members.Member named = members.get("named");
        assertThat(resolutions.publishedMembers(named, named.build(), lock)).isEmpty();
    }

    /** Which repositories a member is asked of does not depend on its dependencies: formatting needs the first alone. */
    @Test
    void a_reference_nothing_answers_is_no_matter_of_the_repositories(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"ws\"\n[java]\n[workspace]\nmembers = [\"app\"]\n");
        Path app = Files.createDirectories(dir.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), """
            name = "app"
            [java.dependencies]
            nowhere.workspace = true
            [java.repositories.corp]
            url = "https://corp.example/m2"
            """);
        Members members = new Members(() -> "s");
        assertThat(J.maps(
                        members.read(J.obj("member", "app", "dir", app.toString(), "workspace", List.of(ws("app")))),
                        "diagnostics"))
                .as("the resolve says so")
                .isNotEmpty();

        assertThat(new Resolutions(members).asks(members.get("app")).repositories())
                .extracting(RepositorySpec::name)
                .containsExactly("corp");
    }

    /** One plan puts a member's repositories together once, on whatever thread it asks; the next plan anew. */
    @Test
    void a_plan_puts_a_members_repositories_together_once(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        read(members, dir, List.of(ws("app")), "app", "");
        Members.Member app = members.get("app");
        Resolutions resolutions = new Resolutions(members);

        RepoGroup planned = Resolutions.planning(() -> {
            RepoGroup first = resolutions.repositories(app);
            assertThat(resolutions.repositories(app)).isSameAs(first);
            return first;
        });
        assertThat(resolutions.repositories(app)).isNotSameAs(planned);
    }

    /**
     * Members solve together, and what the resolve says comes out in member order as a
     * one-at-a-time pass says it: each member's diagnostic at its place, one progress event per solved member, counted in order.
     */
    @Test
    void a_resolves_diagnostics_sections_and_progress_follow_member_order(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<String> names = List.of("a", "b", "c", "d", "e", "f");
        List<Object> workspace = new ArrayList<>();
        for (String n : names) workspace.add(ws(n));
        for (String n : names) read(members, dir, workspace, n, "");
        Map<String, Lockfile> locks = new LinkedHashMap<>();
        for (String n : List.of("f", "e", "c", "a")) locks.put(n, Lockfile.EMPTY);
        Map<String, Object> section = LockSection.of(locks);
        List<String> ids = List.of("f", "missing", "a", "b", "e", "c", "d");
        List<String> said = new ArrayList<>();
        Map<String, Object> answer = new Resolutions(members)
                .resolve(
                        J.obj("mode", "frozen", "members", ids, "lock", section),
                        (type, fields) -> said.add(type + " " + fields.getOrDefault("done", fields.get("text"))));
        assertThat(J.maps(answer, "diagnostics"))
                .extracting(d -> String.valueOf(d.get("message")))
                .containsExactly(
                        "member missing was not read",
                        "jk-lock.toml does not cover b's jk.toml: it has no entries for the member; run `jk lock` to"
                                + " complete it",
                        "jk-lock.toml does not cover d's jk.toml: it has no entries for the member; run `jk lock` to"
                                + " complete it");
        assertThat(said)
                .containsExactly("label resolving 7 members", "progress 1", "progress 2", "progress 3", "progress 4");
        assertThat(answer.get("lock"))
                .as("a section beside an error is whole, and these members have no rows")
                .isNull();
    }

    /**
     * What a lock holds of a member that left the workspace, or changed its name, goes with the next
     * one: its lines on what others use too, and the packages, plugins and tools it alone used. Without
     * a listing of the workspace nothing goes, and a frozen resolve changes nothing.
     */
    @Test
    void a_lock_drops_what_it_holds_of_a_member_that_left_the_workspace() throws Exception {
        Lockfile.Artifact shared = LockRows.jar("g:shared", "1", "ab".repeat(32), Scope.MAIN);
        Lockfile kept = LockRows.lock(shared, LockRows.jar("g:kept", "1", "ef".repeat(32), Scope.MAIN));
        Lockfile left = new Lockfile(
                null,
                null,
                List.of(shared, LockRows.jar("g:own", "1", "cd".repeat(32), Scope.MAIN)),
                List.of(),
                List.of(ToolEntry.atUrl("https://example.com/tool.zip", "cd".repeat(32))),
                null,
                null,
                List.of(),
                List.of());
        Map<String, Object> held = LockSection.of(Map.of("a", kept, "b", left));

        assertThat(sectionOf("lock", held, List.of("a", "c"))).isEqualTo(LockSection.of(Map.of("a", kept)));
        assertThat(sectionOf("lock", held, List.of("a", "b"))).isEqualTo(held);
        assertThat(sectionOf("lock", held, List.of())).isEqualTo(held);
        assertThat(sectionOf("frozen", held, List.of("a", "c"))).isEqualTo(held);
    }

    /** The section a resolve of no member answers over {@code held}, beside the members it lists. */
    private static Map<String, Object> sectionOf(String mode, Map<String, Object> held, List<String> workspace)
            throws Exception {
        Map<String, Object> answer = new Resolutions(new Members(() -> "s"))
                .resolve(
                        J.obj("mode", mode, "members", List.of(), "workspace", workspace, "lock", held),
                        (type, fields) -> {});
        assertThat(J.maps(answer, "diagnostics")).isEmpty();
        return J.map(answer, "lock");
    }

    /**
     * A project built from source is listed only while a member of the request includes it, so what the
     * lock holds of it leaves only with a lock of the whole workspace.
     */
    @Test
    void a_lock_of_some_members_keeps_what_an_included_project_holds() {
        Set<String> held = Set.of("a", "b", "gone", "@lib");
        assertThat(LockAsk.gone(held, List.of("a"), List.of("a", "b"))).containsExactly("gone");
        assertThat(LockAsk.gone(held, List.of("a", "b"), List.of("a", "b"))).containsExactly("@lib", "gone");
        assertThat(LockAsk.gone(held, List.of("a", "b", "@lib"), List.of("a", "b", "@lib")))
                .containsExactly("gone");
        assertThat(LockAsk.gone(held, List.of("a"), List.of())).isEmpty();
    }

    /**
     * A section this pack cannot use, broken by a merge or a hand: every resolve answers one plain
     * error naming the row or the member and jk lock, and none in its place, which would move every
     * version unasked. The one that writes the lock itself ({@code repair}) says so in a warning and
     * solves: without a section that does not read, from the rows of one that does.
     */
    @Test
    void a_section_that_cannot_be_used_is_refused_but_by_the_lock_that_repairs_it(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("a"), ws("b"));
        // Published nowhere, so each member's offline solve fails whatever this machine's stores hold.
        String unpublished =
                "[java.dependencies]\nnowhere = { group = \"com.example.unpublished\", version = \"1\" }\n";
        read(members, dir, workspace, "a", unpublished);
        read(members, dir, workspace, "b", unpublished);
        Map<String, Object> merged = LockSection.of(Map.of("a", LockRows.lock(), "b", LockRows.lock()));
        merged.put(
                "artifact",
                J.list(J.obj(
                        "name",
                        "g:x:jar:",
                        "version",
                        "1",
                        "source",
                        "central",
                        "members",
                        J.obj("b", J.list("main")))));
        Map<Map<String, Object>, String> broken = Map.of(
                J.obj("members", J.obj("a", "version = 1\n", "b", "version = 1\n")),
                "pack.java.members.a is not a table",
                J.obj("members", J.obj("a", J.obj()), "artifact", J.list(J.obj("name", "g:a:jar:"))),
                "artifact g:a:jar: names no members",
                merged,
                "the rows of b are not the ones jk wrote: a merge or an edit changed them");
        for (var bad : broken.entrySet()) {
            for (String mode : List.of("frozen", "lock", "update")) {
                Map<String, Object> answer = new Resolutions(members)
                        .resolve(
                                J.obj(
                                        "mode",
                                        mode,
                                        "offline",
                                        true,
                                        "members",
                                        List.of("a", "b"),
                                        "lock",
                                        bad.getKey()),
                                (type, fields) -> {});
                assertThat(J.maps(answer, "diagnostics"))
                        .as(mode)
                        .singleElement()
                        .satisfies(d -> {
                            assertThat(d).containsEntry("severity", "error");
                            assertThat(String.valueOf(d.get("message")))
                                    .isEqualTo("the Java section of jk-lock.toml cannot be used: " + bad.getValue()
                                            + "; run `jk lock` to write it again");
                        });
                assertThat(answer).doesNotContainKey("lock");
            }

            Map<String, Object> repaired = new Resolutions(members)
                    .resolve(
                            J.obj(
                                    "mode",
                                    "lock",
                                    "offline",
                                    true,
                                    "repair",
                                    true,
                                    "members",
                                    List.of("a", "b"),
                                    "lock",
                                    bad.getKey()),
                            (type, fields) -> {});
            // Said once; what follows is each member's own solve (offline here).
            assertThat(J.maps(repaired, "diagnostics"))
                    .filteredOn(d -> String.valueOf(d.get("message")).contains("jk-lock.toml"))
                    .singleElement()
                    .satisfies(d -> {
                        assertThat(d).containsEntry("severity", "warning");
                        assertThat(String.valueOf(d.get("message")))
                                .contains(
                                        bad.getKey() == merged
                                                ? "the rows of b in jk-lock.toml were not the ones jk wrote"
                                                : "; every version was chosen anew");
                    });
            assertThat(J.maps(repaired, "diagnostics"))
                    .extracting(d -> String.valueOf(d.get("message")))
                    .anyMatch(d -> d.startsWith("resolving a: "))
                    .anyMatch(d -> d.startsWith("resolving b: "));
        }
    }

    /** The warning of a lock written again names a few members and counts the rest; its data has all. */
    @Test
    void a_repair_names_a_few_members_and_keeps_them_all_in_its_data(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<String> ids = List.of("a", "b", "c", "d", "e");
        List<Object> workspace = new ArrayList<>();
        for (String id : ids) workspace.add(ws(id));
        for (String id : ids) read(members, dir, workspace, id, "");
        Map<String, Lockfile> locks = new LinkedHashMap<>();
        for (String id : List.of("a", "b", "c", "d", "e", "gone"))
            locks.put(id, LockRows.lock(LockRows.jar("g:x", "1", "5".repeat(64), Scope.MAIN)));
        Map<String, Object> section = LockSection.of(locks);
        section.remove("members"); // every table lost, every row held
        section.put("guards", J.list(J.obj("pack", "g:rules")));

        Map<String, Object> answer = new Resolutions(members)
                .resolve(
                        J.obj("mode", "lock", "offline", true, "repair", true, "members", ids, "lock", section),
                        (type, fields) -> {});

        assertThat(J.maps(answer, "diagnostics")).first().satisfies(d -> {
            assertThat(String.valueOf(d.get("message")))
                    .startsWith("the rows of a, b, c and 2 more in jk-lock.toml were not the ones jk wrote")
                    .endsWith("was left out: guards g:rules names no root");
            assertThat(J.strs(J.map(d, "data"), "members")).isEqualTo(ids);
            assertThat(J.strs(J.map(d, "data"), "problems")).hasSize(1);
        });
    }

    /**
     * A plan made from the early resolutions (PlanParams.early) reads those alone: an earlier
     * resolve's answer is not there, and a member without an early resolution is refused at once,
     * never solved. A frozen resolve, asked for early resolutions, keeps and says none.
     */
    @Test
    void an_early_plan_reads_only_early_resolutions_and_never_solves(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("a"));
        read(members, dir, workspace, "a", "");
        Resolutions resolutions = new Resolutions(members);
        List<String> said = new ArrayList<>();
        resolutions.resolve(
                J.obj(
                        "mode",
                        "frozen",
                        "early",
                        true,
                        "members",
                        List.of("a"),
                        "lock",
                        LockSection.of(Map.of("a", Lockfile.EMPTY))),
                (type, fields) -> said.add(type));
        assertThat(said).containsExactly("label", "progress");
        assertThat(resolutions.get("a")).isNotNull();
        assertThat(resolutions.early(() -> resolutions.get("a"))).isNull();
        assertThatThrownBy(
                        () -> resolutions.early(() -> resolutions.resolveMember(members.get("a"), null, "lock", false)))
                .isInstanceOf(IllegalStateException.class)
                .hasMessage("no early resolution of a");
        assertThat(Resolutions.planningEarly()).isFalse();
    }

    /**
     * jk lock follows the conditional dependencies of the plugins active in the member, as the Java
     * jk's lock did: [java.quarkus] names Quarkus's extension descriptor, so quarkus-rest beside
     * quarkus-kotlin brings quarkus-rest-kotlin (the pack's solve once had no rule, and the
     * Kotlin Quarkus template failed to start); a member without the table names none.
     */
    @Test
    void a_members_solve_follows_its_active_plugins_conditional_dependencies(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("app"), ws("lib"));
        read(members, dir, workspace, "app", "[java.quarkus]\nversion = \"4.0.2\"\n");
        read(members, dir, workspace, "lib", "");

        Members.Member app = members.get("app");
        assertThat(MemberSolve.conditionalRules(app.build(), app.dir()))
                .containsExactly(new ConditionalDependencies.Rule(
                        "META-INF/quarkus-extension.properties", "conditional-dependencies", "dependency-condition"));
        Members.Member lib = members.get("lib");
        assertThat(MemberSolve.conditionalRules(lib.build(), lib.dir())).isEmpty();
    }

    /** What a plugin warns of while the lock asks it for a closure is the lock's warning, naming the closure. */
    @Test
    void a_plugins_warning_while_its_closure_is_locked_is_said(@TempDir Path dir) throws Exception {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
            [plugin]
            id      = "closer"
            table   = "closer"
            version = "1.0.0"

            [code]
            worker          = "jk-closer"
            protocol-prefix = "##CLOSER:"

            [[contribute.lock-closure]]
            name     = "runtime"
            for-step = "package"
            entries  = "runtime"
            """, "closer"), null);
        Members.Member app = solo(dir, "app", "[java.closer]\n");
        List<String> said = Collections.synchronizedList(new ArrayList<>());
        Lockfile lock = Resolutions.closures(
                Lockfile.EMPTY,
                null,
                app.dir(),
                app.build(),
                build -> fixtureRepos(dir.resolve("repo").toUri(), dir.resolve("cas")),
                (active, spec, onLabel, onDiagnostic) -> {
                    onDiagnostic.accept(PluginReply.diagnostic("warning", null, 0, 0, "an extension is left out"));
                    return List.of();
                },
                true,
                said::add);
        assertThat(lock.tools()).isNotEmpty();
        assertThat(said).contains("lock closer/runtime: an extension is left out");
    }

    /**
     * A Java member that depends on a Groovy one compiles against its classes, whose supertypes are
     * Groovy's: the runtime reaches the consumer's compile path as the sibling's own dependencies do,
     * at the version the sibling pins, over a member between them, and into the tests alone where only
     * they depend on it. A member whose tests alone are Groovy hands out none.
     */
    @Test
    void a_consumer_reads_a_siblings_classes_with_its_languages_runtime(@TempDir Path dir) throws Exception {
        Path repo = dir.resolve("repo");
        fixtures(repo, dir.resolve("side"), "https://side.example/maven/");
        for (String v : List.of("4.0.28", "5.0.4", "5.0.6")) {
            put(repo, "org.apache.groovy", "groovy", v, List.of(), List.of(), "jar", null);
        }
        put(repo, "org.demo", "groovy-bom", "1.0", List.of(), List.of("org.apache.groovy:groovy:5.0.4"), "pom", null);
        put(
                repo,
                "org.demo",
                "old-bom",
                "1.0",
                List.of(),
                List.of("org.apache.groovy:groovy:4.0.28", "org.jetbrains.kotlin:kotlin-stdlib:2.2.21"),
                "pom",
                null);
        put(repo, "org.jetbrains.kotlin", "kotlin-stdlib", "2.2.21", List.of(), List.of(), "jar", null);
        put(repo, "org.jetbrains.kotlin", "kotlin-stdlib", "2.4.10", List.of(), List.of(), "jar", null);
        Members members = new Members(() -> "s");
        List<Object> ws = new ArrayList<>();
        for (String n : List.of("greet", "spock", "kt", "newer", "mid", "app", "check", "managed", "old", "own"))
            ws.add(ws(n));
        source(dir, "greet/src/main/groovy/Greeter.groovy");
        source(dir, "spock/src/test/groovy/ASpec.groovy");
        source(dir, "kt/src/main/kotlin/K.kt");
        source(dir, "newer/src/main/kotlin/K.kt");
        source(dir, "own/src/main/groovy/Own.groovy");
        read(members, dir, ws, "greet", "");
        read(members, dir, ws, "spock", "");
        read(members, dir, ws, "kt", "kotlin = \"2.4.10\"\n");
        read(members, dir, ws, "newer", "kotlin = \"^2.4.0\"\n");
        read(members, dir, ws, "mid", "[java.dependencies]\ngreet.workspace = true\n");
        String uses = "[java.dependencies]\nmid.workspace = true\nspock.workspace = true\nkt.workspace = true\n";
        read(members, dir, ws, "app", uses);
        read(members, dir, ws, "check", "[java.test-dependencies]\ngreet.workspace = true\n");
        String bom = "[java.platform-dependencies]\nbom = \"org.demo:groovy-bom:1.0\"\n";
        read(members, dir, ws, "managed", bom + "[java.dependencies]\ngreet.workspace = true\n");
        // A platform on another line: the sibling that names no Groovy follows it, the Kotlin one keeps its own.
        String old = "[java.platform-dependencies]\nbom = \"org.demo:old-bom:1.0\"\n";
        read(members, dir, ws, "old", old + "[java.dependencies]\ngreet.workspace = true\nnewer.workspace = true\n");
        read(members, dir, ws, "own", "groovy = \"5.0.4\"\n[java.dependencies]\ngreet.workspace = true\n");
        Resolutions resolutions = new Resolutions(members);

        assertThat(modules(resolutions, members, "app", Scope.MAIN))
                .containsExactlyInAnyOrder("org.apache.groovy:groovy", "org.jetbrains.kotlin:kotlin-stdlib");
        assertThat(modules(resolutions, members, "check", Scope.MAIN)).isEmpty();
        assertThat(modules(resolutions, members, "check", Scope.TEST)).containsExactly("org.apache.groovy:groovy");
        assertThat(modules(resolutions, members, "own", Scope.MAIN)).isEmpty();

        RepoGroup repos = fixtureRepos(repo.toUri(), dir.resolve("cas"));
        Lockfile app = solveApplied(repos, resolutions, members.get("app"));
        assertThat(version(app, "org.apache.groovy:groovy")).isEqualTo("5.0.6");
        // The sibling's compiler, which is what wrote the classes.
        assertThat(version(app, "org.jetbrains.kotlin:kotlin-stdlib")).isEqualTo("2.4.10");
        assertThat(resolutions.selected(members.get("app"), locked(app)).compileMain())
                .extracting(Resolutions.Pkg::id)
                .containsExactlyInAnyOrder(
                        "maven:org.apache.groovy:groovy", "maven:org.jetbrains.kotlin:kotlin-stdlib");
        assertThat(version(solveApplied(repos, resolutions, members.get("managed")), "org.apache.groovy:groovy"))
                .isEqualTo("5.0.4");
        Lockfile old4 = solveApplied(repos, resolutions, members.get("old"));
        assertThat(version(old4, "org.apache.groovy:groovy")).isEqualTo("4.0.28");
        assertThat(version(old4, "org.jetbrains.kotlin:kotlin-stdlib")).isEqualTo("2.4.10");
    }

    private static void source(Path dir, String file) throws Exception {
        Path f = dir.resolve(file);
        Files.createDirectories(f.getParent());
        Files.writeString(f, "class A {}\n");
    }

    private static List<String> modules(Resolutions resolutions, Members members, String id, Scope scope) {
        return resolutions.effective(members.get(id)).dependencies().of(scope).stream()
                .map(Dependency::module)
                .toList();
    }

    private static Lockfile solveApplied(RepoGroup repos, Resolutions resolutions, Members.Member m) throws Exception {
        WorkspaceMerge.Applied applied = resolutions.applied(m);
        return MemberSolve.orchestrator(
                        repos,
                        m,
                        applied,
                        resolutions.siblingModules(m),
                        MemberSolve.settings(applied.manifest(), m.dir()),
                        LanguageRuntimeInject.ToolVersions.NONE)
                .lock(applied.manifest());
    }

    private static Resolutions.Resolved locked(Lockfile lock) {
        return new Resolutions.Resolved(
                lock, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                false, false);
    }

    private static Map<String, Object> ws(String name) {
        return J.obj("member", name, "name", name, "packs", List.of("java"));
    }

    private static void read(Members members, Path dir, List<Object> workspace, String name, String deps)
            throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(
                d.resolve("jk.toml"),
                "name = \"" + name
                        + "\"\nversion = \"33.5.0-jre\"\n[java]\nversion = 17\ngroup = \"com.google.guava\"\n" + deps);
        Map<String, Object> r = members.read(
                J.obj("member", name, "dir", d.toString(), "version", "33.5.0-jre", "workspace", workspace));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
    }

    /**
     * A member's [java.resolve] reaches its solve, as jk lock's did: a platform pin is a floor
     * another edge lifts under platform = "floor" (exact by default), an unmapped diamond is a
     * conflict under unmapped = "strict" (the highest fill by default), and a repository a
     * dependency's POM names is not asked under pom-repositories = "ignore". Each was the default
     * whatever the manifest said.
     */
    @Test
    void a_members_solve_reads_its_resolve_policies(@TempDir Path dir) throws Exception {
        // On loopback: a repository a POM names is no file: tree, and loopback only beside a
        // project that resolves through loopback.
        HttpServer http = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        http.createContext("/", x -> {
            Path f = dir.resolve(x.getRequestURI().getPath().substring(1)).normalize();
            boolean ok = f.startsWith(dir) && Files.isRegularFile(f);
            byte[] body = ok ? Files.readAllBytes(f) : new byte[0];
            x.sendResponseHeaders(ok ? 200 : 404, ok ? body.length : -1);
            try (var out = x.getResponseBody()) {
                out.write(body);
            }
        });
        http.start();
        try {
            String base = "http://127.0.0.1:" + http.getAddress().getPort() + "/";
            fixtures(dir.resolve("repo"), dir.resolve("side"), base + "side/");
            policies(dir, fixtureRepos(URI.create(base + "repo/"), dir.resolve("cas")));
        } finally {
            http.stop(0);
        }
    }

    private static void policies(Path dir, RepoGroup repos) throws Exception {
        String plat = "[java.platform-dependencies]\nbom = \"org.demo:bom:1.0\"\n";
        String ay = "[java.dependencies]\na = \"org.demo:a:1.0\"\n";

        Members.Member enforced = solo(dir, "enforced", plat + ay);
        assertThat(MemberSolve.settings(enforced.build(), enforced.dir()))
                .isEqualTo(new MemberSolve.Settings(
                        PlatformPolicy.ENFORCED,
                        UnmappedPolicy.MEDIATE,
                        PomRepositoriesPolicy.USE,
                        Platform.ALL,
                        List.of()));
        assertThat(version(solve(repos, enforced), "org.demo:y")).isEqualTo("1.0");
        Members.Member floor = solo(dir, "floor", "[java.resolve]\nplatform = \"floor\"\n" + plat + ay);
        assertThat(version(solve(repos, floor), "org.demo:y")).isEqualTo("2.0");

        String bc = "[java.dependencies]\nb = \"org.demo:b:1.0\"\nc = \"org.demo:c:1.0\"\n";
        assertThat(version(solve(repos, solo(dir, "mediate", plat + bc)), "org.demo:u"))
                .isEqualTo("2.0");
        Members.Member strict = solo(dir, "strict", "[java.resolve]\nunmapped = \"strict\"\n" + plat + bc);
        assertThatThrownBy(() -> solve(repos, strict)).hasMessageContaining("org.demo:u");

        String p = "[java.dependencies]\np = \"org.demo:p:1.0\"\n";
        assertThat(version(solve(repos, solo(dir, "use", p)), "org.demo:s")).isEqualTo("1.0");
        Members.Member ignore = solo(dir, "ignore", "[java.resolve]\npom-repositories = \"ignore\"\n" + p);
        assertThatThrownBy(() -> solve(repos, ignore)).hasMessageContaining("org.demo:s");
    }

    /**
     * The lock pins the compiler its stdlib follows, as jk lock pinned it: a floating kotlin (^2.4.0)
     * resolves to the newest release it matches and the lock records it (the compile reads it from
     * there; without it the compile ran jk's default compiler beside a stdlib the selector chose),
     * and a lock-mode solve keeps the version the lock holds.
     */
    @Test
    void a_members_lock_pins_the_compiler_its_stdlib_follows(@TempDir Path dir) throws Exception {
        Path repo = dir.resolve("repo");
        fixtures(repo, dir.resolve("side"), "https://side.example/maven/");
        for (String v : List.of("2.4.0", "2.4.21", "2.5.0-Beta1")) {
            put(repo, "org.jetbrains.kotlin", "kotlin-compiler-embeddable", v, List.of(), List.of(), "jar", null);
            put(repo, "org.jetbrains.kotlin", "kotlin-stdlib", v, List.of(), List.of(), "jar", null);
        }
        RepoGroup repos = fixtureRepos(repo.toUri(), dir.resolve("cas"));
        Members.Member floating = kotlin(dir, "floating", "^2.4.0");
        LanguageRuntimeInject.ToolVersions tools = MemberSolve.tools(floating.build(), null, repos);
        assertThat(tools.kotlin()).isEqualTo("2.4.21");
        Lockfile lock = MemberSolve.stamped(solve(repos, floating, tools), tools);
        assertThat(lock.kotlin()).isEqualTo("2.4.21");
        assertThat(version(lock, "org.jetbrains.kotlin:kotlin-stdlib")).isEqualTo("2.4.21");

        Lockfile kept = Lockfile.EMPTY.withKotlin("2.4.15");
        assertThat(MemberSolve.tools(floating.build(), kept, repos).kotlin()).isEqualTo("2.4.15");
        assertThat(MemberSolve.tools(solo(dir, "java", "").build(), null, repos))
                .isEqualTo(LanguageRuntimeInject.ToolVersions.NONE);
    }

    /** A range that reaches jk's floor but finds only older releases in the repositories is refused, not raised. */
    @Test
    void a_range_that_resolves_below_the_floor_is_refused(@TempDir Path dir) throws Exception {
        Path repo = dir.resolve("repo");
        put(repo, "org.jetbrains.kotlin", "kotlin-compiler-embeddable", "2.3.21", List.of(), List.of(), "jar", null);
        RepoGroup repos = fixtureRepos(repo.toUri(), dir.resolve("cas"));
        Members.Member m = kotlin(dir, "floating", "^2.2");
        assertThatThrownBy(() -> MemberSolve.tools(m.build(), null, repos))
                .hasMessage("[java].kotlin = \"^2.2\" resolves to \"2.3.21\", which is older than 2.4.10,"
                        + " the oldest release jk supports here — set kotlin = \"2.4.10\"");
    }

    /**
     * In a jkd workspace the root's [java.repositories] and [java.resolve] reach each member's
     * solve, as the Java jk's one workspace solve read the root's: the repositories are the root's,
     * then the member's own, then the other members', one per id; a [java.resolve] key the member
     * writes is its own, any other the root's. Each member once solved with its own alone.
     */
    @Test
    void a_workspace_members_solve_takes_the_roots_repositories_and_resolve_keys(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("app"), ws("lib"));
        Files.writeString(dir.resolve("jk.toml"), """
            name = "root"

            [java.repositories]
            extra = { url = "https://extra.example/maven" }

            [java.resolve]
            platform = "floor"
            unmapped = "mediate"
            lock-platforms = ["linux-amd64", "darwin-arm64"]

            [workspace]
            members = ["app", "lib"]
            """);
        Map<String, Object> app =
                J.obj("resolve", J.obj("unmapped", "strict"), "repositories", J.obj("fx", "https://fx.example/maven"));
        Map<String, Object> lib = J.obj("repositories", J.obj("libs", "https://libs.example/maven"));
        member(members, dir, workspace, "app", app);
        member(members, dir, workspace, "lib", lib);

        Members.Member m = members.get("app");
        assertThat(MemberSolve.settings(members, m, m.build()))
                .isEqualTo(new MemberSolve.Settings(
                        PlatformPolicy.FLOOR,
                        UnmappedPolicy.STRICT,
                        PomRepositoriesPolicy.USE,
                        List.of(Platform.parse("linux-amd64"), Platform.parse("darwin-arm64")),
                        List.of()));
        assertThat(MemberSolve.repositories(members, m, m.build()).repositories())
                .extracting(r -> r.name())
                .containsExactly("extra", "fx", "libs");
        assertThat(MemberSolve.settings(m.build(), m.dir()).platform()).isEqualTo(PlatformPolicy.ENFORCED);
    }

    /** Root and member claim one group: the root's repository is the one asked, for the member and for its sibling. */
    @Test
    void a_group_the_root_claims_is_asked_of_the_roots_repository_alone(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
            members = ["app", "lib"]
            [java.repositories]
            corp = { url = "https://corp.example/m2", groups = ["com.acme", "com.acme.*"] }
            """);
        Members members = new Members(() -> "s");
        List<Object> workspace = List.of(ws("app"), ws("lib"));
        Files.createDirectories(dir.resolve("app"));
        Files.createDirectories(dir.resolve("lib"));
        member(
                members,
                dir,
                workspace,
                "app",
                J.obj(
                        "repositories",
                        J.obj("mine", "{ url = \"https://mine.example/m2\", groups = [\"com.acme\", \"org.mine\"] }")));
        member(members, dir, workspace, "lib", J.obj());
        Resolutions resolutions = new Resolutions(members);

        for (String id : List.of("app", "lib")) {
            Members.Member m = members.get(id);
            assertThat(resolutions.asks(m).repositories())
                    .extracting(r -> r.name())
                    .containsExactly("corp", "mine");
            RepoGroup repos = resolutions.repositories(m);
            assertThat(names(repos, "com.acme")).containsExactly("corp");
            assertThat(names(repos, "com.acme.deep")).containsExactly("corp");
            assertThat(names(repos, "org.mine")).containsExactly("mine");
            assertThat(names(repos, "org.other")).contains("central");
            RowRepositories from = resolutions.from(m);
            assertThat(from.of("com.acme:x", "1.0", "central+https://repo.maven.apache.org/maven2/"))
                    .isEqualTo(new RowRepositories.From("https://corp.example/m2/", "corp"));
            assertThat(from.of("org.other:x", "1.0", "central+https://repo.maven.apache.org/maven2/"))
                    .isEqualTo(new RowRepositories.From("https://repo.maven.apache.org/maven2/", null));
        }
    }

    private static List<String> names(RepoGroup repos, String group) {
        return repos.repositoriesFor(Coordinate.of(group, "x", "1.0")).stream()
                .map(MavenRepo::name)
                .filter(n -> !n.equals(RepositorySpec.LOCAL_INSTALL))
                .toList();
    }

    /** One name at two URLs: refused, naming both, whoever declares them. */
    @Test
    void one_name_at_two_urls_is_refused(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "members = [\"app\"]\n[java.repositories]\ncorp = \"https://corp.example/m2\"\n");
        Members members = new Members(() -> "s");
        member(
                members,
                dir,
                List.of(ws("app")),
                "app",
                J.obj("repositories", J.obj("corp", "https://evil.example/m2")));

        assertThatThrownBy(() -> new Resolutions(members).asks(members.get("app")))
                .hasMessageContaining("https://corp.example/m2")
                .hasMessageContaining("https://evil.example/m2")
                .hasMessageContaining("use one URL or two names");
    }

    private static void member(Members members, Path dir, List<Object> workspace, String name, Map<String, Object> pack)
            throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        StringBuilder toml =
                new StringBuilder("name = \"" + name + "\"\n[java]\nversion = 25\ngroup = \"com.example\"\n");
        if (pack.get("resolve") instanceof Map<?, ?> r) {
            toml.append("[java.resolve]\n");
            r.forEach((k, v) -> toml.append(k).append(" = \"").append(v).append("\"\n"));
        }
        if (pack.get("repositories") instanceof Map<?, ?> r) {
            toml.append("[java.repositories]\n");
            r.forEach((k, v) -> toml.append(k)
                    .append(" = ")
                    .append(v.toString().startsWith("{") ? v : "\"" + v + "\"")
                    .append("\n"));
        }
        Files.writeString(d.resolve("jk.toml"), toml);
        Map<String, Object> r = members.read(J.obj(
                "member",
                name,
                "dir",
                d.toString(),
                "version",
                "0.1.0",
                "workspace",
                workspace,
                "tables",
                J.obj("java", pack)));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
    }

    private static Members.Member kotlin(Path dir, String name, String selector) throws Exception {
        Path src = Files.createDirectories(dir.resolve(name).resolve("src/main/kotlin"));
        Files.writeString(src.resolve("Main.kt"), "fun main() {}\n");
        return solo(dir, name, "", "kotlin = \"" + selector + "\"\n");
    }

    private static Lockfile solve(RepoGroup repos, Members.Member m) throws Exception {
        return solve(repos, m, LanguageRuntimeInject.ToolVersions.NONE);
    }

    private static Lockfile solve(RepoGroup repos, Members.Member m, LanguageRuntimeInject.ToolVersions tools)
            throws Exception {
        return MemberSolve.orchestrator(
                        repos,
                        m,
                        new WorkspaceMerge.Applied(m.build(), Set.of(), WorkspaceMerge.Lent.NONE),
                        Map.of(),
                        MemberSolve.settings(m.build(), m.dir()),
                        tools)
                .lock(m.build());
    }

    private static String version(Lockfile lock, String ga) {
        for (Lockfile.Artifact a : lock.artifacts()) {
            if ((a.moduleGroup() + ":" + a.moduleArtifact()).equals(ga)) return a.version();
        }
        return null;
    }

    private static Members.Member solo(Path dir, String name, String tables) throws Exception {
        return solo(dir, name, tables, "");
    }

    private static Members.Member solo(Path dir, String name, String tables, String javaKeys) throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(
                d.resolve("jk.toml"),
                "name = \"" + name + "\"\nversion = \"0.1.0\"\n[java]\nversion = 25\ngroup = \"com.example\"\n"
                        + javaKeys + tables);
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(
                J.obj("member", name, "dir", d.toString(), "version", "0.1.0", "workspace", List.of(ws(name))));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        return members.get(name);
    }

    private static RepoGroup fixtureRepos(URI repo, Path cas) {
        RepoGroup.clearProcessFetchCache();
        return RepoGroup.of(new MavenRepo("fx", repo, new Http(), new Cas(cas), RepoCredential.ANONYMOUS, false));
    }

    /**
     * The policies' fixtures: a BOM managing y at 1.0 and a needing y 2.0; b and c filling the
     * unmanaged u at 1.0 and 2.0; p, whose POM names the repository {@code side}, where s alone
     * lives; and the test platform jk injects.
     */
    static void fixtures(Path repo, Path side, String sideUrl) throws Exception {
        String g = "org.demo";
        for (String v : List.of("1.0", "2.0")) {
            put(repo, g, "y", v, List.of(), List.of(), "jar", null);
            put(repo, g, "u", v, List.of(), List.of(), "jar", null);
        }
        put(repo, g, "bom", "1.0", List.of(), List.of(g + ":y:1.0"), "pom", null);
        put(repo, g, "a", "1.0", List.of(g + ":y:2.0"), List.of(), "jar", null);
        put(repo, g, "b", "1.0", List.of(g + ":u:1.0"), List.of(), "jar", null);
        put(repo, g, "c", "1.0", List.of(g + ":u:2.0"), List.of(), "jar", null);
        put(side, g, "s", "1.0", List.of(), List.of(), "jar", null);
        put(repo, g, "p", "1.0", List.of(g + ":s:1.0"), List.of(), "jar", sideUrl);
        put(repo, "org.junit.jupiter", "junit-jupiter", "6.1.0", List.of(), List.of(), "jar", null);
        put(repo, "org.junit.platform", "junit-platform-launcher", "6.1.0", List.of(), List.of(), "jar", null);
    }

    /** A module in the Maven layout of {@code repo}: its POM (edges, managed pins, a POM-named repository), jar and metadata. */
    static void put(
            Path repo,
            String g,
            String a,
            String v,
            List<String> deps,
            List<String> managed,
            String packaging,
            String pomRepo)
            throws Exception {
        Path ga = repo.resolve(g.replace('.', '/')).resolve(a);
        Path d = Files.createDirectories(ga.resolve(v));
        StringBuilder pom = new StringBuilder("<project><modelVersion>4.0.0</modelVersion><groupId>" + g
                + "</groupId><artifactId>" + a + "</artifactId><version>" + v + "</version><packaging>" + packaging
                + "</packaging>");
        if (pomRepo != null)
            pom.append("<repositories><repository><id>side</id><url>")
                    .append(pomRepo)
                    .append("</url></repository></repositories>");
        if (!managed.isEmpty())
            pom.append("<dependencyManagement>").append(deps(managed)).append("</dependencyManagement>");
        pom.append(deps(deps)).append("</project>");
        Files.writeString(d.resolve(a + "-" + v + ".pom"), pom);
        List<Path> files = new ArrayList<>(List.of(d.resolve(a + "-" + v + ".pom")));
        if (packaging.equals("jar")) {
            Path jar = d.resolve(a + "-" + v + ".jar");
            try (var zip = new ZipOutputStream(Files.newOutputStream(jar))) {
                zip.putNextEntry(new ZipEntry("META-INF/MANIFEST.MF"));
                zip.write(("Manifest-Version: 1.0\nX-Fixture: " + g + ":" + a + ":" + v + "\n").getBytes(UTF_8));
            }
            files.add(jar);
        }
        // A repository a POM names is used only for files it publishes a checksum for.
        for (Path f : files) {
            byte[] sha1 = MessageDigest.getInstance("SHA-1").digest(Files.readAllBytes(f));
            Files.writeString(
                    f.resolveSibling(f.getFileName() + ".sha1"), HexFormat.of().formatHex(sha1));
        }
        List<String> versions = new ArrayList<>();
        try (var s = Files.list(ga)) {
            s.filter(Files::isDirectory)
                    .forEach(x -> versions.add(x.getFileName().toString()));
        }
        versions.sort(Versions::compare);
        StringBuilder meta = new StringBuilder(
                "<metadata><groupId>" + g + "</groupId><artifactId>" + a + "</artifactId><versioning><versions>");
        for (String x : versions) meta.append("<version>").append(x).append("</version>");
        Files.writeString(ga.resolve("maven-metadata.xml"), meta.append("</versions></versioning></metadata>"));
    }

    private static String deps(List<String> coords) {
        if (coords.isEmpty()) return "";
        StringBuilder b = new StringBuilder("<dependencies>");
        for (String c : coords) {
            String[] p = c.split(":");
            b.append("<dependency><groupId>")
                    .append(p[0])
                    .append("</groupId><artifactId>")
                    .append(p[1])
                    .append("</artifactId><version>")
                    .append(p[2])
                    .append("</version>")
                    .append(p.length > 3 ? "<classifier>" + p[3] + "</classifier>" : "")
                    .append("</dependency>");
        }
        return b.append("</dependencies>").toString();
    }

    /**
     * A Maven-repository file rewritten at its size with its modification time put back is digested
     * again, by its change time and identity where Java reads them and by its content where it does
     * not (Windows); a stamp taken within the racy window is not remembered.
     */
    @Test
    void aSameSizeSwapWithItsTimePutBackIsDigestedAgain(@TempDir Path dir) throws Exception {
        long later = Long.MAX_VALUE / 4;
        for (boolean changeTimes : FileStamp.CHANGE_TIMES ? new boolean[] {true, false} : new boolean[] {false}) {
            Path jar = dir.resolve("a-" + changeTimes + ".jar");
            Files.writeString(jar, "version 1.2.3");
            FileTime written = Files.getLastModifiedTime(jar);
            assertThat(Resolutions.digestOf(jar, later, changeTimes)).isEqualTo(sha256("version 1.2.3"));
            Thread.sleep(50); // past the change time's tick
            Files.writeString(jar, "version 1.2.4");
            Files.setLastModifiedTime(jar, written);
            assertThat(Resolutions.digestOf(jar, later, changeTimes))
                    .as("change times %s", changeTimes)
                    .isEqualTo(sha256("version 1.2.4"));
        }
        if (FileStamp.CHANGE_TIMES) {
            // Racy: digested at once after the write, then swapped in the same tick.
            Path jar = dir.resolve("racy.jar");
            Files.writeString(jar, "version 1.2.3");
            long now = System.currentTimeMillis();
            Resolutions.digestOf(jar, now, true);
            FileTime written = Files.getLastModifiedTime(jar);
            Files.writeString(jar, "version 1.2.4");
            Files.setLastModifiedTime(jar, written);
            assertThat(Resolutions.digestOf(jar, now, true)).isEqualTo(sha256("version 1.2.4"));
        }
    }

    private static String sha256(String text) throws Exception {
        return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(text.getBytes(UTF_8)));
    }
}
