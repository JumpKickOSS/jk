// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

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

/** What a framework keeps out of everything that ships: modules while planning, jars by their manifest in the worker. */
class UnshippedTest {

    private static final Unshipped BOOT = new Unshipped(
            Set.of("org.springframework.boot:spring-boot-devtools"),
            Set.of("org.springframework.boot:spring-boot-docker-compose"),
            Map.of("Spring-Boot-Jar-Type", List.of("annotation-processor", "development-tool")));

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
