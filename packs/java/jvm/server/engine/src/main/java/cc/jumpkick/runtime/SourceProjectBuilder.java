// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compat.PassthroughEnv;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.host.DomXml;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.repo.RepoGroup;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.w3c.dom.Element;

/**
 * Builds a source-dependency dir into a jar + POM: jk via {@link LocalProjectBuilder}; Gradle/Maven
 * via wrapper-or-PATH best-effort (tests skipped, GAV-only leaf POM, no transitive deps).
 */
final class SourceProjectBuilder {

    private SourceProjectBuilder() {}

    /** The built artifact: coordinate/version plus the on-disk jar path and POM text. */
    record Built(
            @Nullable String group,
            @Nullable String artifact,
            @Nullable String version,
            Path jar,
            String pomXml) {
        String coordinate() {
            return group + ":" + artifact + ":" + version;
        }
    }

    /**
     * Build the project at {@code projectDir}. {@code versionOverride} replaces jk project
     * version (git deps); ignored for Gradle/Maven.
     */
    static Built build(
            Path projectDir,
            @Nullable String versionOverride,
            Path javaHome,
            Cas cas,
            RepoGroup repos,
            String jkVersion)
            throws IOException, InterruptedException {

        if (Files.isRegularFile(projectDir.resolve(ManifestPaths.MANIFEST))) {
            JkBuild project = declared(projectDir);
            String group = project.project().group();
            String artifact = project.project().name();
            String version = versionOverride != null
                    ? versionOverride
                    : project.project().version();
            LocalProjectBuilder.Built b = LocalProjectBuilder.build(
                    projectDir, project, group, artifact, version, javaHome, cas, repos, jkVersion);
            return new Built(b.group(), b.artifact(), b.version(), b.jar(), b.pomXml());
        }
        if (isGradleProject(projectDir)) {
            return buildGradle(projectDir, javaHome);
        }
        if (Files.isRegularFile(projectDir.resolve("pom.xml"))) {
            return buildMaven(projectDir, javaHome);
        }
        throw new IOException(projectDir + ": no jk.toml, build.gradle, build.gradle.kts or pom.xml to build");
    }

    /**
     * The jk project at {@code projectDir} as its own builds read it, at its declared version: parsed
     * from its path, so a module of a workspace carries the group, version and java it inherits from
     * its root (a text parse left them as the unresolved workspace placeholder), and read as
     * declared, as a published coordinate is.
     */
    static JkBuild declared(Path projectDir) throws IOException {
        Path manifest = projectDir.resolve(ManifestPaths.MANIFEST);
        try {
            return SnapshotQualifier.asDeclared(() -> JkBuildParser.parse(manifest));
        } catch (IOException | RuntimeException e) {
            throw e;
        } catch (Exception e) {
            throw new IOException(manifest + ": " + e.getMessage(), e);
        }
    }

    private static boolean isGradleProject(Path dir) {
        return Files.isRegularFile(dir.resolve("build.gradle"))
                || Files.isRegularFile(dir.resolve("build.gradle.kts"))
                || Files.isRegularFile(dir.resolve("settings.gradle"))
                || Files.isRegularFile(dir.resolve("settings.gradle.kts"));
    }

    // ---- Gradle ----------------------------------------------------------------

    private static Built buildGradle(Path projectDir, Path javaHome) throws IOException, InterruptedException {
        String tool = resolveTool(projectDir, "gradlew", "gradle");

        // GAV: `gradle properties` prints `group: <g>` and `version: <v>`.
        RunResult props =
                run(projectDir, javaHome, List.of(tool, userHomeArg(), "properties", "-q", "--console=plain"), true);
        if (props.exitCode() != 0) {
            throw new IOException("gradle properties failed (exit " + props.exitCode() + ") in " + projectDir);
        }
        String group = gradleProperty(props.stdout(), "group");
        String version = gradleProperty(props.stdout(), "version");
        requireGav(group, "group", projectDir);
        requireGav(version, "version", projectDir);

        // Build (tests never run): `assemble` compiles + jars main; `-x test` is belt-and-braces.
        RunResult build = run(
                projectDir,
                javaHome,
                List.of(tool, userHomeArg(), "assemble", "-x", "test", "-q", "--console=plain"),
                false);
        if (build.exitCode() != 0) {
            throw new IOException("gradle assemble failed (exit " + build.exitCode() + ") in " + projectDir);
        }

        Path jar = selectMainJar(projectDir.resolve("build/libs"), projectDir);
        String artifact = artifactFromJar(jar.getFileName().toString(), version);
        return new Built(group, artifact, version, jar, leafPom(group, artifact, version));
    }

    /** Gradle's {@code user.home}, which it takes from its command line alone (see {@link #toolHomes}). */
    private static String userHomeArg() {
        return "-Duser.home=" + System.getProperty("user.home");
    }

    /** Parse a `key: value` line from `gradle properties` output; null if absent/blank/unspecified. */
    static @Nullable String gradleProperty(String propertiesOutput, String key) {
        String prefix = key + ":";
        for (String line : propertiesOutput.split("\n")) {
            String trimmed = line.strip();
            if (trimmed.startsWith(prefix)) {
                String value = trimmed.substring(prefix.length()).strip();
                if (value.isEmpty() || value.equals("unspecified")) return null;
                return value;
            }
        }
        return null;
    }

    /** Strip a trailing {@code -<version>} and {@code .jar} to recover the archive base name. */
    static String artifactFromJar(String jarFileName, @Nullable String version) {
        String base = jarFileName.endsWith(".jar") ? jarFileName.substring(0, jarFileName.length() - 4) : jarFileName;
        String suffix = "-" + version;
        if (base.endsWith(suffix)) {
            base = base.substring(0, base.length() - suffix.length());
        }
        return base;
    }

    // ---- Maven -----------------------------------------------------------------

    private static Built buildMaven(Path projectDir, Path javaHome) throws IOException, InterruptedException {
        String tool = resolveTool(projectDir, "mvnw", "mvn");

        Gav gav = parseMavenGav(projectDir.resolve("pom.xml"));
        requireGav(gav.group(), "groupId", projectDir);
        requireGav(gav.artifact(), "artifactId", projectDir);
        requireGav(gav.version(), "version", projectDir);

        // `-Dmaven.test.skip=true` skips test *compile* and *run*; `-DskipTests` is belt-and-braces.
        RunResult build = run(
                projectDir, javaHome, List.of(tool, "package", "-q", "-DskipTests", "-Dmaven.test.skip=true"), false);
        if (build.exitCode() != 0) {
            throw new IOException("mvn package failed (exit " + build.exitCode() + ") in " + projectDir);
        }

        Path target = projectDir.resolve(BuildLayout.TARGET);
        Path preferred = target.resolve(gav.artifact() + "-" + gav.version() + ".jar");
        Path jar = Files.isRegularFile(preferred) ? preferred : selectMainJar(target, projectDir);
        return new Built(
                gav.group(), gav.artifact(), gav.version(), jar, leafPom(gav.group(), gav.artifact(), gav.version()));
    }

    record Gav(
            @Nullable String group,
            @Nullable String artifact,
            @Nullable String version) {}

    /** Read groupId/artifactId/version from a {@code pom.xml}, inheriting group/version from {@code <parent>}. */
    static Gav parseMavenGav(Path pomXml) throws IOException {
        Element project;
        try {
            // A path/git dependency's pom.xml is third-party content, so it goes through the same
            // hardened parser as every other document jk reads.
            project = DomXml.parse(pomXml).getDocumentElement();
        } catch (IOException | RuntimeException e) {
            throw new IOException("failed to parse " + pomXml + ": " + e.getMessage(), e);
        }
        Element parent = DomXml.childElement(project, "parent");
        String group = childText(project, "groupId");
        if (group == null && parent != null) group = childText(parent, "groupId");
        String artifact = childText(project, "artifactId");
        String version = childText(project, "version");
        if (version == null && parent != null) version = childText(parent, "version");
        if (version != null && version.contains("${")) {
            throw new IOException(pomXml + ": version `" + version + "` uses an unresolved property;"
                    + " a path or git dependency needs a literal version");
        }
        return new Gav(group, artifact, version);
    }

    /** Text of the first direct child element named {@code tag}, or null when absent or blank. */
    private static @Nullable String childText(Element parent, String tag) {
        Element child = DomXml.childElement(parent, tag);
        if (child == null) return null;
        String text = child.getTextContent();
        return text == null || text.isBlank() ? null : text.strip();
    }

    // ---- shared helpers --------------------------------------------------------

    /** GAV-only POM (no {@code <dependencies>}): the foreign jar is a leaf dependency. */
    static String leafPom(@Nullable String group, @Nullable String artifact, @Nullable String version) {
        return """
                <?xml version="1.0" encoding="UTF-8"?>
                <project xmlns="http://maven.apache.org/POM/4.0.0">
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>%s</groupId>
                  <artifactId>%s</artifactId>
                  <version>%s</version>
                  <packaging>jar</packaging>
                </project>
                """.formatted(group, artifact, version);
    }

    private static void requireGav(@Nullable String value, String what, Path projectDir) throws IOException {
        if (value == null || value.isBlank()) {
            throw new IOException(projectDir + ": could not determine " + what + " for the dependency target");
        }
    }

    /**
     * Pick the single main jar from {@code libsDir}, ignoring {@code -sources}/{@code -javadoc}/{@code
     * -plain} classifier jars. Fails fast on zero (nothing built) or more than one (multi-artifact /
     * multi-module project — not supported for a source dependency).
     */
    static Path selectMainJar(Path libsDir, Path projectDir) throws IOException {
        if (!Files.isDirectory(libsDir)) {
            throw new IOException(projectDir + ": no output directory " + libsDir + " after build");
        }
        List<Path> candidates = new ArrayList<>();
        PathUtil.childFiles(libsDir).forEach(p -> {
            String n = p.getFileName().toString();
            if (n.endsWith(".jar")
                    && !n.endsWith("-sources.jar")
                    && !n.endsWith("-javadoc.jar")
                    && !n.endsWith("-plain.jar")) {
                candidates.add(p);
            }
        });
        if (candidates.isEmpty()) {
            throw new IOException(projectDir + ": no jar produced in " + libsDir);
        }
        if (candidates.size() > 1) {
            List<String> names = candidates.stream()
                    .map(p -> p.getFileName().toString())
                    .sorted()
                    .toList();
            throw new IOException(projectDir + ": more than one jar in " + libsDir + " " + names
                    + "; a source dependency must build exactly one");
        }
        return candidates.get(0);
    }

    /**
     * Prefer the project's wrapper ({@code <wrapper>} / {@code <wrapper>.bat} on Windows) when present
     * and executable; else the {@code <bin>} tool on {@code PATH}; else fail fast.
     */
    static String resolveTool(Path projectDir, String wrapper, String bin) throws IOException {
        String wrapperName = Os.isWindows() ? wrapper + ".bat" : wrapper;
        Path wrapperPath = projectDir.resolve(wrapperName);
        // Maven's Windows wrapper is `mvnw.cmd`; try it as a fallback.
        if (Os.isWindows() && !Files.exists(wrapperPath) && wrapper.equals("mvnw")) {
            wrapperPath = projectDir.resolve("mvnw.cmd");
        }
        if (Files.isRegularFile(wrapperPath)) {
            if (!PathUtil.isRunnable(wrapperPath)) {
                throw new IOException(
                        wrapperPath + " is not executable; chmod +x it, or delete it to use " + bin + " from PATH");
            }
            return wrapperPath.toAbsolutePath().toString();
        }
        Path onPath = findOnPath(bin);
        if (onPath != null) {
            return onPath.toAbsolutePath().toString();
        }
        throw new IOException("cannot build " + projectDir + ": no " + wrapper + " wrapper and no " + bin + " on PATH");
    }

    private static @Nullable Path findOnPath(String bin) {
        String path = BuildEnv.get("PATH");
        if (path == null) return null;
        List<String> names = Os.isWindows() ? List.of(bin + ".bat", bin + ".cmd", bin + ".exe", bin) : List.of(bin);
        for (String dir : SearchPath.entries(path)) {
            Path dirPath = SearchPath.path(dir);
            if (dirPath == null) continue;
            for (String name : names) {
                Path candidate = dirPath.resolve(name);
                if (Files.isRegularFile(candidate) && PathUtil.isRunnable(candidate)) {
                    return candidate;
                }
            }
        }
        return null;
    }

    private record RunResult(int exitCode, String stdout) {}

    /**
     * Gradle's and Maven's user homes under {@code userHome} (this process's {@code user.home}: the
     * pack host takes it from {@code HOME}): a JVM reads the account's home from the password
     * database, so a build under a private {@code HOME} would otherwise write the account's {@code
     * ~/.gradle} and {@code ~/.m2}. A {@code GRADLE_USER_HOME} already set is kept; {@code
     * MAVEN_OPTS} is ours ({@link PassthroughEnv} drops the shell's).
     */
    static void toolHomes(Map<String, String> env, @Nullable String userHome) {
        if (userHome == null || userHome.isBlank()) return;
        String gradle = env.get("GRADLE_USER_HOME");
        if (gradle == null || gradle.isBlank())
            env.put("GRADLE_USER_HOME", Path.of(userHome, ".gradle").toString());
        env.put("MAVEN_OPTS", "-Duser.home=" + userHome);
    }

    /**
     * Run {@code command} in {@code projectDir} with the child environment {@link PassthroughEnv}
     * defines (override vars stripped, JAVA_HOME set to {@code javaHome}, its {@code bin} first on
     * PATH). When {@code captureStdout}, stdout is returned and stderr discarded; otherwise both
     * streams are discarded. This is best-effort: we never surface the tool's console.
     */
    private static RunResult run(Path projectDir, Path javaHome, List<String> command, boolean captureStdout)
            throws IOException, InterruptedException {
        ProcessBuilder pb = new ProcessBuilder(command).directory(projectDir.toFile());
        PassthroughEnv.apply(pb.environment(), javaHome);
        toolHomes(pb.environment(), System.getProperty("user.home"));
        pb.redirectError(ProcessBuilder.Redirect.DISCARD);
        if (!captureStdout) {
            pb.redirectOutput(ProcessBuilder.Redirect.DISCARD);
            Process p = JobWorkers.start(pb);
            return new RunResult(p.waitFor(), "");
        }
        Process p = JobWorkers.start(pb);
        // Drain stdout fully before waitFor() to avoid a pipe-buffer deadlock.
        String out;
        try (InputStream in = p.getInputStream()) {
            ByteArrayOutputStream buf = new ByteArrayOutputStream();
            in.transferTo(buf);
            out = buf.toString(StandardCharsets.UTF_8);
        }
        return new RunResult(p.waitFor(), out);
    }
}
