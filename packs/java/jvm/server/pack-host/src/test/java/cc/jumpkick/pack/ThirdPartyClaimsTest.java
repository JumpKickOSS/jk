// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.PluginDeclaration;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A third-party plugin never stands in for one of jk's own: one that takes a built-in plugin's name
 * (alias, id or table, in any case) is refused as its member's manifest is read, before its lock is
 * resolved and before anything forks or loads.
 */
class ThirdPartyClaimsTest {

    @TempDir
    Path tmp;

    @AfterEach
    void reset() {
        System.clearProperty("jk.env.JK_HOME");
        System.clearProperty("jk.env.JK_STORE_DIR");
    }

    private void home() throws IOException {
        Path home = Files.createDirectories(tmp.resolve("jkhome"));
        System.setProperty("jk.env.JK_HOME", home.toString());
        System.setProperty("jk.env.JK_STORE_DIR", home.resolve("store").toString());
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
     * A declared plugin whose alias, id or table is a built-in plugin's (in any case) is refused when
     * the manifest is read: the member is not kept, so its lock is never resolved and nothing is
     * planned; no process is started and no plugin class is loaded, and the message says why.
     */
    @ParameterizedTest
    @CsvSource({
        "quarkus, hello, hello",
        "hello, quarkus, quarkus",
        "hello, lint, hello",
        "hello, LINT, LINT",
        "Lint, hello, hello",
        "hello, hello, spring-boot",
        "hello, generate, mine",
        "grails, hello, hello",
        "hello, Grails, hello",
        "hello, hello, grails",
        "IntelliJ, hello, hello",
        "hello, intellij, hello",
        "hello, hello, INTELLIJ",
    })
    void aDeclaredPluginTakingABuiltInsNameIsRefusedAsItsManifestIsRead(String alias, String id, String table)
            throws Exception {
        home();
        Path p = jar(tmp.resolve("p.jar"), Map.of("jk-plugin.toml", descriptor(id, table)));
        Path member = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(
                member.resolve("jk.toml"),
                "name = \"app\"\n[java]\nversion = 25\n[java.plugins]\n" + alias + " = { path = \"" + p
                        + "\", sha256 = \"" + Hashing.sha256Hex(p) + "\" }\n");
        Set<Long> before = descendants();
        Members members = new Members(() -> "s");
        Map<String, Object> r = members.read(J.obj("member", ".", "dir", member.toString()));
        assertThat(J.maps(r, "diagnostics")).singleElement().satisfies(d -> {
            assertThat(d.get("severity")).isEqualTo("error");
            assertThat(String.valueOf(d.get("message")))
                    .contains("plugin " + alias, "a name of one of jk's own plugins", "Nothing of it ran");
        });
        assertThat(members.get("."))
                .as("the member is not kept: no lock, no plan")
                .isNull();
        assertThat(descendants()).as("no process started").isSubsetOf(before);
        for (String own : InHostPlugins.IDS)
            assertThat(InHostPlugins.isLoaded(own)).isFalse();
    }

    /** A declared plugin with a name of its own reads as before (the refusal is the built-ins' names only). */
    @Test
    void aDeclaredPluginWithItsOwnNameReads() throws Exception {
        home();
        Path p = jar(tmp.resolve("p.jar"), Map.of("jk-plugin.toml", descriptor("hello", "hello")));
        PluginDeclaration d =
                new PluginDeclaration("hello", "path", "hello", "local", p.toString(), Hashing.sha256Hex(p), Map.of());
        assertThat(ThirdPartyPlugins.check(tmp, d).problem()).isNull();
        assertThat(ThirdPartyPlugins.builtInNames())
                .contains("quarkus", "lint", "generate", "generator", "spring-boot", "grails", "intellij");
        assertThat(ThirdPartyPlugins.builtInNames()).doesNotContain("hello");
        assertThat(InHostPlugins.IDS)
                .as("the carried batteries fork: only lint and quarkus load in the pack host")
                .containsExactlyInAnyOrder("lint", "quarkus");
    }
}
