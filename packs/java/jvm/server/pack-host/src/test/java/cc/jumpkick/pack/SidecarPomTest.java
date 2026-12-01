// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The POM the pack writes beside a jk workspace member's jar is the one jk's packaging writes
 * there ({@code InstallPlans.renderedPomBytes}): a sibling that launches the jar as a worker reads
 * its runtime classpath from it.
 */
class SidecarPomTest {

    private static void write(Path file, String text) throws IOException {
        Files.createDirectories(file.getParent());
        Files.writeString(file, text, StandardCharsets.UTF_8);
    }

    @Test
    void aMembersPomNamesItsCoordinatesAndItsSibling(@TempDir Path dir) throws Exception {
        write(
                dir.resolve("jk.toml"),
                "name = \"w\"\nversion = \"1.0\"\n[workspace]\nmembers = [\"a\", \"b\"]\n[java]\ngroup = \"g\"\n");
        write(dir.resolve("jk-lock.toml"), JavaWorkspaceTest.JK_LOCK);
        write(dir.resolve("a/jk.toml"), "name = \"a\"\nversion = \"1.0\"\n");
        write(dir.resolve("b/jk.toml"), "name = \"b\"\nversion = \"1.0\"\n[java.dependencies]\na.workspace = true\n");
        Manifests manifests = new Manifests();
        Members members = new Members(() -> "s");
        for (String id : new String[] {"a", "b"}) {
            var p = J.obj("member", id, "dir", dir.resolve(id).toString(), "name", id, "version", "1.0");
            manifests.learn(p);
            var r = manifests.reading(() -> members.read(p));
            assertThat(J.maps(r, "diagnostics").toString()).as(id).isEqualTo("[]");
        }
        Members.Member b = members.get("b");
        assertThat(b.javaWorkspace()).isTrue();
        // Read as declared whatever the request; a snapshot build's POM names b and its edge onto a
        // at the snapshot version, a release build's at the declared one.
        assertThat(b.declaredVersion()).isEqualTo("1.0");
        String pom = manifests.reading(() -> Planner.sidecarPom(b, members.shipped(b)));
        assertThat(pom)
                .contains("<groupId>g</groupId>")
                .contains("<artifactId>b</artifactId>")
                .contains("<artifactId>a</artifactId>")
                .doesNotContain("<version>1.0</version>");
        assertThat(pom.split("<version>1.0-SNAPSHOT</version>", -1)).hasSize(3);
        Session release = SessionContext.current().withRelease(true);
        String shipped = SessionContext.where(
                release, () -> manifests.reading(() -> Planner.sidecarPom(b, members.shipped(b))));
        assertThat(shipped).doesNotContain("SNAPSHOT");
        assertThat(shipped.split("<version>1.0</version>", -1)).hasSize(3);
    }
}
