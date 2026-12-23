// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A published POM edge onto a workspace member is served by the member, found through the lock's rows. */
class PomSubstitutionTest {

    private static final Set<String> MEMBERS = Set.of("cc.jumpkick:lib", "cc.jumpkick:app");

    @TempDir
    Path tmp;

    @Test
    void a_member_behind_published_rows_is_found_however_deep_the_edge_is() throws Exception {
        lock(
                row("com.foo:middle:jar:", "com.foo:deeper:jar:@2.0"),
                row("com.foo:deeper:jar:", "cc.jumpkick:lib:jar:@1.0"));

        assertThat(PomSubstitution.membersBehindPublishedEdges(tmp, declared(), MEMBERS))
                .containsExactly("cc.jumpkick:lib");
    }

    @Test
    void a_lock_whose_rows_name_no_member_has_none_behind_them() throws Exception {
        lock(row("com.foo:middle:jar:", "com.foo:leaf:jar:@1.0"));

        assertThat(PomSubstitution.membersBehindPublishedEdges(tmp, declared(), MEMBERS))
                .isEmpty();
    }

    @Test
    void a_row_the_module_does_not_reach_adds_no_member() throws Exception {
        lock(
                row("com.foo:middle:jar:", "com.foo:leaf:jar:@1.0"),
                row("com.foo:other:jar:", "cc.jumpkick:lib:jar:@1.0"));

        assertThat(PomSubstitution.membersBehindPublishedEdges(tmp, declared(), MEMBERS))
                .isEmpty();
    }

    @Test
    void no_lock_and_an_unreadable_one_name_no_member() throws Exception {
        assertThat(PomSubstitution.membersBehindPublishedEdges(tmp, declared(), MEMBERS))
                .isEmpty();
        Files.writeString(tmp.resolve("jk-lock.toml"), "not [ toml");
        assertThat(PomSubstitution.membersBehindPublishedEdges(tmp, declared(), MEMBERS))
                .isEmpty();
    }

    /** What a module whose one dependency is the published {@code com.foo:middle} declares. */
    private List<Dependency> declared() throws Exception {
        Path manifest = tmp.resolve("app/jk.toml");
        Files.createDirectories(manifest.getParent());
        Files.writeString(manifest, """
                name = "app"
                version = "1.0"

                [java]
                group = "cc.jumpkick"
                version = 25

                [java.dependencies]
                middle = "com.foo:middle:1.0"
                """);
        return JkBuildParser.parse(manifest).dependencies().of(Scope.MAIN);
    }

    private void lock(String... rows) throws Exception {
        Files.writeString(tmp.resolve("jk-lock.toml"), """
                version = 1
                generated-by = "test"
                resolution-algorithm = "pubgrub-v1"

                """ + String.join("\n", rows));
    }

    private static String row(String name, String dep) {
        return """
                [[artifact]]
                name     = "%s"
                version  = "1.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:00"
                scopes   = ["main"]
                deps = [
                  "%s",
                ]
                """.formatted(name, dep);
    }
}
