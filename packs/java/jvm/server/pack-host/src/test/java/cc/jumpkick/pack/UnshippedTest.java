// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths.Shape;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.jar.Attributes;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.ValueSource;

/** What a framework keeps out of everything that ships: modules while planning, jars by their manifest in the worker. */
class UnshippedTest {

    private static final Unshipped BOOT = new Unshipped(
            Set.of("org.springframework.boot:spring-boot-devtools"),
            Set.of("org.springframework.boot:spring-boot-docker-compose"),
            Map.of("Spring-Boot-Jar-Type", List.of("annotation-processor", "development-tool")),
            Shape.of(ClasspathResolver.RUNTIME),
            Shape.of(ClasspathResolver.RUN),
            Shape.of(ClasspathResolver.RUNTIME),
            true);

    @TempDir
    Path dir;

    @Test
    void aModuleOnlyDevelopmentTakesIsLeftOutByName() {
        Resolutions.Pkg boot = pkg("maven:org.springframework.boot:spring-boot");
        Resolutions.Pkg other = pkg("maven:com.example:spring-boot-devtools");
        assertThat(BOOT.packages(List.of(
                        boot,
                        pkg("maven:org.springframework.boot:spring-boot-devtools"),
                        pkg("maven:org.springframework.boot:spring-boot-devtools:sources"),
                        other)))
                .containsExactly(boot, other);
    }

    /** jk run starts the packager's jar, and Docker Compose support there starts the project's services. */
    @Test
    void theJarThatRunsKeepsWhatNothingElseShips() {
        Resolutions.Pkg boot = pkg("maven:org.springframework.boot:spring-boot");
        Resolutions.Pkg compose = pkg("maven:org.springframework.boot:spring-boot-docker-compose");
        List<Resolutions.Pkg> runtime =
                List.of(boot, compose, pkg("maven:org.springframework.boot:spring-boot-devtools"));
        assertThat(BOOT.packaged(runtime)).containsExactly(boot, compose);
        assertThat(BOOT.packages(runtime)).containsExactly(boot);
    }

    /**
     * Real builds of start.spring.io's projects: Boot's program starts with what is provided, its war has
     * that apart, and its optional dependencies are in what Boot 3's Maven plugin writes and not in Boot 4's.
     */
    @ParameterizedTest
    @CsvSource({"3.5.9, true", "4.0.0, false", "4.2.1, false"})
    void bootRunsWithWhatIsProvidedAndShipsOptionalOnesUntil4(String version, boolean optional) {
        Unshipped boot = Unshipped.of(
                build("[java.spring-boot]\nversion = \"" + version + "\"\nexclude = [\"org.x:left\"]\n"),
                dir,
                LockRows.lock(
                        LockRows.jar("org.springframework.boot:spring-boot", version, "0".repeat(64), Scope.MAIN)));

        assertThat(boot.runsProvided()).isTrue();
        for (Shape shape : List.of(boot.ships(), boot.launches())) {
            assertThat(shape.takes(Scope.PROVIDED, dep(false))).isTrue();
        }
        assertThat(boot.warLib().takes(Scope.PROVIDED, dep(false))).isFalse();
        assertThat(boot.warLib().takes(Scope.MAIN, dep(true))).isEqualTo(optional);
        assertThat(boot.ships().takes(Scope.MAIN, dep(true))).isEqualTo(optional);
        assertThat(boot.launches().takes(Scope.MAIN, dep(true)))
                .as("spring-boot:run has what is optional")
                .isTrue();
        assertThat(boot.ships().takes(Scope.PROVIDED, dep(true)))
                .as("provided and optional: the compiler's alone")
                .isFalse();
        assertThat(boot.packages(List.of(pkg("maven:org.x:left"), pkg("maven:org.x:kept"))))
                .extracting(Resolutions.Pkg::id)
                .containsExactly("maven:org.x:kept");
    }

    /** A plain application, and every framework that starts its program without what is provided. */
    @ParameterizedTest
    @ValueSource(strings = {"", "[java.micronaut]\nversion = \"5.1.0\"\n", "[java.quarkus]\nversion = \"4.0.2.1\"\n"})
    void anythingElseRunsAndShipsWithoutWhatIsProvided(String table) {
        Unshipped plain = Unshipped.of(build(table), dir, Lockfile.EMPTY);

        for (Shape shape : List.of(plain.ships(), plain.launches(), plain.warLib())) {
            assertThat(shape.takes(Scope.PROVIDED, dep(false))).isFalse();
            assertThat(shape.takes(Scope.MAIN, dep(false))).isTrue();
        }
        assertThat(plain.ships().takes(Scope.MAIN, dep(true))).isTrue();
        assertThat(plain.warLib().takes(Scope.MAIN, dep(true)))
                .as("maven-war-plugin leaves an optional dependency out")
                .isFalse();
    }

    private static Dependency dep(boolean optional) {
        return new Dependency("org.x:lib", VersionSelector.parse("1.0")).withOptional(optional);
    }

    private static JkBuild build(String tables) {
        return JkBuildParser.parse("name = \"app\"\nversion = \"1\"\n[java]\ngroup = \"g\"\nversion = 21\n" + tables);
    }

    @Test
    void aJarIsLeftOutByWhatItsManifestSays() throws Exception {
        Path plain = jar("plain.jar", null);
        Path library = jar("library.jar", "library");
        Path processor = jar("processor.jar", "annotation-processor");
        Map<String, Object> spec = J.obj(Unshipped.SPEC, BOOT.spec());
        assertThat(Unshipped.shipped(List.of(dir, plain, processor, library), spec))
                .containsExactly(dir, plain, library);
        assertThat(Unshipped.shipped(List.of(processor), J.obj()))
                .as("without a framework that says so, every jar ships")
                .containsExactly(processor);
    }

    private Path jar(String name, @Nullable String type) throws Exception {
        Manifest manifest = new Manifest();
        manifest.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        if (type != null) manifest.getMainAttributes().putValue("Spring-Boot-Jar-Type", type);
        Path jar = dir.resolve(name);
        new JarOutputStream(Files.newOutputStream(jar), manifest).close();
        return jar;
    }

    private static Resolutions.Pkg pkg(String id) {
        return new Resolutions.Pkg(id, "4.1.2", "central", "a.jar", null, null, "sha256:0", 1, null);
    }
}
