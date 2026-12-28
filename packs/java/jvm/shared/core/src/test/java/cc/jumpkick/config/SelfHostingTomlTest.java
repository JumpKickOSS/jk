// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/**
 * This tree's own {@code jk.toml} files as the model this tree builds reads them: the released jk
 * that builds the tree parses them with its own, so a key this one no longer takes would surface
 * only when the pin moves.
 */
class SelfHostingTomlTest {

    /** The checkout root. See {@link RepoRoot} for why this cannot come from the JVM's CWD. */
    private static final Path REPO = RepoRoot.find(SelfHostingTomlTest.class);

    /**
     * The plugin modules with no worker entry: those whose classes the pack host runs in its own
     * JVM, the audit (OsvAuditor), the Java compiler (ZincJavaCompiler) and the publish
     * (MavenPublisher, CentralPortal, Sbom), and the test runner, which a test JVM starts by its
     * own main.
     */
    private static final Set<String> NO_WORKER_ENTRY =
            Set.of("plugins/auditor", "plugins/java-compiler", "plugins/publisher", "plugins/test-runner");

    @Test
    void the_root_declares_the_workspace() throws Exception {
        JkBuild root = manifest("");
        assertThat(root.project().group()).isEqualTo("cc.jumpkick");
        assertThat(root.project().name()).isEqualTo("jk");
        assertThat(root.project().java()).isEqualTo(25);
        assertThat(members()).contains("shared/host", "server/engine", "server/pack-host", "plugins/test-runner");
    }

    /** Every member's manifest parses, under the name its jar has in the pack. */
    @Test
    void every_member_parses_and_is_named_for_the_pack() throws Exception {
        for (String member : members()) {
            assertThat(manifest(member).project().name()).as(member).startsWith("jk-");
        }
    }

    /**
     * Every catalog-resolved short name a manifest uses exists in the bundled offline floor, so
     * this tree locks with no registry download and no project catalog file.
     */
    @Test
    void bundled_catalog_covers_every_short_name() throws Exception {
        List<String> manifests = new ArrayList<>(members());
        manifests.add("");
        // Catalog-resolved short names: `name = "<version>"` entries in *dependencies tables,
        // excluding workspace refs and structured { group = … } coordinates.
        Pattern entry = Pattern.compile("^([A-Za-z0-9._-]+)\\s*=\\s*\"[^\"]*\"\\s*(#.*)?$");
        Set<String> shortNames = new TreeSet<>();
        for (String member : manifests) {
            String table = "";
            for (String raw : Files.readAllLines(file(member))) {
                String line = raw.strip();
                if (line.startsWith("[")) {
                    table = line;
                    continue;
                }
                if (!table.endsWith("dependencies]")) continue;
                var m = entry.matcher(line);
                if (m.matches() && !m.group(1).endsWith(".workspace")) shortNames.add(m.group(1));
            }
        }
        assertThat(shortNames).as("the manifests use catalog short names").isNotEmpty();

        LibraryCatalog bundled = LibraryCatalog.bundled();
        for (String name : shortNames) {
            assertThat(bundled.lookup(name))
                    .as("%s must exist in the bundled catalog", name)
                    .isPresent();
        }
    }

    /** What loads on a user's JVM keeps the JDK 17 floor rather than the root's level. */
    @Test
    void modules_that_load_on_a_users_jvm_compile_for_17() throws Exception {
        for (String member :
                List.of("plugins/test-runner", "plugins/java-compiler", "shared/plugin-sdk", "shared/host")) {
            assertThat(manifest(member).project().javaRelease()).as(member).isEqualTo(17);
        }
    }

    /** A plugin module is a thin worker: no program of its own, no assembly, its SDK a dependency. */
    @Test
    void every_plugin_module_is_a_thin_worker() throws Exception {
        for (String member : members()) {
            if (!member.startsWith("plugins/")) continue;
            JkBuild p = manifest(member);
            assertThat(p.isApplication())
                    .as(member + " must not declare an application")
                    .isFalse();
            assertThat(p.mainClass()).as(member).isNull();
            assertThat(p.assembly()).as(member + " must not set assembly").isFalse();
            assertThat(p.minified()).as(member).isFalse();
            boolean library = NO_WORKER_ENTRY.contains(member);
            assertThat(PluginModule.isWorker(REPO.resolve(member)))
                    .as(member + (library ? " is no plugin worker" : " is a plugin worker"))
                    .isEqualTo(!library);
            if (library) continue;
            assertThat(p.dependencies().of(Scope.MAIN).stream()
                            .map(d -> d.module())
                            .toList())
                    .as(member)
                    .anyMatch(module -> module.endsWith(":jk-plugin-sdk"));
        }
    }

    private static List<String> members() throws IOException {
        return Objects.requireNonNull(manifest("").workspace(), "the root declares [workspace]")
                .modules();
    }

    /** The manifest of {@code member}, the root's for "". */
    private static JkBuild manifest(String member) throws IOException {
        return JkBuildParser.parse(file(member));
    }

    private static Path file(String member) {
        return REPO.resolve(member).resolve("jk.toml");
    }
}
