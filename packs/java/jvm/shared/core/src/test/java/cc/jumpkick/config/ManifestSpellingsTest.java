// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatCode;

import cc.jumpkick.builds.ProjectIdentity;
import cc.jumpkick.config.testing.ManifestSpellings;
import cc.jumpkick.layout.ModuleLayout;
import cc.jumpkick.layout.NativePreflight;
import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;
import org.junit.jupiter.params.provider.ValueSource;

/** The readers of single manifest keys agree with the model, whichever way the manifest is spelled. */
class ManifestSpellingsTest {

    @ParameterizedTest
    @EnumSource
    void every_reader_reads_each_spelling_as_the_model_does(ManifestSpellings spelling, @TempDir Path dir)
            throws Exception {
        Path app = write(dir.resolve("app"), spelling);
        Path headers = write(dir.resolve("headers"), ManifestSpellings.HEADERS);
        JkBuild model = JkBuildParser.parse(app.resolve("jk.toml"));
        assertThat(model.project())
                .isEqualTo(JkBuildParser.parse(headers.resolve("jk.toml")).project());

        Path logic = app.resolve("lg");
        assertThat(ModuleLayout.isCompact(app)).as("layout").isFalse();
        assertThat(ProjectIdentity.coordOf(app)).isEqualTo("g:app");
        assertThat(BuildLogicToml.resolve(app)).contains(new BuildLogicToml.Logic(logic));
        assertThat(BuildLogicToml.watched(app)).contains(logic);
        assertThat(NativePreflight.specifiedMain(app, null)).isEqualTo("g.Main");
        assertThat(NodeShape.scannedNodeDir(app)).isEqualTo(app.resolve("ui"));
        assertThat(TestSelection.guardSuites(app)).containsExactly("it");
    }

    @ParameterizedTest
    @ValueSource(
            strings = {
                "[java.build]\nlogic = false\nextra-src = [\"x\"]\n",
                "[java]\nbuild = { logic = false, extra-src = [\"x\"] }\n",
                "java = { build = { extra-src = [\"x\"], logic = false } }\n",
                "java.build.logic = false\n",
            })
    void build_logic_is_switched_off_however_it_is_said(String table, @TempDir Path dir) throws Exception {
        Files.createDirectories(dir.resolve(BuildLogicToml.DEFAULT_DIR));
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n" + table);
        assertThat(BuildLogicToml.resolve(dir)).isEmpty();
        assertThat(BuildLogicToml.watched(dir)).isEmpty();
    }

    @ParameterizedTest
    @ValueSource(
            strings = {
                "[workspace]\nmembers = [\"a\"]\n",
                "workspace.members = [\"a\"]\n",
                "workspace = { members = [\"a\"], java = { dependencies = { x = { version = \"1\" } } } }\n",
                "[\"workspace\"]\n'members' = [\n  'a', # \"b\"\n]\n",
            })
    void a_workspace_lists_its_members_however_it_is_written(String table, @TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"ws\"\n" + table);
        assertThat(WorkspaceScan.membersListed(dir.resolve("jk.toml"))).containsExactly("a");
        assertThat(WorkspaceScan.findRoot(dir.resolve("a"))).contains(dir);
    }

    @Test
    void a_manifest_the_model_refuses_still_answers_for_the_keys_before_the_fault(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\ngroup = \"g\"\n\n[java.build\nlogic = 1\n");
        assertThatCode(() -> ProjectIdentity.coordOf(dir)).doesNotThrowAnyException();
        assertThat(ProjectIdentity.coordOf(dir)).isEqualTo("g:app");
    }

    /** A module at {@code dir} with the directories the manifest names. */
    private static Path write(Path dir, ManifestSpellings spelling) throws IOException {
        Files.createDirectories(dir.resolve("lg"));
        Files.createDirectories(dir.resolve("ui"));
        Files.writeString(dir.resolve("ui/package.json"), "{}");
        Files.writeString(dir.resolve("jk.toml"), spelling.toml());
        return dir;
    }
}
