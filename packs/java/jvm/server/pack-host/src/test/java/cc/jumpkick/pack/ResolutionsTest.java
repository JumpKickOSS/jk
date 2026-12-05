// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.entry;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.JdkPin;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.WorkspaceMerge;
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
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.HashMap;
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

    /** jk lock after jk self update: a member's lock text that differs only in its writer keeps its text. */
    @Test
    void a_lock_that_differs_only_in_its_writer_is_the_same_lock() {
        String old = "version = 1\ngenerated-by = \"jk 0.70.1\"\nresolution-algorithm = \"pubgrub-v1\"\n";
        String now = "version = 1\ngenerated-by = \"jk 0.70.2\"\nresolution-algorithm = \"pubgrub-v1\"\n";
        assertThat(MemberLockText.sameButWriter(old, now)).isTrue();
        assertThat(MemberLockText.sameButWriter(old.replace("\n", "\r\n"), now)).isTrue();
        assertThat(MemberLockText.sameButWriter(old, now.replace("pubgrub-v1", "other")))
                .isFalse();
        assertThat(MemberLockText.sameButWriter(null, now)).isFalse();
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
    }

    /**
     * Members solve together, and what the resolve says comes out in member order as a
     * one-at-a-time pass says it: each member's diagnostic at its place, the lock's sections in
     * member order, one progress event per solved member, counted in order.
     */
    @Test
    void a_resolves_diagnostics_sections_and_progress_follow_member_order(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<String> names = List.of("a", "b", "c", "d", "e", "f");
        List<Object> workspace = new ArrayList<>();
        for (String n : names) workspace.add(ws(n));
        for (String n : names) read(members, dir, workspace, n, "");
        String text = "version = 1\ngenerated-by = \"jk test\"\nresolution-algorithm = \"pubgrub-v1\"\n";
        Map<String, Object> sections = new LinkedHashMap<>();
        for (String n : List.of("f", "e", "c", "a")) sections.put(n, text);
        List<String> ids = List.of("f", "missing", "a", "b", "e", "c", "d");
        List<String> said = new ArrayList<>();
        Map<String, Object> answer = new Resolutions(members)
                .resolve(
                        J.obj("mode", "frozen", "members", ids, "lock", J.obj("members", sections)),
                        (type, fields) -> said.add(type + " " + fields.getOrDefault("done", fields.get("text"))));
        assertThat(J.maps(answer, "diagnostics"))
                .extracting(d -> String.valueOf(d.get("message")))
                .containsExactly(
                        "member missing was not read",
                        "the lock does not cover b (frozen): resolve without --frozen to add it",
                        "the lock does not cover d (frozen): resolve without --frozen to add it");
        assertThat(said)
                .containsExactly("label resolving 7 members", "progress 1", "progress 2", "progress 3", "progress 4");
        assertThat(J.map(J.map(answer, "lock"), "members").keySet()).containsExactly("f", "e", "c", "a");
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
        String text = "version = 1\ngenerated-by = \"jk test\"\nresolution-algorithm = \"pubgrub-v1\"\n";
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
                        J.obj("members", Map.of("a", text))),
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
        read(members, dir, workspace, "app", "[java.quarkus]\nversion = \"3.40.1\"\n");
        read(members, dir, workspace, "lib", "");

        Members.Member app = members.get("app");
        assertThat(MemberSolve.conditionalRules(app.build(), app.dir()))
                .containsExactly(new ConditionalDependencies.Rule(
                        "META-INF/quarkus-extension.properties", "conditional-dependencies", "dependency-condition"));
        Members.Member lib = members.get("lib");
        assertThat(MemberSolve.conditionalRules(lib.build(), lib.dir())).isEmpty();
    }

    /**
     * A version a migration moves is said with its reason: the platform that manages the new one,
     * else every package the new lock records as depending on it, else the manifest.
     */
    @Test
    void a_moved_row_is_said_with_why_the_new_lock_holds_its_version() {
        Lockfile now = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.70.0"
                resolution-algorithm = "pubgrub-v1"
                jk-min = "0.52.0"

                [[artifact]]
                name     = "org.demo:core:jar:"
                version  = "4.0.9"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
                pinned-by = "org.demo:bom:1.0"
                scopes   = ["main"]
                deps = ["org.demo:runtime:jar:@4.1.2"]

                [[artifact]]
                name     = "org.demo:other:jar:"
                version  = "2.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
                scopes   = ["main"]
                deps = ["org.demo:runtime:jar:@4.1.2"]

                [[artifact]]
                name     = "org.demo:runtime:jar:"
                version  = "4.1.2"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
                scopes   = ["main"]

                [[artifact]]
                name     = "org.demo:root:jar:"
                version  = "1.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
                scopes   = ["main"]
                """);
        Map<String, Lockfile.Artifact> rows = new HashMap<>();
        for (Lockfile.Artifact a : now.artifacts()) rows.put(a.moduleArtifact(), a);
        assertThat(LockMoves.reason(now, rows.get("core"))).isEqualTo("managed at this version by org.demo:bom:1.0");
        assertThat(LockMoves.reason(now, rows.get("runtime")))
                .isEqualTo("what org.demo:core 4.0.9, org.demo:other 2.0 depend on; nothing kept the old version");
        assertThat(LockMoves.reason(now, rows.get("root"))).isEqualTo("the manifest asks for this version");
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
     * The Java jk's [jdk] is not carried; the note says why and how to pin it here: the suggestion
     * as a preference, a requirement with --exact.
     */
    @Test
    void the_old_locks_jdk_is_named_with_the_command_that_pins_it() {
        assertThat(OldLockJdk.note(null)).isNull();
        assertThat(OldLockJdk.note(new JdkPin("", "", "", ""))).isNull();
        assertThat(OldLockJdk.note(JdkPin.suggested("temurin", "25.0.4.1")))
                .contains("suggested the JDK temurin-25.0.4.1; this lock does not carry it")
                .contains("any JDK of that line")
                .endsWith("`jk toolchain pin jdk temurin-25.0.4.1`");
        assertThat(OldLockJdk.note(new JdkPin("", "", "zulu", "21.0.5")))
                .isEqualTo("the Java jk's lock required the JDK zulu-21.0.5; this lock does not carry it:"
                        + " to require it again, `jk toolchain pin jdk zulu-21.0.5 --exact`");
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
                        PlatformPolicy.ENFORCED, UnmappedPolicy.MEDIATE, PomRepositoriesPolicy.USE, List.of()));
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
     * a lock-mode solve keeps the version the lock holds, and a version below jk's floor is the floor.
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

        Lockfile kept = LockfileReader.parse(
                "version = 1\ngenerated-by = \"jk 0.70.1\"\nresolution-algorithm = \"pubgrub-v1\"\nkotlin = \"2.4.15\"\n");
        assertThat(MemberSolve.tools(floating.build(), kept, repos).kotlin()).isEqualTo("2.4.15");
        Members.Member below = kotlin(dir, "below", "2.3.21");
        assertThat(MemberSolve.tools(below.build(), null, repos).kotlin()).isEqualTo("2.4.10");
        // "2.4" names the release 2.4, below the floor (the Java jk's lock wrote 2.4.10 for it).
        assertThat(MemberSolve.tools(kotlin(dir, "short", "2.4").build(), null, repos)
                        .kotlin())
                .isEqualTo("2.4.10");
        assertThat(MemberSolve.tools(solo(dir, "java", "").build(), null, repos))
                .isEqualTo(LanguageRuntimeInject.ToolVersions.NONE);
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
        Map<String, Object> root = J.obj(
                "java",
                J.obj(
                        "repositories", J.obj("extra", J.obj("url", "https://extra.example/maven")),
                        "resolve", J.obj("platform", "floor", "unmapped", "mediate")));
        Map<String, Object> app =
                J.obj("resolve", J.obj("unmapped", "strict"), "repositories", J.obj("fx", "https://fx.example/maven"));
        Map<String, Object> lib = J.obj("repositories", J.obj("libs", "https://libs.example/maven"));
        member(members, dir, workspace, "app", root, app);
        member(members, dir, workspace, "lib", root, lib);

        Members.Member m = members.get("app");
        assertThat(MemberSolve.settings(members, m, m.build()))
                .isEqualTo(new MemberSolve.Settings(
                        PlatformPolicy.FLOOR, UnmappedPolicy.STRICT, PomRepositoriesPolicy.USE, List.of()));
        assertThat(MemberSolve.repositories(members, m, m.build()).repositories())
                .extracting(r -> r.name())
                .containsExactly("extra", "fx", "libs");
        assertThat(MemberSolve.settings(m.build(), m.dir()).platform()).isEqualTo(PlatformPolicy.ENFORCED);
    }

    private static void member(
            Members members,
            Path dir,
            List<Object> workspace,
            String name,
            Map<String, Object> rootTables,
            Map<String, Object> pack)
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
            r.forEach((k, v) -> toml.append(k).append(" = \"").append(v).append("\"\n"));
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
                "rootTables",
                rootTables,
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
                        new WorkspaceMerge.Applied(m.build(), Set.of()),
                        Map.of(),
                        MemberSolve.settings(m.build(), m.dir()),
                        tools)
                .lock(m.build(), "test");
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
                    .append("</version></dependency>");
        }
        return b.append("</dependencies>").toString();
    }
}
