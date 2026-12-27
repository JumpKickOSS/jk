// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class ToolProgramsTest {

    private static final Path JDK = Path.of("jdks", "host");

    /** The host's JDK is only a default: a caller's JAVA_HOME decides what Gradle or Maven runs on. */
    @Test
    void theCallersJavaHomeIsKept() {
        assertThat(ToolPrograms.envDefault(true, JDK)).containsEntry("JAVA_HOME", JDK.toString());
        assertThat(ToolPrograms.envDefault(false, JDK)).containsEntry("JAVA_HOME", JDK.toString());
    }

    /**
     * jk gradle and jk mvn follow the caller's HOME: the JVM takes user.home from the
     * account, so Gradle's user home and Maven's user.home are handed as defaults from ${HOME}.
     */
    @Test
    void gradleAndMavenTakeTheirUserHomeFromTheCallersHome() {
        assertThat(ToolPrograms.envDefault(true, JDK)).containsEntry("GRADLE_USER_HOME", "${HOME}/.gradle");
        assertThat(ToolPrograms.envDefault(false, JDK)).containsEntry("MAVEN_OPTS", "-Duser.home=${HOME}");
        assertThat(ToolPrograms.argvDefault(true)).containsExactly("-Duser.home=${HOME}");
        assertThat(ToolPrograms.argvDefault(false)).isEmpty();
    }

    /** jk import takes a build root's settings file as the Java-only jk did. */
    @Test
    @SuppressWarnings("unchecked")
    void importTakesPomsBuildScriptsAndSettingsFiles() {
        List<Map<String, Object>> files =
                (List<Map<String, Object>>) PackHostMain.PackHost.descriptor().get("nativeFiles");
        assertThat(files.stream().filter(f -> "import".equals(f.get("role"))).map(f -> f.get("pattern")))
                .containsExactly("pom.xml", "build.gradle*", "settings.gradle*");
    }
}
