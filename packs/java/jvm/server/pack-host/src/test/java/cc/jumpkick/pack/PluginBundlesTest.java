// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.jar.JarFile;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The plugin directories {@code packs/java/assemble.sh} ships, laid down from a built tree. */
class PluginBundlesTest {

    private static final String SERVICE = "META-INF/services/cc.jumpkick.plugin.Plugin";

    @TempDir
    Path tmp;

    private Path file(String rel, String text) throws IOException {
        Path f = tmp.resolve(rel);
        Files.createDirectories(f.getParent());
        return Files.writeString(f, text);
    }

    /** Members sdk, base (a plugin itself) and top, a plugin over both, with one library in each scope. */
    private PluginBundles tree() throws IOException {
        file("target/sdk/classes/sdk/Sdk.class", "sdk");
        file("target/plugins/base/classes/base/Base.class", "base");
        file("target/plugins/base/classes/jk-plugin.toml", "[plugin]\nid = \"base\"\n");
        file("target/plugins/base/classes/" + SERVICE, "base.Base\n");
        file("target/plugins/top/classes/top/Top.class", "top");
        file("target/plugins/top/classes/jk-plugin.toml", "[plugin]\nid = \"the-top\"\n");
        file("target/plugins/top/classes/" + SERVICE, "top.Top\n");
        file("target/plugins/top/jk-top-1.0.jar", "the thin jar");
        file("target/plugins/top/jk-top-1.0-sources.jar", "sources");
        file("jk.toml", "name = \"tree\"\nversion = \"1.0\"\n");
        String at = tmp.toString();
        return new PluginBundles(Map.of(
                "wsRoot", at,
                "moduleDirs", List.of(at + "/sdk", at + "/plugins/base", at + "/plugins/top"),
                "names", List.of("jk-sdk", "jk-base", "jk-top"),
                "siblingRefs", List.of("1|jk-sdk|COMPILE", "2|jk-base|COMPILE", "2|jk-sdk|COMPILE", "2|jk-sdk|TEST"),
                "libEntries", List.of("1|g:other:jar::1|MAIN", "2|g:lib:jar::1|MAIN,TEST", "2|g:junit:jar::1|TEST"),
                "libNames", List.of("g:other:jar::1", "g:lib:jar::1", "g:junit:jar::1"),
                "libJars",
                        List.of(
                                file("cache/other-1.jar", "other").toString(),
                                file("cache/lib-1.jar", "lib").toString(),
                                "")));
    }

    @Test
    void the_jar_holds_its_siblings_classes_and_the_directory_its_runtime_libraries() throws IOException {
        Path dir = tree().lay(tmp.resolve("out"), "plugins/top");

        assertThat(dir).isEqualTo(tmp.resolve("out/the-top"));
        try (var files = Files.list(dir)) {
            assertThat(files.map(f -> f.getFileName().toString()))
                    .containsExactlyInAnyOrder("jk-top-1.0.jar", "lib-1.jar");
        }
        try (JarFile jar = new JarFile(dir.resolve("jk-top-1.0.jar").toFile())) {
            assertThat(jar.stream().map(e -> e.getName()).filter(n -> n.endsWith(".class")))
                    .containsExactlyInAnyOrder("top/Top.class", "base/Base.class", "sdk/Sdk.class");
            assertThat(text(jar, "jk-plugin.toml")).contains("the-top");
            assertThat(text(jar, SERVICE)).isEqualTo("top.Top\nbase.Base\n");
            assertThat(jar.getManifest().getMainAttributes().getValue("Main-Class"))
                    .isEqualTo("cc.jumpkick.plugin.process.PluginMain");
        }
    }

    @Test
    void the_jar_is_the_one_of_the_trees_version() throws IOException {
        PluginBundles bundles = tree();
        file("target/plugins/top/jk-top-0.9-SNAPSHOT.jar", "an earlier version's");
        file("target/plugins/top/jk-top-1.0.1.jar", "another version's");

        Path dir = bundles.lay(tmp.resolve("out"), "plugins/top");
        assertThat(dir.resolve("jk-top-1.0.jar")).exists();
        assertThat(dir.resolve("jk-top-0.9-SNAPSHOT.jar")).doesNotExist();

        file("target/plugins/top/jk-top-1.0-SNAPSHOT.jar", "a snapshot beside the release");
        assertThatThrownBy(() -> bundles.lay(tmp.resolve("out"), "plugins/top")).hasMessageContaining("has both");

        Files.delete(tmp.resolve("target/plugins/top/jk-top-1.0-SNAPSHOT.jar"));
        Files.delete(tmp.resolve("target/plugins/top/jk-top-1.0.jar"));
        assertThatThrownBy(() -> bundles.lay(tmp.resolve("out"), "plugins/top"))
                .hasMessageContaining("no built jar of 1.0");
    }

    @Test
    void a_member_that_is_not_built_or_not_in_the_tree_is_an_error() throws IOException {
        PluginBundles bundles = tree();
        Files.delete(tmp.resolve("target/plugins/top/jk-top-1.0.jar"));

        assertThatThrownBy(() -> bundles.lay(tmp.resolve("out"), "plugins/top")).hasMessageContaining("no built jar");
        assertThatThrownBy(() -> bundles.lay(tmp.resolve("out"), "plugins/none"))
                .hasMessageContaining("no member");
    }

    private static String text(JarFile jar, String entry) throws IOException {
        return new String(jar.getInputStream(jar.getEntry(entry)).readAllBytes(), StandardCharsets.UTF_8);
    }
}
