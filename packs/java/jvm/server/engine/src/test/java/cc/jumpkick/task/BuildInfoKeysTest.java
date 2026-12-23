// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@code [java.build-info]}'s files key a suite or a test compile by their stable entries: the commit,
 * branch, dirty state and times move without the project moving, the name and version do
 * not.
 */
class BuildInfoKeysTest {

    static String git(String version, String sha, boolean dirty, String time) {
        return """
                git.branch=main
                git.build.time=%3$s
                git.build.version=%1$s
                git.commit.id=%2$s
                git.commit.id.abbrev=%4$s
                git.commit.time=%3$s
                git.dirty=%5$s
                """.formatted(version, sha, time, sha.substring(0, 7), dirty);
    }

    static String boot(String version, String time) {
        return """
                [java]
                build.artifact=app
                build.group=com.example
                build.name=app
                build.time=%2$s
                build.version=%1$s
                """.formatted(version, time);
    }

    private static String digest(String text) {
        return BuildInfoKeys.stableDigest(text.getBytes(StandardCharsets.UTF_8));
    }

    @Test
    void the_commit_the_dirty_state_and_the_times_key_nothing() {
        String clean =
                digest(git("1.0", "8e647d84db6becc16dadd8729a78cf525bc3a925", false, "2026-11-15T22\\:54\\:41+0000"));
        assertThat(digest(git("1.0", "8e647d84db6becc16dadd8729a78cf525bc3a925", true, "2026-11-15T22\\:54\\:41+0000")))
                .as("the first edit after a clean tree")
                .isEqualTo(clean);
        assertThat(digest(
                        git("1.0", "0123456789abcdef0123456789abcdef01234567", false, "2026-11-16T09\\:00\\:00+0000")))
                .as("a new commit")
                .isEqualTo(clean);
        assertThat(digest(boot("1.0", "2026-11-15T22\\:54\\:41+0000")))
                .isEqualTo(digest(boot("1.0", "2026-11-16T09\\:00\\:00+0000")));
    }

    @Test
    void a_stable_value_still_keys() {
        assertThat(digest(git("1.1", "8e647d84db6becc16dadd8729a78cf525bc3a925", false, "t")))
                .isNotEqualTo(digest(git("1.0", "8e647d84db6becc16dadd8729a78cf525bc3a925", false, "t")));
        assertThat(digest(boot("1.1", "t"))).isNotEqualTo(digest(boot("1.0", "t")));
        assertThat(digest(git("1.0", "8e647d84db6becc16dadd8729a78cf525bc3a925", false, "t")
                        + "git.closest.tag.name=v1\n"))
                .as("a tag is not volatile")
                .isNotEqualTo(digest(git("1.0", "8e647d84db6becc16dadd8729a78cf525bc3a925", false, "t")));
    }

    @Test
    void a_compile_keys_boot_build_info_by_its_stable_entries(@TempDir Path dir) throws Exception {
        Path a = tree(dir.resolve("a"), boot("1.0", "2026-11-15T22\\:54\\:41+0000"));
        Path b = tree(dir.resolve("b"), boot("1.0", "2026-11-16T09\\:00\\:00+0000"));
        Path c = tree(dir.resolve("c"), boot("1.1", "2026-11-15T22\\:54\\:41+0000"));
        assertThat(ClasspathAbi.resources(b)).as("a commit's time").isEqualTo(ClasspathAbi.resources(a));
        assertThat(ClasspathAbi.resources(c)).as("the version").isNotEqualTo(ClasspathAbi.resources(a));
    }

    private static Path tree(Path root, String bootInfo) throws Exception {
        Files.createDirectories(root.resolve("META-INF"));
        Files.writeString(root.resolve(BuildInfoKeys.BOOT_ENTRY), bootInfo);
        Files.writeString(root.resolve("A.class"), "not really a class");
        return root;
    }
}
