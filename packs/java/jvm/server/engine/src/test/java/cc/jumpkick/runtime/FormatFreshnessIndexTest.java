// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.base.FormatKey;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class FormatFreshnessIndexTest {

    @Test
    void worker_pom_change_is_a_different_index(@TempDir Path tmp) throws Exception {
        Path worker = tmp.resolve("jk-formatter.jar");
        Path pom = tmp.resolve("jk-formatter.pom");
        Files.writeString(worker, "thin");
        Files.writeString(pom, "<project><artifactId>jk-formatter</artifactId><version>1</version></project>\n");

        String before = key(worker);

        Files.writeString(pom, "<project><artifactId>jk-formatter</artifactId><version>2</version></project>\n");
        String after = key(worker);

        assertThat(after).isNotEqualTo(before);
    }

    /**
     * Re-materialising the worker into the store is not a new formatter. Keying the index on the
     * jar's stat instead of its bytes minted a fresh index on every re-fetch and orphaned the old
     * one, which is most of what the tier was holding.
     */
    @Test
    void the_same_worker_bytes_are_the_same_index(@TempDir Path tmp) throws Exception {
        Path first = tmp.resolve("first/jk-formatter.jar");
        Path second = tmp.resolve("second/jk-formatter.jar");
        for (Path jar : List.of(first, second)) {
            Files.createDirectories(jar.getParent());
            Files.writeString(jar, "thin");
            Files.writeString(siblingPom(jar), "<project><artifactId>jk-formatter</artifactId></project>\n");
        }
        Files.setLastModifiedTime(second, FileTime.fromMillis(System.currentTimeMillis() - 86_400_000L));

        assertThat(key(second)).isEqualTo(key(first));

        Files.writeString(second, "thnn"); // same length, different formatter
        assertThat(key(second)).isNotEqualTo(key(first));
    }

    private static Path siblingPom(Path jar) {
        String name = jar.getFileName().toString();
        return jar.resolveSibling(name.substring(0, name.length() - 4) + ".pom");
    }

    /** jk's shipped formatter configuration, with only the worker jar varying. */
    private static String key(@Nullable Path workerJar) {
        return new FormatKey(
                        "palantir",
                        "2.80.0",
                        "kotlinlang",
                        "0.61",
                        120,
                        true,
                        true,
                        true,
                        "1.28.0",
                        "3.8.1",
                        List.of(),
                        workerJar)
                .digest();
    }
}
