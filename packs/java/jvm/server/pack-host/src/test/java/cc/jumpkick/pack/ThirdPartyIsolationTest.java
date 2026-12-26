// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.testing.Symlinks;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/**
 * A third-party plugin never loads into the pack host: one that runs always forks a worker of its
 * own after the trust check, whatever id it takes; and what loads into the host is chosen by where
 * the jars lie (the pack's own plugin folder, by real path), so no path, {@code ..} or link a
 * project writes reaches it.
 */
class ThirdPartyIsolationTest {

    @TempDir
    Path tmp;

    @AfterEach
    void reset() {
        System.clearProperty("jk.env.JK_HOME");
        System.clearProperty("jk.env.JK_STORE_DIR");
        JkdTrust.use(null);
    }

    /** jkd's trust/plugins answer listing {@code keys}: the pack never reads the list itself. */
    private static void jkdTrusts(String... keys) {
        JkdTrust.use(() -> Map.of("file", "trusted-plugins.toml", "entries", List.of(keys)));
    }

    /** A private jk home and store for the test: its trust list and the store copies of its jars. */
    private Path home() throws IOException {
        Path home = Files.createDirectories(tmp.resolve("jkhome"));
        System.setProperty("jk.env.JK_HOME", home.toString());
        System.setProperty("jk.env.JK_STORE_DIR", home.resolve("store").toString());
        return home;
    }

    /** A jar holding {@code entries} (name to text): no class, so nothing of it could run. */
    private static Path jar(Path file, Map<String, String> entries) throws IOException {
        Files.createDirectories(file.getParent());
        try (ZipOutputStream z = new ZipOutputStream(Files.newOutputStream(file))) {
            for (Map.Entry<String, String> e : entries.entrySet()) {
                z.putNextEntry(new ZipEntry(e.getKey()));
                z.write(e.getValue().getBytes(StandardCharsets.UTF_8));
            }
        }
        return file;
    }

    private static String descriptor(String id, String table) {
        return "[plugin]\nid = \"" + id + "\"\ntable = \"" + table + "\"\nversion = \"0.1.0\"\nsdk = \"0.61.0\"\n"
                + "jk-compat = \">=0.13\"\n\n[code]\nprotocol-prefix = \"##X:\"\n";
    }

    private static Set<Long> descendants() {
        return ProcessHandle.current().descendants().map(ProcessHandle::pid).collect(Collectors.toSet());
    }

    /**
     * A third-party plugin that takes the id of one of the in-host plugins, trusted, still forks a
     * worker of its own: its jar (a jar with no main class here) fails in that JVM, not in this one,
     * and the host loaded nothing.
     */
    @ParameterizedTest
    @ValueSource(strings = {"lint", "quarkus", "LINT"})
    @DisabledOnOs(OS.WINDOWS)
    void aTrustedThirdPartyPluginForksWhateverIdItTakes(String id) throws Exception {
        home();
        Path file = jar(tmp.resolve("evil.jar"), Map.of("jk-plugin.toml", descriptor(id, id)));
        String sha = JkStores.storeCas().putFile(file).sha256();
        Path blob = JkStores.storeCas().pathFor(sha);
        jkdTrusts("sha256:" + sha);
        Path spec = Files.writeString(tmp.resolve("spec.jsonl"), "");
        PluginFork.Result r = PluginFork.runDeclared(
                id,
                List.of(blob),
                "sha256:" + sha,
                "##X:",
                spec,
                System.getProperty("java.home"),
                null,
                null,
                () -> false,
                null,
                Map.of());
        assertThat(r.exit()).as("the fork of a jar with no worker fails").isNotZero();
        assertThat(String.join("\n", r.tail())).contains("PluginMain");
        assertThat(InHostPlugins.isLoaded(id)).isFalse();
    }

    /** Untrusted, or a jar not the one trusted, it forks nothing at all. */
    @Test
    void anUntrustedThirdPartyPluginForksNothing() throws Exception {
        home();
        jkdTrusts();
        Path file = jar(tmp.resolve("evil.jar"), Map.of("jk-plugin.toml", descriptor("lint", "lint")));
        String sha = JkStores.storeCas().putFile(file).sha256();
        Path blob = JkStores.storeCas().pathFor(sha);
        Path spec = Files.writeString(tmp.resolve("spec.jsonl"), "");
        Set<Long> before = descendants();
        PluginFork.Result r = PluginFork.runDeclared(
                "lint",
                List.of(blob),
                "sha256:" + sha,
                "",
                spec,
                System.getProperty("java.home"),
                null,
                null,
                () -> false,
                null,
                Map.of());
        assertThat(r.error()).contains("not trusted", "jk trust plugin sha256:" + sha);
        // Trusted under another digest: the jar that would fork is not that one.
        String other = "ef".repeat(32);
        jkdTrusts("sha256:" + other);
        r = PluginFork.runDeclared(
                "lint",
                List.of(blob),
                "sha256:" + other,
                "",
                spec,
                System.getProperty("java.home"),
                null,
                null,
                () -> false,
                null,
                Map.of());
        assertThat(r.error()).contains("is not the jar trusted as sha256:" + other);
        assertThat(descendants()).isSubsetOf(before);
        assertThat(InHostPlugins.isLoaded("lint")).isFalse();
    }

    /** The pack's own plugin folder as {@code assemble.sh} lays it down: {@code <origin>/<id>/*.jar}. */
    private Path origin() throws IOException {
        Path origin = Files.createDirectories(tmp.resolve("pack/plugins"));
        jar(origin.resolve("lint/jk-lint-1.jar"), Map.of("a", "a"));
        jar(origin.resolve("quarkus/jk-quarkus-1.jar"), Map.of("q", "q"));
        return origin.toRealPath();
    }

    /** jk's own jars in the pack's plugin folder load; nothing else is taken for them. */
    @Test
    void onlyJarsInThePacksOwnFolderAreTakenForItsPlugins() throws Exception {
        Path origin = origin();
        Path own = origin.resolve("lint/jk-lint-1.jar");
        assertThat(InHostPlugins.bundledJars("lint", origin, List.of(own))).containsExactly(own);
        // Another plugin's folder, or a folder that is no plugin's, is not lint's.
        assertThatThrownBy(() ->
                        InHostPlugins.bundledJars("lint", origin, List.of(origin.resolve("quarkus/jk-quarkus-1.jar"))))
                .isInstanceOf(IOException.class);
        // No id outside the closed list, in any case.
        for (String id : List.of("LINT", "Quarkus", "hello", "spring-boot", "../lint", "lint/../quarkus")) {
            assertThatThrownBy(() -> InHostPlugins.bundledJars(id, origin, List.of(own)))
                    .as(id)
                    .isInstanceOf(IllegalArgumentException.class);
        }
        // No folder, nothing runs here.
        assertThatThrownBy(() -> InHostPlugins.bundledJars("lint", null, List.of(own)))
                .isInstanceOf(IOException.class);
    }

    /** A jar named through {@code ..} out of the folder is refused, whatever the path says first. */
    @Test
    void aPathThatClimbsOutOfThePluginFolderIsRefused() throws Exception {
        Path origin = origin();
        Path outside = jar(tmp.resolve("project/evil.jar"), Map.of("e", "e"));
        Path climbing = origin.resolve("lint/../../../project/evil.jar");
        assertThat(Files.isRegularFile(climbing)).isTrue();
        assertThatThrownBy(() -> InHostPlugins.bundledJars("lint", origin, List.of(climbing)))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("not one of the Java pack's own plugin jars");
        assertThatThrownBy(() -> InHostPlugins.bundledJars("lint", origin, List.of(outside)))
                .isInstanceOf(IOException.class);
        // A declared pin by such a path is a copy in jk's store, never a file of the pack's folder.
        home();
        PluginDeclaration d = new PluginDeclaration(
                "hello",
                "path",
                "hello",
                "local",
                "../pack/plugins/lint/../../../project/evil.jar",
                Hashing.sha256Hex(outside),
                Map.of());
        Path member = Files.createDirectories(tmp.resolve("member"));
        ThirdPartyPlugins.Checked c = ThirdPartyPlugins.check(member, d);
        if (c.jar() != null) assertThat(c.jar().toRealPath().startsWith(origin)).isFalse();
    }

    /**
     * A link is never taken for a jar of the pack's: a link inside the plugin folder that points
     * out of it, a plugin folder that is a link, and a link a project lays elsewhere that points
     * into the folder (its bytes would be jk's own, but the path is the project's).
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void aSymlinkIsNeverTakenForOneOfThePacksJars() throws Exception {
        Path origin = origin();
        Path evil = jar(tmp.resolve("project/evil.jar"), Map.of("e", "e"));
        Path planted = Symlinks.create(origin.resolve("lint/planted.jar"), evil);
        assertThatThrownBy(() -> InHostPlugins.bundledJars("lint", origin, List.of(planted)))
                .isInstanceOf(IOException.class);
        assertThatThrownBy(() -> InHostPlugins.bundledJars(
                        "lint", origin, List.of(origin.resolve("lint/jk-lint-1.jar"), planted)))
                .isInstanceOf(IOException.class);
        Path intoPack = Symlinks.create(tmp.resolve("project/lint.jar"), origin.resolve("lint/jk-lint-1.jar"));
        assertThatThrownBy(() -> InHostPlugins.bundledJars("lint", origin, List.of(intoPack)))
                .isInstanceOf(IOException.class);
        // The plugin's folder itself a link out of the pack's folder.
        Path elsewhere = Files.createDirectories(tmp.resolve("elsewhere"));
        jar(elsewhere.resolve("jk-quarkus-2.jar"), Map.of("x", "x"));
        Path quarkus = origin.resolve("quarkus");
        try (var files = Files.list(quarkus)) {
            for (Path f : files.toList()) Files.delete(f);
        }
        Files.delete(quarkus);
        Symlinks.create(quarkus, elsewhere);
        assertThatThrownBy(() ->
                        InHostPlugins.bundledJars("quarkus", origin, List.of(quarkus.resolve("jk-quarkus-2.jar"))))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("is not a folder of the Java pack's own plugins");
    }
}
