// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.RequestShell;
import cc.jumpkick.discovery.Probes;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The homes the JDK probes read are those of the terminal that asked, however the daemon was
 * started, and one terminal's listing never answers another's.
 */
class AskersToolHomesTest {

    @BeforeEach
    @AfterEach
    void reset() {
        JdkEnsure.resetSharedRegistries();
    }

    @Test
    void each_terminal_sees_the_jdks_of_its_own_gradle_user_home(@TempDir Path tmp) throws Exception {
        Path one = tmp.resolve("one");
        Path two = tmp.resolve("two");
        Path provisioned = jdk(one.resolve("jdks/eclipse_adoptium-21-amd64-linux.2/jdk-21.0.5"));
        Path listed = jdk(tmp.resolve("kept/jdk-21"));
        Files.createDirectories(two);
        Files.writeString(
                two.resolve("gradle.properties"),
                "org.gradle.java.installations.paths=" + listed.toString().replace('\\', '/')
                        + "\norg.gradle.java.installations.fromEnv=MY_JDK\n");
        Path mine = jdk(tmp.resolve("mine/jdk-21"));

        assertThat(homes(Map.of("GRADLE_USER_HOME", one.toString())))
                .contains(provisioned)
                .doesNotContain(listed);
        assertThat(homes(Map.of("GRADLE_USER_HOME", two.toString(), "MY_JDK", mine.toString())))
                .contains(listed, mine)
                .doesNotContain(provisioned);
        assertThat(homes(Map.of("GRADLE_USER_HOME", two.toString())))
                .contains(listed)
                .doesNotContain(mine);
    }

    @Test
    void coursiers_jabbas_and_jks_own_lists_are_the_askers(@TempDir Path tmp) throws Exception {
        Path coursier = jdk(tmp.resolve("cs/temurin-21"));
        Path jabba = jdk(tmp.resolve("jabba/jdk/temurin-21"));
        Path named = jdk(tmp.resolve("named/jdk-21"));

        assertThat(homes(Map.of(
                        "COURSIER_JVM_CACHE", tmp.resolve("cs").toString(),
                        "JABBA_HOME", tmp.resolve("jabba").toString(),
                        "JK_JDK_PATHS", named.toString())))
                .contains(coursier, jabba, named);
        assertThat(homes(Map.of("PATH", "/bin"))).doesNotContain(coursier, jabba, named);
    }

    private static List<Path> homes(Map<String, String> env) throws Exception {
        // Every probe, whatever list the suite itself runs under.
        Map<String, String> all = new HashMap<>(env);
        all.put(Probes.ALLOWLIST_ENV, "gradle,gradle-properties,coursier,jabba,jdk-paths");
        return RequestShell.where(
                all,
                () -> JdkEnsure.sharedRegistry(null, null).listEveryHit().stream()
                        .map(JdkHit::home)
                        .toList());
    }

    private static Path jdk(Path home) throws IOException {
        Files.createDirectories(home.resolve("bin"));
        Files.writeString(JdkFingerprint.java(home), "#!/fake");
        Files.writeString(JdkFingerprint.javac(home), "#!/fake");
        Files.writeString(home.resolve("release"), "JAVA_VERSION=\"21.0.5\"\nIMPLEMENTOR=\"Eclipse Adoptium\"\n");
        return home;
    }
}
