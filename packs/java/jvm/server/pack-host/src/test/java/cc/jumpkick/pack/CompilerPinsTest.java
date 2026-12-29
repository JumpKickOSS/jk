// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.PubGrubResolver;
import cc.jumpkick.version.LanguageCompiler;
import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.BrokenBarrierException;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.Consumer;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A Kotlin compiler plugin's jar is code the compiler runs: the lock pins it by digest (a
 * plugin row), a relock keeps the pin it holds, and a compile fetches only the bytes the pin
 * names, refusing a jar no row pins.
 */
class CompilerPinsTest {

    private static final String G = "org.jetbrains.kotlin";
    private static final String A = "kotlin-serialization-compiler-plugin-embeddable";
    private static final String V = "2.4.21";

    @Test
    void the_lock_pins_a_declared_kotlin_compiler_plugin_and_a_compile_fetches_only_its_bytes(@TempDir Path dir)
            throws Exception {
        Path repo = dir.resolve("repo");
        byte[] jar = "the plugin's bytes".getBytes(StandardCharsets.UTF_8);
        publish(repo, jar);
        Members.Member m = member(dir);
        Lockfile empty = Lockfile.EMPTY;
        RepoGroup repos = repos(repo, dir.resolve("cas"));

        Lockfile pinned = CompilerPins.pin(empty, null, m, repos);
        Coordinate c = Coordinate.of(G, A, V);
        assertThat(CompilerPins.pinned(pinned, c)).isEqualTo(Hashing.sha256Hex(jar));
        assertThat(pinned.plugins()).singleElement().satisfies(row -> {
            assertThat(row.coordinate()).isEqualTo(G + ":" + A);
            assertThat(row.version()).isEqualTo(V);
        });

        // A relock keeps the pin it holds: the previous row stands, the jar is not read again.
        String other = "0".repeat(64);
        Lockfile previous = Lockfile.EMPTY.withPlugins(
                List.of(Lockfile.PluginEntry.fetched(G + ":" + A, V, "sha256:" + other, LockRows.CENTRAL)));
        assertThat(CompilerPins.pinned(CompilerPins.pin(empty, previous, m, repos), c))
                .isEqualTo(other);

        // A compile fetches with the pin, and refuses what no row pins.
        Resolutions.Resolved r = resolved(pinned);
        assertThat(Langs.kotlinPlugins(m, r, V, repos))
                .singleElement()
                .satisfies(p -> assertThat(Files.readAllBytes(p.jar())).isEqualTo(jar));
        assertThatThrownBy(() -> Langs.kotlinPlugins(m, resolved(empty), V, repos))
                .hasMessageContaining("is not pinned by digest in jk-lock.toml: run `jk lock`");
        // Bytes that are not the pinned ones are not taken.
        assertThatThrownBy(() -> Langs.kotlinPlugins(m, resolved(previous), V, repos))
                .hasMessageContaining("jk-lock.toml pins sha256 " + other);
    }

    @Test
    void a_member_that_compiles_no_kotlin_pins_nothing(@TempDir Path dir) throws Exception {
        Members.Member m = member(dir);
        Files.delete(dir.resolve("m/src/main/kotlin/Main.kt"));
        Lockfile empty = Lockfile.EMPTY;
        assertThat(CompilerPins.pin(empty, null, m, repos(dir.resolve("repo"), dir.resolve("cas"))))
                .isSameAs(empty);
    }

    /** A member that names no Kotlin has jk's compiler and the library its dependencies bring. */
    @Test
    void a_library_too_old_or_not_there_is_refused_by_the_lock(@TempDir Path dir) throws Exception {
        Members.Member m = member(dir, "");
        Lockfile old =
                LockRows.lock(LockRows.jar("org.jetbrains.kotlin:kotlin-stdlib", "2.1.21", "0".repeat(64), Scope.MAIN));
        RepoGroup repos = repos(dir.resolve("repo"), dir.resolve("cas"));
        String add = "Add kotlin = \"" + LanguageCompiler.KOTLIN.standard() + "\" to [java]";
        assertThatThrownBy(() -> CompilerPins.pinAll(old, null, m, repos, CompilerWarm.OFF, w -> {}))
                .hasMessageContaining("kotlin-stdlib 2.1.21 on the class path is older than")
                .hasMessageContaining(add);
        // A processor's library is on a path of its own, never the member's.
        Lockfile none = LockRows.lock(
                LockRows.jar("org.jetbrains.kotlin:kotlin-stdlib", "2.5.0", "0".repeat(64), Scope.PROCESSOR));
        assertThatThrownBy(() -> CompilerPins.pinAll(none, null, m, repos, CompilerWarm.OFF, w -> {}))
                .hasMessageContaining("no kotlin-stdlib on the class path")
                .hasMessageContaining(add);
    }

    /**
     * A compiler's closure (Groovy's, here) is pinned as a tool closure row with a row per jar,
     * and a compile's closure is held to it: the pinned bytes pass, other bytes are refused naming
     * the jar, and a lock with no closure row for the compiler is said, the compile going on.
     */
    @Test
    void a_compilers_closure_is_pinned_and_held_to_the_lock(@TempDir Path dir) throws Exception {
        String v = LanguageCompiler.GROOVY.standard();
        Path repo = dir.resolve("repo");
        byte[] bytes = "groovy's bytes".getBytes(StandardCharsets.UTF_8);
        Path d = Files.createDirectories(repo.resolve("org/apache/groovy/groovy/" + v));
        Files.write(d.resolve("groovy-" + v + ".jar"), bytes);
        Files.writeString(
                d.resolve("groovy-" + v + ".pom"),
                "<project><groupId>org.apache.groovy</groupId><artifactId>groovy</artifactId><version>" + v
                        + "</version></project>");
        Files.writeString(
                repo.resolve("org/apache/groovy/groovy/maven-metadata.xml"),
                "<metadata><groupId>org.apache.groovy</groupId><artifactId>groovy</artifactId><versioning><versions><version>"
                        + v + "</version></versions></versioning></metadata>");
        Path m0 = Files.createDirectories(dir.resolve("g"));
        Files.createDirectories(m0.resolve("src/main/groovy"));
        Files.writeString(m0.resolve("src/main/groovy/A.groovy"), "class A {}\n");
        Files.writeString(
                m0.resolve("jk.toml"),
                "name = \"g\"\nversion = \"1.0.0\"\n[java]\ngroup = \"dev.example\"\nversion = 25\n");
        Members members = new Members(() -> "s");
        members.read(J.obj(
                "member",
                "g",
                "dir",
                m0.toString(),
                "version",
                "1.0.0",
                "workspace",
                List.of(J.obj("member", "g", "name", "g", "packs", List.of("java")))));
        Members.Member m = members.get("g");

        Lockfile pinned = CompilerPins.pinCompilers(
                Lockfile.EMPTY, null, m, repos(repo, dir.resolve("cas")), CompilerWarm.OFF, SILENT);
        assertThat(pinned.tools()).hasSize(2);
        assertThat(pinned.tools().getFirst().isClosure()).isTrue();
        String sha = Hashing.sha256Hex(bytes);
        assertThat(pinned.tools().get(1).sha256Hex(null)).isEqualTo(sha);
        // A relock keeps the closure it holds.
        assertThat(CompilerPins.pinCompilers(
                                Lockfile.EMPTY,
                                pinned,
                                m,
                                repos(dir.resolve("empty"), dir.resolve("cas2")),
                                CompilerWarm.OFF,
                                SILENT)
                        .tools())
                .isEqualTo(pinned.tools());

        Path jar = d.resolve("groovy-" + v + ".jar");
        Langs.Tool good = new Langs.Tool(v, List.of(jar), List.of(), Map.of(), "x", Map.of(jar, sha));
        assertThat(CompilerPins.check(m, pinned, Map.of("Groovy", good))).isEmpty();
        Langs.Tool other = new Langs.Tool(v, List.of(jar), List.of(), Map.of(), "x", Map.of(jar, "0".repeat(64)));
        assertThatThrownBy(() -> CompilerPins.check(m, pinned, Map.of("Groovy", other)))
                .hasMessageContaining("groovy-" + v + ".jar")
                .hasMessageContaining("is not a jar jk-lock.toml pins");
        assertThat(CompilerPins.check(m, Lockfile.EMPTY, Map.of("Groovy", good)))
                .singleElement()
                .asString()
                .contains("does not pin the Groovy compiler " + v + " by digest");
    }

    /**
     * A compiler's closure jars are fetched at once, not one after another, and pinned as before:
     * the closure row names every jar, then a row per jar in resolution order. The repository here
     * answers no jar until all three are asked for together; one at a time, the first would wait
     * out the barrier and the closure would go unpinned.
     */
    @Test
    void a_compilers_closure_jars_are_fetched_at_once(@TempDir Path dir) throws Exception {
        String v = LanguageCompiler.GROOVY.standard();
        Path repo = dir.resolve("repo");
        artifact(repo, "org.apache.groovy", "groovy", v, """
                <dependencies>
                  <dependency><groupId>dev.example</groupId><artifactId>a</artifactId><version>1.0</version></dependency>
                  <dependency><groupId>dev.example</groupId><artifactId>b</artifactId><version>1.0</version></dependency>
                </dependencies>""");
        artifact(repo, "dev.example", "a", "1.0", "");
        artifact(repo, "dev.example", "b", "1.0", "");
        CyclicBarrier together = new CyclicBarrier(3);
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool());
        server.createContext("/", ex -> {
            Path file = repo.resolve(ex.getRequestURI().getPath().substring(1));
            try {
                if (file.toString().endsWith(".jar")) together.await(10, TimeUnit.SECONDS);
                if (!Files.isRegularFile(file)) {
                    ex.sendResponseHeaders(404, -1);
                } else {
                    byte[] body = Files.readAllBytes(file);
                    ex.sendResponseHeaders(200, body.length);
                    ex.getResponseBody().write(body);
                }
            } catch (InterruptedException | BrokenBarrierException | TimeoutException e) {
                ex.sendResponseHeaders(500, -1);
            } finally {
                ex.close();
            }
        });
        server.start();
        System.setProperty("jk.m2.local", dir.resolve("m2").toString());
        try {
            Members.Member m = groovyMember(dir);
            RepoGroup.clearProcessFetchCache();
            RepoGroup repos = RepoGroup.of(new MavenRepo(
                    "central",
                    URI.create("http://127.0.0.1:" + server.getAddress().getPort() + "/"),
                    new Http(),
                    new Cas(dir.resolve("cas")),
                    RepoCredential.ANONYMOUS,
                    false));

            Lockfile pinned = CompilerPins.pinCompilers(Lockfile.EMPTY, null, m, repos, CompilerWarm.OFF, SILENT);

            assertThat(pinned.tools()).hasSize(4);
            assertThat(pinned.tools().getFirst().closure())
                    .containsExactly("dev.example:a:1.0", "dev.example:b:1.0", "org.apache.groovy:groovy:" + v);
            // A row per jar in the solve's own order, as one fetch after another gave them.
            List<String> solved = new ArrayList<>();
            new PubGrubResolver(repos)
                    .resolve(List.of(new Dependency("org.apache.groovy:groovy", VersionSelector.parse("=" + v))))
                    .modules()
                    .values()
                    .forEach(mod -> solved.add(
                            mod.coordinate().module() + ":" + mod.coordinate().version()));
            assertThat(pinned.tools().subList(1, 4))
                    .extracting(row -> row.coordinate() + ":" + row.version())
                    .containsExactlyElementsOf(solved);
            for (ToolEntry row : pinned.tools().subList(1, 4)) {
                String jar = row.coordinate().replace('.', '/').replace(':', '/') + "/" + row.version();
                String name =
                        row.coordinate().substring(row.coordinate().indexOf(':') + 1) + "-" + row.version() + ".jar";
                assertThat(row.sha256Hex(null))
                        .isEqualTo(Hashing.sha256Hex(
                                Files.readAllBytes(repo.resolve(jar).resolve(name))));
            }
        } finally {
            System.clearProperty("jk.m2.local");
            server.stop(0);
        }
    }

    /**
     * Offline, a jar of the compiler's closure that this machine lacks fails the lock, naming it: left
     * out, the closure would read as whole and the compiler run without the jar. A dependency that is
     * a POM alone has none to lack. Without the compiler's POMs there is no closure: the lock goes
     * without it, and says so.
     */
    @Test
    void offline_a_compilers_closure_is_pinned_whole_or_not_at_all(@TempDir Path dir) throws Exception {
        String v = LanguageCompiler.GROOVY.standard();
        Path repo = dir.resolve("repo");
        artifact(repo, "org.apache.groovy", "groovy", v, """
                <dependencies>
                  <dependency><groupId>dev.example</groupId><artifactId>a</artifactId><version>1.0</version></dependency>
                  <dependency><groupId>dev.example</groupId><artifactId>all</artifactId><version>1.0</version></dependency>
                </dependencies>""");
        artifact(repo, "dev.example", "a", "1.0", "");
        artifact(repo, "dev.example", "all", "1.0", "<packaging>pom</packaging>");
        Files.delete(repo.resolve("dev/example/all/1.0/all-1.0.jar"));
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", ex -> {
            Path file = repo.resolve(ex.getRequestURI().getPath().substring(1));
            byte[] body = Files.isRegularFile(file) ? Files.readAllBytes(file) : new byte[0];
            ex.sendResponseHeaders(body.length > 0 ? 200 : 404, body.length > 0 ? body.length : -1);
            ex.getResponseBody().write(body);
            ex.close();
        });
        server.start();
        System.setProperty("jk.m2.local", dir.resolve("m2").toString());
        try {
            Members.Member m = groovyMember(dir);
            URI at = URI.create("http://127.0.0.1:" + server.getAddress().getPort() + "/");
            RepoGroup.clearProcessFetchCache();
            List<String> said = new ArrayList<>();
            Lockfile whole = CompilerPins.pinCompilers(
                    Lockfile.EMPTY, null, m, remote(at, dir.resolve("cas")), CompilerWarm.OFF, said::add);
            assertThat(whole.tools().getFirst().closure())
                    .containsExactly("dev.example:a:1.0", "org.apache.groovy:groovy:" + v);

            SessionContext.installConfig(JkConfig.empty().withOffline(true));
            RepoGroup.clearProcessFetchCache();
            assertThat(CompilerPins.pinCompilers(
                                    Lockfile.EMPTY,
                                    null,
                                    m,
                                    remote(at, dir.resolve("cas")),
                                    CompilerWarm.OFF,
                                    said::add)
                            .tools())
                    .as("every jar is here, and the POM-only dependency has none")
                    .isEqualTo(whole.tools());

            RepoGroup.clearProcessFetchCache();
            RepoGroup lacking = remote(at, dir.resolve("cas"));
            Files.delete(lacking.tryFetchArtifact(Coordinate.of("dev.example", "a", "1.0"))
                    .orElseThrow()
                    .fetched()
                    .cachePath());
            RepoGroup.clearProcessFetchCache();
            assertThatThrownBy(() ->
                            CompilerPins.pinCompilers(Lockfile.EMPTY, null, m, lacking, CompilerWarm.OFF, said::add))
                    .hasMessageContaining("the Groovy compiler org.apache.groovy:groovy:" + v)
                    .hasMessageContaining("dev.example:a:1.0");
            assertThat(said).isEmpty();

            RepoGroup.clearProcessFetchCache();
            assertThat(CompilerPins.pinCompilers(
                                    Lockfile.EMPTY,
                                    null,
                                    m,
                                    remote(at, dir.resolve("cas-of-nothing")),
                                    CompilerWarm.OFF,
                                    said::add)
                            .tools())
                    .isEmpty();
            assertThat(said)
                    .singleElement()
                    .asString()
                    .contains("the Groovy compiler " + v + " is left unpinned in jk-lock.toml", "jk lock");
        } finally {
            SessionContext.reset();
            RepoGroup.clearProcessFetchCache();
            System.clearProperty("jk.m2.local");
            server.stop(0);
        }
    }

    private static RepoGroup remote(URI at, Path cas) {
        return RepoGroup.of(new MavenRepo("central", at, new Http(), new Cas(cas), RepoCredential.ANONYMOUS, false));
    }

    private static final Consumer<String> SILENT = line -> {};

    /** {@code g:a:v} in {@code repo}: its jar (its own bytes), its POM with {@code deps}, their SHA-1s, its version list. */
    private static void artifact(Path repo, String g, String a, String v, String deps) throws Exception {
        Path d = Files.createDirectories(repo.resolve(g.replace('.', '/') + "/" + a + "/" + v));
        Files.writeString(d.resolve(a + "-" + v + ".jar"), g + ":" + a + ":" + v);
        Files.writeString(
                d.resolve(a + "-" + v + ".pom"),
                "<project><modelVersion>4.0.0</modelVersion><groupId>" + g + "</groupId><artifactId>" + a
                        + "</artifactId><version>" + v + "</version>" + deps + "</project>");
        for (String file : List.of(a + "-" + v + ".jar", a + "-" + v + ".pom")) {
            Files.writeString(d.resolve(file + ".sha1"), Hashing.hashHex("SHA-1", Files.readAllBytes(d.resolve(file))));
        }
        Files.writeString(
                d.getParent().resolve("maven-metadata.xml"),
                "<metadata><groupId>" + g + "</groupId><artifactId>" + a
                        + "</artifactId><versioning><versions><version>" + v
                        + "</version></versions></versioning></metadata>");
    }

    /** KSP is a compiler of a Kotlin member with processors, held to the lock as the others are; of no other member. */
    @Test
    void ksp_is_pinned_for_a_kotlin_member_with_processors(@TempDir Path dir) throws Exception {
        assertThat(CompilerPins.compilers(member(dir), Lockfile.EMPTY))
                .extracting(CompilerPins.Compiler::name)
                .containsExactly("Kotlin");
        Path d = Files.createDirectories(dir.resolve("k/src/main/kotlin"))
                .resolve("../../..")
                .normalize();
        Files.writeString(d.resolve("src/main/kotlin/Main.kt"), "fun main() {}\n");
        Files.writeString(
                d.resolve("jk.toml"),
                "name = \"k\"\n[java]\nversion = 25\n[java.build]\nksp-version = \"2.3.9\"\n"
                        + "[java.processor-dependencies]\nproc = \"com.open:proc:1.0\"\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "k", "dir", d.toString()));
        Members.Member m = members.get("k");
        CompilerPins.Compiler ksp = CompilerPins.compilers(m, Lockfile.EMPTY).getLast();
        assertThat(ksp.name()).isEqualTo("KSP");
        assertThat(ksp.root().toGav())
                .contains("symbol-processing-aa-embeddable")
                .contains("2.3.9");

        ToolEntry pin = ToolEntry.single(ksp.root(), "ab".repeat(32));
        Lockfile lock = Lockfile.EMPTY.withTools(List.of(
                ToolEntry.closureOf(ksp.root(), List.of(), null, List.of(ClosureJar.everywhere(ksp.root()))), pin));
        Path jar = d.resolve("ksp.jar");
        Langs.Tool other = new Langs.Tool("2.3.9", List.of(jar), List.of(), Map.of(), "x", Map.of(jar, "0".repeat(64)));
        assertThatThrownBy(() -> CompilerPins.check(m, lock, Map.of("KSP", other)))
                .isInstanceOf(CompilerPins.Unpinned.class)
                .hasMessageContaining("the KSP compiler's ksp.jar");
    }

    /** A member that compiles Groovy, at jk's default Groovy. */
    /** A Groovy only the dependencies bring may be older than jk drives: the person is told which compiler runs. */
    @Test
    void a_groovy_the_dependencies_bring_below_the_floor_is_said() {
        assertThat(Langs.groovyRaised("4.0.29"))
                .isEqualTo("Groovy 4.0.29, which the dependencies bring, is older than 5.0, the oldest release jk"
                        + " supports here, so 6.0.2 compiles the Groovy sources — set groovy = \"6.0.2\" under [java]");
        assertThat(Langs.groovyRaised("5.0.4")).isNull();
    }

    private static Members.Member groovyMember(Path dir) throws Exception {
        Path m0 = Files.createDirectories(dir.resolve("g"));
        Files.createDirectories(m0.resolve("src/main/groovy"));
        Files.writeString(m0.resolve("src/main/groovy/A.groovy"), "class A {}\n");
        Files.writeString(
                m0.resolve("jk.toml"),
                "name = \"g\"\nversion = \"1.0.0\"\n[java]\ngroup = \"dev.example\"\nversion = 25\n");
        Members members = new Members(() -> "s");
        members.read(J.obj(
                "member",
                "g",
                "dir",
                m0.toString(),
                "version",
                "1.0.0",
                "workspace",
                List.of(J.obj("member", "g", "name", "g", "packs", List.of("java")))));
        return members.get("g");
    }

    private static void publish(Path repo, byte[] jar) throws Exception {
        Path d = Files.createDirectories(repo.resolve(G.replace('.', '/') + "/" + A + "/" + V));
        Files.write(d.resolve(A + "-" + V + ".jar"), jar);
        Files.writeString(
                d.resolve(A + "-" + V + ".pom"),
                "<project><groupId>" + G + "</groupId><artifactId>" + A + "</artifactId><version>" + V
                        + "</version></project>");
    }

    private static RepoGroup repos(Path repo, Path cas) {
        RepoGroup.clearProcessFetchCache();
        return RepoGroup.of(
                new MavenRepo("central", repo.toUri(), new Http(), new Cas(cas), RepoCredential.ANONYMOUS, false));
    }

    private static Members.Member member(Path dir) throws Exception {
        return member(dir, """
                kotlin = "%s"
                [[java.kotlin-plugins]]
                coordinate = "%s:%s"
                """.formatted(V, G, A));
    }

    private static Members.Member member(Path dir, String more) throws Exception {
        Path d = Files.createDirectories(dir.resolve("m"));
        Files.createDirectories(d.resolve("src/main/kotlin"));
        Files.writeString(d.resolve("src/main/kotlin/Main.kt"), "fun main() {}\n");
        Files.writeString(d.resolve("jk.toml"), """
                name = "ser"
                version = "1.0.0"
                [java]
                group = "dev.example"
                version = 25
                """ + more);
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj(
                "member",
                "ser",
                "dir",
                d.toString(),
                "version",
                "1.0.0",
                "workspace",
                List.of(J.obj("member", "ser", "name", "ser", "packs", List.of("java")))));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
        return members.get("ser");
    }

    private static Resolutions.Resolved resolved(Lockfile lock) {
        return new Resolutions.Resolved(
                lock, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                false, false);
    }
}
