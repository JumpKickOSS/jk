// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A BOM that is a module of the reactor manages the transitive dependencies of the modules that
 * import it, as any BOM does under Maven. No repository serves it, so what it manages is written as
 * managed rows: on the modules that import it, or once on the root when every module does.
 */
class PomReactorBomImportTest {

    @Test
    void what_a_reactor_bom_manages_is_written_on_the_modules_that_import_it(@TempDir Path root) throws Exception {
        reactor(root, "plain");
        PomImporter.WorkspaceImportResult result = TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));

        // text's version is on its declaration, and one is the workspace's own.
        assertThat(managed(requireNonNull(result.modules().get("one"))))
                .containsExactly("org.demo.x:lang=3.16.0 [org.demo.x:old]", "org.demo.x:inner=1.0.0");
        assertThat(managed(requireNonNull(result.modules().get("plain")))).isEmpty();
        assertThat(managed(result.root())).isEmpty();
    }

    @Test
    void what_every_module_takes_from_a_reactor_bom_is_written_on_the_root(@TempDir Path root) throws Exception {
        reactor(root, "two");
        PomImporter.WorkspaceImportResult result = TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));

        assertThat(managed(result.root()))
                .containsExactly("org.demo.x:lang=3.16.0 [org.demo.x:old]", "org.demo.x:inner=1.0.0");
        assertThat(managed(requireNonNull(result.modules().get("one")))).isEmpty();
        // What one module has alone stays on it: its own entry, and the one the other declares itself.
        assertThat(managed(requireNonNull(result.modules().get("two"))))
                .containsExactly("org.demo.x:own=2.0.0", "org.demo.x:text=1.12.0");
    }

    private static List<String> managed(JkBuild build) {
        return build.dependencies().of(Scope.MANAGED).stream()
                .map(d -> d.module() + "=" + d.version().raw() + (d.exclusions().isEmpty() ? "" : " " + d.exclusions()))
                .toList();
    }

    /** A reactor whose {@code bom} imports its {@code inner} one, with modules {@code one} and {@code other}. */
    private static void reactor(Path root, String other) throws Exception {
        write(
                root,
                "",
                "<packaging>pom</packaging><modules><module>inner</module><module>bom</module><module>one</module><module>"
                        + other + "</module></modules>");
        write(root, "inner", "<packaging>pom</packaging>" + managing(entry("org.demo.x", "inner", "1.0.0", "")));
        write(
                root,
                "bom",
                "<packaging>pom</packaging>"
                        + managing(entry("org.demo.x", "text", "1.12.0", "")
                                + entry(
                                        "org.demo.x",
                                        "lang",
                                        "3.16.0",
                                        "<exclusions><exclusion><groupId>org.demo.x</groupId><artifactId>old</artifactId></exclusion></exclusions>")
                                + entry("org.demo", "one", "1.0", "")
                                + entry("org.demo", "inner", "1.0", "<type>pom</type><scope>import</scope>")));
        String imports = entry("org.demo", "bom", "1.0", "<type>pom</type><scope>import</scope>");
        write(
                root,
                "one",
                managing(imports) + "<dependencies>" + entry("org.demo.x", "text", "", "") + "</dependencies>");
        write(root, other, other.equals("two") ? managing(entry("org.demo.x", "own", "2.0.0", "") + imports) : "");
    }

    private static String managing(String entries) {
        return "<dependencyManagement><dependencies>" + entries + "</dependencies></dependencyManagement>";
    }

    private static String entry(String group, String artifact, String version, String more) {
        return "<dependency><groupId>" + group + "</groupId><artifactId>" + artifact + "</artifactId>"
                + (version.isEmpty() ? "" : "<version>" + version + "</version>") + more + "</dependency>";
    }

    private static void write(Path root, String module, String body) throws Exception {
        String parent =
                "<parent><groupId>org.demo</groupId><artifactId>parent</artifactId><version>1.0</version></parent>";
        Files.writeString(
                Files.createDirectories(root.resolve(module)).resolve("pom.xml"),
                "<project><modelVersion>4.0.0</modelVersion>"
                        + (module.isEmpty()
                                ? "<groupId>org.demo</groupId><artifactId>parent</artifactId><version>1.0</version>"
                                : parent + "<artifactId>" + module + "</artifactId>")
                        + body + "</project>");
    }
}
