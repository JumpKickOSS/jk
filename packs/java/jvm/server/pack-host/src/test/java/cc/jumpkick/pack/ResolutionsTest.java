// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.entry;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ResolutionsTest {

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
        List<Object> workspace = List.of(
                ws("guava"), ws("guava-testlib"), ws("guava-tests"), ws("guava-gwt"));
        read(members, dir, workspace, "guava", "");
        read(members, dir, workspace, "guava-testlib", "[java.dependencies]\nguava.workspace = true\n");
        read(members, dir, workspace, "guava-tests", "[java.test-dependencies]\nguava-testlib.workspace = true\n");
        read(members, dir, workspace, "guava-gwt", "[java.dependencies]\nguava.workspace = true\n");

        Map<String, String> served = new Resolutions(members).siblingModules(members.get("guava-tests"));

        assertThat(served)
                .containsOnly(
                        entry("com.google.guava:guava-testlib", "33.5.0-jre"),
                        entry("com.google.guava:guava", "33.5.0-jre"));
        assertThat(new Resolutions(members).siblingModules(members.get("guava"))).isEmpty();
    }

    private static Map<String, Object> ws(String name) {
        return J.obj("member", name, "name", name, "packs", List.of("java"));
    }

    private static void read(Members members, Path dir, List<Object> workspace, String name, String deps)
            throws Exception {
        Path d = Files.createDirectories(dir.resolve(name));
        Files.writeString(
                d.resolve("jk.toml"),
                "name = \"" + name + "\"\nversion = \"33.5.0-jre\"\n[java]\nversion = 17\ngroup = \"com.google.guava\"\n"
                        + deps);
        Map<String, Object> r = members.read(
                J.obj("member", name, "dir", d.toString(), "version", "33.5.0-jre", "workspace", workspace));
        assertThat(J.maps(r, "diagnostics")).isEmpty();
    }
}
