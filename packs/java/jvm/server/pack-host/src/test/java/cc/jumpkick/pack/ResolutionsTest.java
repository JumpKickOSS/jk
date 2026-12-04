// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.entry;

import cc.jumpkick.lock.JdkPin;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.resolver.ConditionalDependencies;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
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
        assertThat(Resolutions.conditionalRules(app.build(), app.dir()))
                .containsExactly(new ConditionalDependencies.Rule(
                        "META-INF/quarkus-extension.properties", "conditional-dependencies", "dependency-condition"));
        Members.Member lib = members.get("lib");
        assertThat(Resolutions.conditionalRules(lib.build(), lib.dir())).isEmpty();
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
}
