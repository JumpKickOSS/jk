// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class PomLombokImportTest {

    /** Lombok 1.18.36, which Boot 3.4.1 manages, does not start on the JDK jk compiles with. */
    @Test
    void a_lombok_older_than_the_jdk_is_a_row(@TempDir Path tmp) throws Exception {
        String lombok = """
                <project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>p</artifactId>
                <version>1</version><dependencies><dependency><groupId>org.projectlombok</groupId>
                <artifactId>lombok</artifactId><version>%s</version></dependency></dependencies></project>
                """;
        assertThat(TestImporters.messages(TestImporters.importXml(tmp.resolve("old"), lombok.formatted("1.18.36"))))
                .anyMatch(m -> m.startsWith("Lombok 1.18.36 does not run in the javac of JDK 25")
                        && m.endsWith("write org.projectlombok:lombok 1.18.40 or later"));
        assertThat(TestImporters.messages(TestImporters.importXml(tmp.resolve("new"), lombok.formatted("1.18.42"))))
                .noneMatch(m -> m.startsWith("Lombok 1"));
    }
}
