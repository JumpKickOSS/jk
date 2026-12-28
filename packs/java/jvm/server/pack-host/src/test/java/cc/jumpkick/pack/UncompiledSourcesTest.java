// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Each source in a compile's folders that the compile does not take is said, and none that it takes. */
class UncompiledSourcesTest {

    private static final List<String> JAVA = List.of("src/test/java", "src/test/groovy", "src/test/scala");
    private static final List<String> OTHERS =
            List.of("src/test/java", "src/test/kotlin", "src/test/groovy", "src/test/scala");

    private record Case(String name, List<String> files, List<String> java, List<String> beside, List<String> said) {}

    @Test
    void what_no_compile_takes_is_said(@TempDir Path tmp) throws Exception {
        List<Case> cases = List.of(
                new Case(
                        "every language where it belongs",
                        List.of(
                                "src/test/java/A.java",
                                "src/test/java/K.kt",
                                "src/test/kotlin/L.kt",
                                "src/test/groovy/G.groovy",
                                "src/test/groovy/B.java",
                                "src/test/scala/S.scala",
                                "src/test/scala/C.java",
                                "src/test/kotlin/notes.txt"),
                        List.of(),
                        List.of(),
                        List.of()),
                new Case(
                        "Java beside Kotlin",
                        List.of("src/test/kotlin/p/B.java", "src/test/kotlin/p/A.java", "src/test/kotlin/p/C.java"),
                        List.of(),
                        List.of(),
                        List.of("src/test/kotlin/p/A.java and 2 more Java files are not compiled: Java is compiled from"
                                + " src/test/java. Move them there, or name the folder in extra")),
                new Case(
                        "a part of the Kotlin folder that is named",
                        List.of("src/test/kotlin/p/A.java", "src/test/kotlin/q/B.java"),
                        List.of("src/test/kotlin/p"),
                        List.of(),
                        List.of("src/test/kotlin/q/B.java is not compiled: Java is compiled from src/test/java."
                                + " Move it there, or name the folder in extra")),
                new Case(
                        "a suite of its own, in Kotlin and Groovy",
                        List.of("src/it/kotlin/K.kt", "src/it/groovy/G.groovy", "src/it/groovy/J.java"),
                        List.of("src/it/java", "src/it/groovy"),
                        List.of("src/it/kotlin"),
                        List.of(
                                "src/it/groovy/G.groovy is not compiled: Groovy is compiled from src/test/groovy alone."
                                        + " Move it there",
                                "src/it/kotlin/K.kt is not compiled: Kotlin is compiled from src/test/kotlin alone."
                                        + " Move it there")));
        int i = 0;
        for (Case c : cases) {
            Path member = tmp.resolve("m" + i++);
            for (String f : c.files()) {
                Files.createDirectories(member.resolve(f).getParent());
                Files.writeString(member.resolve(f), "");
            }
            List<String> java = new ArrayList<>(JAVA);
            java.addAll(c.java());
            assertThat(UncompiledSources.said(member, java, OTHERS, c.beside(), l -> "src/test/" + l, "extra"))
                    .as(c.name())
                    .isEqualTo(c.said());
        }
    }
}
