// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A folder of {@code extra-src} is a root of every language or Java's alone, and never both. */
class LangRootsTest {

    @TempDir
    Path dir;

    @Test
    void only_what_no_root_holds_is_java_beside_them() throws Exception {
        Path app = Files.createDirectories(dir.resolve("app"));
        List<String> extra = List.of("src/more", "src/more/java", "src/main/java/a", "../joint", "one/One.java");
        Files.writeString(
                app.resolve("jk.toml"),
                "name = \"app\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\nlayout = \"traditional\"\n\n"
                        + "[java.build]\nextra-src = [\"" + String.join("\", \"", extra) + "\"]\n");
        for (String folder : List.of("src/main/java/a", "src/more/java", "../joint", "one"))
            Files.createDirectories(app.resolve(folder));
        Files.writeString(app.resolve("one/One.java"), "class One {}\n");
        Members.Member m = new Members(() -> "s").require("app", app);

        List<String> roots = Langs.roots(m, Part.MAIN);

        assertThat(roots).contains("src/more").doesNotContain("../joint", "one/One.java");
        assertThat(Langs.beside(m, roots, extra)).containsExactly("../joint", "one/One.java");
    }
}
