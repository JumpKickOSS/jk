// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.PluginDeclarations;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ThirdPartyPluginsTest {

    private static final String SHA = "ab".repeat(32);

    private static PluginDeclaration pathPin(String path, String sha) {
        return new PluginDeclaration("hello", "path", "hello", "local", path, sha, Map.of());
    }

    /** The refusal names the plugin, its pin, its digest and the one command that trusts it. */
    @Test
    void anUntrustedPluginsRefusalNamesTheCommand() {
        PluginDeclaration d = pathPin("../hello/target/hello-0.1.0.jar", SHA);
        assertThat(ThirdPartyPlugins.trustKey(d)).isEqualTo("sha256:" + SHA);
        assertThat(ThirdPartyPlugins.refusal(d))
                .contains("plugin hello", "../hello/target/hello-0.1.0.jar", SHA, "nothing of it ran")
                .endsWith("Trust it first: jk trust plugin sha256:" + SHA);
    }

    /** A pin whose file is missing, or whose bytes differ, is a problem naming both digests; nothing is extracted. */
    @Test
    void aPinThatDoesNotMatchItsJarIsRefused(@TempDir Path dir) throws Exception {
        ThirdPartyPlugins.Checked missing = ThirdPartyPlugins.check(dir, pathPin("absent.jar", SHA));
        assertThat(missing.jar()).isNull();
        assertThat(missing.problem()).contains("is not a readable file");
        Path jar = dir.resolve("p.jar");
        Files.writeString(jar, "not the pinned bytes");
        String actual = Hashing.sha256Hex(jar);
        ThirdPartyPlugins.Checked mismatch = ThirdPartyPlugins.check(dir, pathPin("p.jar", SHA));
        assertThat(mismatch.jar()).isNull();
        assertThat(mismatch.problem()).contains("sha256 mismatch", SHA, actual);
        assertThat(mismatch.declared()).isEqualTo(jar.toAbsolutePath().normalize());
    }

    /**
     * A coordinate pin is trusted by its jar's bytes, as a path pin is; one jk's store does not hold
     * is refused without a route to its repositories, naming its pin (ThirdPartyPinsTest fetches it).
     */
    @Test
    void aCoordinatePinIsTrustedByItsBytes(@TempDir Path dir) {
        PluginDeclaration d = new PluginDeclaration("hello", "com.example", "hello", "1.0", null, SHA, Map.of());
        assertThat(ThirdPartyPlugins.trustKey(d)).isEqualTo("sha256:" + SHA);
        assertThat(ThirdPartyPlugins.refusal(d)).endsWith("jk trust plugin sha256:" + SHA);
        assertThat(ThirdPartyPlugins.check(dir, d).problem())
                .contains("plugin hello (com.example:hello:1.0, sha256 " + SHA + ") is not in jk's store");
    }

    /** A step's fork refuses a trust key the user's list does not hold, before it starts anything. */
    @Test
    void aStepOfAnUntrustedPluginDoesNotFork(@TempDir Path dir) throws Exception {
        JkdTrust.use(() -> Map.of("file", "trusted-plugins.toml"));
        Path jar = dir.resolve("p.jar");
        Files.writeString(jar, "x");
        String why = PluginFork.declaredRefusal("hello", "sha256:" + "cd".repeat(32), List.of(jar));
        assertThat(why).contains("not trusted", "jk trust plugin sha256:" + "cd".repeat(32));
        assertThat(PluginFork.declaredRefusal("hello", "", List.of(jar))).contains("not trusted");
    }

    /**
     * The host trusts what jkd's trust/plugins answer lists, never the file: a list on disk that
     * names the plugin trusts nothing jkd did not hand over; jkd's refusal of the file (another
     * account may write it) is the refusal's reason, naming the file and that account; no jkd on
     * the connection trusts nothing.
     */
    @Test
    void theHostTrustsOnlyWhatJkdHandsOver(@TempDir Path home) throws Exception {
        PluginDeclaration d = pathPin("hello.jar", SHA);
        Path state = Files.createDirectories(home.resolve("state"));
        Files.writeString(state.resolve("trusted-plugins.toml"), "[java]\n" + "plugins = [\"sha256:" + SHA + "\"]\n");
        System.setProperty("jk.env.JK_HOME", home.toString());
        try {
            JkdTrust.use(null);
            assertThat(ThirdPartyPlugins.untrusted(d)).contains("not trusted", "handed over by jkd");
            JkdTrust.use(
                    () -> Map.of("file", state.resolve("trusted-plugins.toml").toString()));
            assertThat(ThirdPartyPlugins.untrusted(d))
                    .as("the file lists it, jkd's answer does not")
                    .contains("not trusted", "jk trust plugin sha256:" + SHA);
            JkdTrust.use(() -> Map.of("file", "elsewhere.toml", "entries", List.of("SHA256:" + SHA.toUpperCase())));
            assertThat(ThirdPartyPlugins.untrusted(d)).isNull();
            String refused = "C:\\Users\\u\\.jk\\state\\trusted-plugins.toml grants Everyone (S-1-1-0) access;"
                    + " jk trusts nothing from it: icacls …";
            JkdTrust.use(() ->
                    Map.of("file", "trusted-plugins.toml", "entries", List.of("sha256:" + SHA), "refused", refused));
            assertThat(ThirdPartyPlugins.untrusted(d)).contains("not trusted", "jk trust plugin", refused);
            assertThat(PluginFork.declaredRefusal("hello", "sha256:" + SHA, List.of(state)))
                    .contains("not trusted", "Everyone (S-1-1-0)", "trusted-plugins.toml");
            JkdTrust.use(() -> {
                throw new Rpc.Failure(Rpc.METHOD_NOT_FOUND, "method not found: trust/plugins");
            });
            assertThat(ThirdPartyPlugins.untrusted(d)).contains("not trusted", "jkd served no plugin trust list");
        } finally {
            JkdTrust.use(null);
            System.clearProperty("jk.env.JK_HOME");
        }
    }

    /** A declared plugin's fork gets no jk variable and no credential by name. */
    @Test
    void aDeclaredForksEnvironmentKeepsNoJkVariable() {
        assertThat(PluginFork.DECLARED_ENV).noneMatch(n -> n.startsWith("JK_") || n.contains("TOKEN"));
        assertThat(PluginFork.DECLARED_ENV).contains("PATH", "HOME", "JAVA_HOME");
    }

    /**
     * A plugin jar swapped for another of its size with its modification time put back is hashed
     * again, by its change time and identity where Java reads them and by its content where it does
     * not (Windows): trust is checked against the new bytes, never the old jar's hash.
     */
    @Test
    void aSameSizeJarSwapWithItsTimePutBackIsHashedAgain(@TempDir Path dir) throws Exception {
        Cas cas = new Cas(dir.resolve("cas"));
        long later = Long.MAX_VALUE / 4;
        for (boolean changeTimes : FileStamp.CHANGE_TIMES ? new boolean[] {true, false} : new boolean[] {false}) {
            Path jar = dir.resolve("p-" + changeTimes + ".jar");
            Files.writeString(jar, "plugin 0.1.0");
            FileTime written = Files.getLastModifiedTime(jar);
            String first = ThirdPartyPlugins.hashed(jar, cas, later, changeTimes);
            assertThat(first).isEqualTo(Hashing.sha256Hex(jar));
            Thread.sleep(50); // past the change time's tick
            Files.writeString(jar, "plugin 0.1.1");
            Files.setLastModifiedTime(jar, written);
            assertThat(ThirdPartyPlugins.hashed(jar, cas, later, changeTimes))
                    .as("change times %s", changeTimes)
                    .isNotEqualTo(first)
                    .isEqualTo(Hashing.sha256Hex(jar));
            assertThat(cas.pathFor(Hashing.sha256Hex(jar))).isRegularFile();
        }
    }

    /**
     * What a declared plugin may not do in the Java pack yet: jars it provides to the compiles and the
     * test JVMs refuse the plan, naming its table; commands it registers are warned of; a plugin with
     * neither is told of nothing.
     */
    @Test
    void aDeclaredPluginsProvidedJarsAreRefused(@TempDir Path dir) {
        List<String> errors = new ArrayList<>();
        List<String> problems = new ArrayList<>();
        PluginDeclarations none = new PluginDeclarations(List.of(), null, List.of());
        ThirdPartyPlugins.shapeProblems(declared(dir, ""), none, errors, problems);
        assertThat(errors).isEmpty();
        assertThat(problems).isEmpty();
        String provides = """
                [[contribute.step-dependency]]
                artifact   = "tool"
                coordinate = "com.example:tool:1.0"
                transitive = true
                for-step   = "hello-step"
                [[contribute.provided-classpath]]
                dependency = "tool"
                jars       = ["*.jar"]
                scope      = "compile-only"
                """;
        PluginDeclarations command = new PluginDeclarations(
                List.of(), null, List.of(new PluginDeclarations.CommandDecl("hello-say", "says hello")));
        ThirdPartyPlugins.shapeProblems(declared(dir, provides), command, errors, problems);
        assertThat(errors).singleElement().asString().startsWith("[java.hello] provides jars to the compiles");
        assertThat(problems).singleElement().asString().startsWith("[java.hello] commands (1)");
    }

    private static ActivePlugin declared(Path dir, String contributes) {
        PluginDescriptor manifest = PluginDescriptors.parse(
                """
                [plugin]
                id      = "hello"
                table   = "hello"
                version = "0.1.0"
                """
                        + contributes,
                "hello.toml");
        return new ActivePlugin(manifest, new PluginConfig("hello", Map.of()), dir, pathPin("hello.jar", SHA));
    }
}
