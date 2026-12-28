// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolProgress;
import cc.jumpkick.compat.ToolProvisioning;
import cc.jumpkick.compat.ToolRegistry;
import cc.jumpkick.gradle.GradleResolver;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.http.Http;
import cc.jumpkick.mvn.MavenResolver;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The programs this pack runs by name (describe's {@code programs}): {@code jk mvn …} and {@code
 * jk gradle …}, as the Java jk's passthrough commands. jk's own provisioning picks the
 * distribution ({@link MavenResolver}: the project's Maven wrapper version, else jk's default;
 * {@link GradleResolver}: its Gradle wrapper's) and installs it under jk's tools directory, the
 * archive fetched through jkd ({@link ToolDownloads}) and verified as a download is; the client
 * runs its launcher in the user's directory with the user's arguments and terminal, on the
 * caller's {@code JAVA_HOME}, or this host's JDK where the caller has none.
 *
 * <p>Not done, said here so nothing claims it: the Java jk's Maven event spy (the reactor journaled
 * into {@code jk results}) and its {@code --tools-dir} and {@code --no-discover}
 * options; and without a {@code JAVA_HOME} the run is on the pack's JDK, not the project's pinned one.
 */
final class ToolPrograms {

    private ToolPrograms() {}

    /** The names, as describe lists them. */
    static final List<String> NAMES = List.of("mvn", "gradle");

    /** jk's {@code jk android} (SDK licences, devices): a name this release refuses, said as such. */
    static final String ANDROID = "android";

    /** What describe lists as programs: {@link #NAMES} and the refused {@link #ANDROID}. */
    static List<String> described() {
        return Stream.concat(NAMES.stream(), Stream.of(ANDROID)).toList();
    }

    /**
     * What the program's environment gets where the caller's leaves it unset (the client expands
     * {@code ${HOME}} from the caller's environment and drops a default whose variable is unset):
     * the tool's user home under the caller's {@code HOME}. A JVM takes {@code user.home} from the
     * account (the password database), not from {@code HOME}, so without it Gradle and Maven run
     * under a private {@code HOME} would still write the account's {@code ~/.gradle} and {@code
     * ~/.m2}. With an ordinary {@code HOME} the values are the tools' own defaults. A caller's own
     * {@code GRADLE_USER_HOME} or {@code MAVEN_OPTS} is kept as it is (with {@code MAVEN_OPTS} set,
     * the caller names {@code user.home} there or Maven takes the account's), and so is its {@code
     * JAVA_HOME}: a wrapper of Gradle 6 runs on no JDK this pack does; {@code jdk} is for a caller
     * without one.
     */
    static Map<String, String> envDefault(boolean gradle, Path jdk) {
        String java = jdk.toString();
        return gradle
                ? Map.of("GRADLE_USER_HOME", "${HOME}/.gradle", "JAVA_HOME", java)
                : Map.of("MAVEN_OPTS", "-Duser.home=${HOME}", "JAVA_HOME", java);
    }

    /**
     * The same for Gradle's {@code user.home}, where {@code mavenLocal()} is: only its command line
     * carries it into the build ({@code GRADLE_OPTS} sets the launcher's alone).
     */
    static List<String> argvDefault(boolean gradle) {
        return gradle ? List.of("-Duser.home=${HOME}") : List.of();
    }

    /** The program {@code p}'s spec names, or null when it names none of {@link #NAMES}. */
    static @Nullable Map<String, Object> resolve(Map<String, Object> p, JkdFetch.@Nullable Caller through)
            throws InterruptedException {
        String spec = J.str(p, "spec", "").strip();
        if (spec.equals(ANDROID)) {
            // Refused before anything is fetched (no SDK, no licence prompt, no device).
            return J.obj(
                    "diagnostics",
                    J.list(J.obj(
                            "severity",
                            "error",
                            "code",
                            "java:unsupported",
                            "message",
                            "jk android: not run: " + Android.NOT_BUILT + " (the Android SDK, its licences and"
                                    + " devices come with Android support): build Android modules with Gradle and"
                                    + " the Android Gradle Plugin meanwhile; Android is planned after the first"
                                    + " release (docs/roadmap.md, decision 7)")));
        }
        if (!NAMES.contains(spec)) return null;
        boolean gradle = spec.equals("gradle");
        String shown = gradle ? "Gradle" : "Maven";
        Path dir = Path.of(J.str(p, "dir", ".")).toAbsolutePath().normalize();
        Path downloads = null;
        try {
            ToolDistribution dist = gradle ? new GradleResolver().resolve(dir) : new MavenResolver().resolve(dir);
            Path tmp = JkDirs.tmp();
            Files.createDirectories(tmp);
            downloads = Files.createTempDirectory(tmp, "jk-tool-download-");
            ToolProvisioning.Result r = ToolProvisioning.provision(
                    dist,
                    new ToolRegistry(JkDirs.tools()),
                    new Http(),
                    ToolProvisioning.Policy.DEFAULT,
                    ToolProgress.NONE,
                    new ToolDownloads(through, downloads));
            return J.obj(
                    "name",
                    spec,
                    "identity",
                    (gradle ? "gradle-" : "apache-maven-") + r.tool().version(),
                    "argv",
                    List.of(r.tool().binary().toAbsolutePath().toString()),
                    "envDefault",
                    envDefault(gradle, Path.of(System.getProperty("java.home"))),
                    "argvDefault",
                    argvDefault(gradle));
        } catch (IOException | RuntimeException e) {
            return J.obj(
                    "diagnostics",
                    J.list(J.obj(
                            "severity",
                            "error",
                            "code",
                            "java:tool",
                            "message",
                            shown + " could not be provisioned for " + dir + ": " + e.getMessage())));
        } finally {
            if (downloads != null) PathUtil.deleteRecursively(downloads);
        }
    }
}
