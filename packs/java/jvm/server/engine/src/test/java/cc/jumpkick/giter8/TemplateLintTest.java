// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.giter8;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.testing.RepoRoot;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TemplateLintTest {

    @Test
    void a_tree_lints_every_template_under_it_naming_each_failing_file_and_property(@TempDir Path temp)
            throws Exception {
        template(temp, "java/good.g8", "java", "none", "good", "name=x\n");
        template(temp, "java/bad.g8", "java", "none", "bad", "name=x\nflavour=y\n");
        template(temp, "kotlin/moved.g8", "kotlin", "none", "elsewhere", "name=x\n");

        TemplateLint.Result result = TemplateLint.run(temp, List.of("."));

        assertThat(result.checked()).isEqualTo(3);
        assertThat(result.failures()).hasSize(2);
        assertThat(result.failures().get(0))
                .startsWith(Path.of("java/bad.g8", ".jk-template.toml") + ": ")
                .contains("default.properties sets 'flavour'");
        assertThat(result.failures().get(1))
                .startsWith(Path.of("kotlin/moved.g8", ".jk-template.toml") + ": ")
                .contains("declares kotlin/elsewhere but sits at kotlin/moved");
    }

    /**
     * A template under {@code <lang>/none/} is asked to move up to {@code <lang>/<name>.g8}, and a
     * framework named after a language is refused.
     */
    @Test
    void the_old_none_directory_and_a_framework_named_after_a_language_fail(@TempDir Path temp) throws Exception {
        template(temp, "java/none/old.g8", "java", "none", "old", "name=x\n");
        template(temp, "java/kotlin/trap.g8", "java", "kotlin", "trap", "name=x\n");

        TemplateLint.Result result = TemplateLint.run(temp, List.of("."));

        assertThat(result.checked()).isEqualTo(2);
        assertThat(result.failures())
                .anySatisfy(f -> assertThat(f)
                        .startsWith(Path.of("java/none/old.g8", ".jk-template.toml") + ": ")
                        .contains("sits at java/old.g8, not under java/none/"))
                .anySatisfy(f -> assertThat(f)
                        .startsWith(Path.of("java/kotlin/trap.g8", ".jk-template.toml") + ": ")
                        .contains("named after a language"));
    }

    @Test
    void one_template_directory_is_linted_on_its_own(@TempDir Path temp) throws Exception {
        Path good = template(temp, "good.g8", "java", "none", "good", "name=x\n");
        TemplateLint.Result result = TemplateLint.run(temp, List.of(good.toString()));
        assertThat(result.checked()).isEqualTo(1);
        assertThat(result.failures()).isEmpty();
    }

    @Test
    void a_path_with_no_template_fails(@TempDir Path temp) throws Exception {
        Files.createDirectories(temp.resolve("empty"));
        assertThat(TemplateLint.run(temp, List.of("empty", "missing")).failures())
                .containsExactly("empty: no .jk-template.toml under it", "missing: not a directory");
    }

    /** The command over the trees the engine jar ships (the official catalogue's own tree is its repository's). */
    @Test
    void every_shipped_template_passes() {
        Path repo = RepoRoot.find(TemplateLintTest.class);
        TemplateLint.Result result = TemplateLint.run(repo, List.of(SHIPPED));
        assertThat(result.failures()).isEmpty();
        assertThat(result.checked()).isGreaterThanOrEqualTo(7);
    }

    /** {@link ShippedTemplates#RESOURCE_ROOT} in the checkout. */
    static final String SHIPPED = "server/engine/src/main/resources/" + ShippedTemplates.RESOURCE_ROOT;

    private static Path template(Path root, String rel, String lang, String framework, String name, String props)
            throws Exception {
        Path dir = root.resolve(rel);
        Files.createDirectories(dir);
        Files.writeString(
                dir.resolve(JkTemplateToml.FILE_NAME),
                "language = \"" + lang + "\"\nframework = \"" + framework + "\"\nname = \"" + name + "\"\n");
        Files.writeString(dir.resolve("default.properties"), props);
        return dir;
    }
}
