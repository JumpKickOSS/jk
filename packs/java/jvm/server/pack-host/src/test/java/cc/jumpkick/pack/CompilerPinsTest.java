// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.groovy.GroovyResolver;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A Kotlin compiler plugin's jar is code the compiler runs: the lock pins it by digest ({@code
 * [[plugin]]}), a relock keeps the pin it holds, and a compile fetches only the bytes the pin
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
        Lockfile empty = lock("");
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
        Lockfile previous = lock("""
                [[plugin]]
                coordinate = "%s:%s"
                version    = "%s"
                source     = "central+https://repo.maven.apache.org/maven2/"
                checksum   = "sha256:%s"
                """.formatted(G, A, V, other));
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
        Lockfile empty = lock("");
        assertThat(CompilerPins.pin(empty, null, m, repos(dir.resolve("repo"), dir.resolve("cas"))))
                .isSameAs(empty);
    }

    /**
     * A compiler's closure (Groovy's, here) is pinned as a [[tool]] closure row with a row per jar,
     * and a compile's closure is held to it: the pinned bytes pass, other bytes are refused naming
     * the jar, and a lock with no closure row for the compiler is said, the compile going on.
     */
    @Test
    void a_compilers_closure_is_pinned_and_held_to_the_lock(@TempDir Path dir) throws Exception {
        String v = GroovyResolver.floored(GroovyResolver.DEFAULT_VERSION);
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

        Lockfile pinned = CompilerPins.pinCompilers(lock(""), null, m, repos(repo, dir.resolve("cas")));
        assertThat(pinned.tools()).hasSize(2);
        assertThat(pinned.tools().getFirst().isClosure()).isTrue();
        String sha = Hashing.sha256Hex(bytes);
        assertThat(pinned.tools().get(1).sha256Hex(null)).isEqualTo(sha);
        // A relock keeps the closure it holds.
        assertThat(CompilerPins.pinCompilers(lock(""), pinned, m, repos(dir.resolve("empty"), dir.resolve("cas2")))
                        .tools())
                .isEqualTo(pinned.tools());

        Path jar = d.resolve("groovy-" + v + ".jar");
        Langs.Tool good = new Langs.Tool(v, List.of(jar), List.of(), Map.of(), "x", Map.of(jar, sha));
        assertThat(CompilerPins.check(m, pinned, Map.of("Groovy", good))).isEmpty();
        Langs.Tool other = new Langs.Tool(v, List.of(jar), List.of(), Map.of(), "x", Map.of(jar, "0".repeat(64)));
        assertThatThrownBy(() -> CompilerPins.check(m, pinned, Map.of("Groovy", other)))
                .hasMessageContaining("groovy-" + v + ".jar")
                .hasMessageContaining("is not a jar jk-lock.toml pins");
        assertThat(CompilerPins.check(m, lock(""), Map.of("Groovy", good)))
                .singleElement()
                .asString()
                .contains("does not pin the Groovy compiler " + v + " by digest");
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
        Path d = Files.createDirectories(dir.resolve("m"));
        Files.createDirectories(d.resolve("src/main/kotlin"));
        Files.writeString(d.resolve("src/main/kotlin/Main.kt"), "fun main() {}\n");
        Files.writeString(d.resolve("jk.toml"), """
                name = "ser"
                version = "1.0.0"
                [java]
                group = "dev.example"
                version = 25
                kotlin = "%s"
                [[java.kotlin-plugins]]
                coordinate = "%s:%s"
                """.formatted(V, G, A));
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

    private static Lockfile lock(String rows) {
        return LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.70.0"
                resolution-algorithm = "pubgrub-v1"
                jk-min = "0.52.0"

                """ + rows);
    }

    private static Resolutions.Resolved resolved(Lockfile lock) {
        return new Resolutions.Resolved(
                lock, "", List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false, false);
    }
}
