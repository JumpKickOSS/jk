// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.PluginDeclaration;
import java.nio.file.Files;
import java.nio.file.Path;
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

    /** A coordinate pin is refused by name: only a jar pinned by path runs. */
    @Test
    void aCoordinatePinIsRefused(@TempDir Path dir) {
        PluginDeclaration d = new PluginDeclaration("hello", "com.example", "hello", "1.0", null, SHA, Map.of());
        assertThat(ThirdPartyPlugins.check(dir, d).problem()).contains("pinned by Maven coordinate");
        assertThat(ThirdPartyPlugins.trustKey(d)).isEqualTo("com.example:hello");
    }

    /** A step's fork refuses a trust key the user's list does not hold, before it starts anything. */
    @Test
    void aStepOfAnUntrustedPluginDoesNotFork(@TempDir Path dir) throws Exception {
        Path jar = dir.resolve("p.jar");
        Files.writeString(jar, "x");
        String why = PluginFork.declaredRefusal("hello", "sha256:" + "cd".repeat(32), List.of(jar));
        assertThat(why).contains("not trusted", "jk trust plugin sha256:" + "cd".repeat(32));
        assertThat(PluginFork.declaredRefusal("hello", "", List.of(jar))).contains("not trusted");
    }

    /** A declared plugin's fork gets no jk variable and no credential by name. */
    @Test
    void aDeclaredForksEnvironmentKeepsNoJkVariable() {
        assertThat(PluginFork.DECLARED_ENV).noneMatch(n -> n.startsWith("JK_") || n.contains("TOKEN"));
        assertThat(PluginFork.DECLARED_ENV).contains("PATH", "HOME", "JAVA_HOME");
    }
}
