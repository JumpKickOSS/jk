// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.testing.FakeBuildIo;
import io.quarkus.bootstrap.model.ApplicationModel;
import io.quarkus.bootstrap.model.ApplicationModelBuilder;
import io.quarkus.maven.dependency.ArtifactKey;
import io.quarkus.maven.dependency.DependencyFlags;
import io.quarkus.maven.dependency.ResolvedDependency;
import io.quarkus.maven.dependency.ResolvedDependencyBuilder;
import io.quarkus.paths.PathList;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What the augment does with a runtime artifact Quarkus's resolver found and the lock does not
 * name: it leaves it out of the application, and the user hears so on a build that passes — the
 * fork's notice reaches the step as a notice, not as output kept only when the fork fails.
 */
class LockedAppModelTest {

    private static ResolvedDependencyBuilder runtime(String group, String artifact, String version, Path jar) {
        return ResolvedDependencyBuilder.newInstance()
                .setGroupId(group)
                .setArtifactId(artifact)
                .setVersion(version)
                .setResolvedPaths(PathList.of(jar))
                .setFlags(DependencyFlags.RUNTIME_CP | DependencyFlags.DEPLOYMENT_CP | DependencyFlags.DIRECT);
    }

    private static ApplicationModel resolved(Path dir) throws Exception {
        Path appJar = Files.writeString(dir.resolve("app.jar"), "APP");
        ApplicationModelBuilder model = new ApplicationModelBuilder();
        model.setAppArtifact(ResolvedDependencyBuilder.newInstance()
                .setGroupId("com.example")
                .setArtifactId("app")
                .setVersion("1.0.0")
                .setResolvedPaths(PathList.of(appJar)));
        model.addDependency(runtime("io.quarkus", "quarkus-core", "4.0.2", dir.resolve("quarkus-core.jar")));
        // An extension's conditional runtime dependency: Quarkus resolves it, the lock never saw it.
        model.addDependency(runtime("io.smallrye", "smallrye-conditional", "2.1.0", dir.resolve("conditional.jar")));
        return model.build();
    }

    @Test
    void an_unlocked_runtime_artifact_is_left_out_and_its_notice_reaches_the_step(@TempDir Path dir) throws Exception {
        LockedClosure lock = LockedClosure.of(List.of(new LockedClosure.Artifact(
                "io.quarkus", "quarkus-core", "4.0.2", dir.resolve("store/quarkus-core-4.0.2.jar"), false)));
        Path notices = dir.resolve("notices.txt");

        ApplicationModel enforced =
                LockedAppModel.enforce(resolved(dir), lock, ForkNotices.to(notices), QuarkusAugmentMain.LOG_PREFIX);

        assertThat(enforced.getRuntimeDependencies())
                .extracting(ResolvedDependency::getArtifactId)
                .containsExactly("quarkus-core");

        FakeBuildIo step = new FakeBuildIo(dir.resolve("step"), "quarkus");
        ForkNotices.relay(notices, step);

        assertThat(step.diagnostics())
                .singleElement()
                .satisfies(notice -> assertThat(notice)
                        .startsWith("notice: not shipped, missing from jk-lock.toml")
                        .contains("io.smallrye:smallrye-conditional:2.1.0")
                        .doesNotContain("quarkus-core"));
    }

    /** Quarkus's augmentation checks each extension's {@code requires-quarkus-version} off the model it is given. */
    @Test
    void the_quarkus_an_extension_asks_for_stays_in_the_model(@TempDir Path dir) throws Exception {
        ApplicationModelBuilder model = new ApplicationModelBuilder();
        model.setAppArtifact(ResolvedDependencyBuilder.newInstance()
                .setGroupId("com.example")
                .setArtifactId("app")
                .setVersion("1.0.0")
                .setResolvedPaths(PathList.of(Files.writeString(dir.resolve("app.jar"), "APP"))));
        model.addDependency(runtime("io.quarkus", "quarkus-core", "4.0.2", dir.resolve("quarkus-core.jar")));
        ArtifactKey extension = ArtifactKey.ga("org.acme", "acme-extension");
        model.addRequiredQuarkusVersion(extension, "[4.1,)");
        LockedClosure lock = LockedClosure.of(List.of(new LockedClosure.Artifact(
                "io.quarkus", "quarkus-core", "4.0.2", dir.resolve("store/quarkus-core-4.0.2.jar"), false)));

        ApplicationModel enforced = LockedAppModel.enforce(
                model.build(), lock, ForkNotices.to(dir.resolve("notices.txt")), QuarkusAugmentMain.LOG_PREFIX);

        assertThat(enforced.getRequiredQuarkusVersions()).containsOnly(Map.entry(extension, "[4.1,)"));
        assertThat(LockedAppModel.withPathsRelocated(enforced, dir.resolve("none"), dir.resolve("to"))
                        .getRequiredQuarkusVersions())
                .containsOnly(Map.entry(extension, "[4.1,)"));
    }

    @Test
    void the_notice_advises_what_holds_for_a_build_and_for_a_lock(@TempDir Path dir) throws Exception {
        LockedClosure lock = LockedClosure.of(List.of(new LockedClosure.Artifact(
                "io.quarkus", "quarkus-core", "4.0.2", dir.resolve("store/quarkus-core-4.0.2.jar"), false)));
        Path notices = dir.resolve("notices.txt");

        LockedAppModel.enforce(resolved(dir), lock, ForkNotices.to(notices), QuarkusAugmentMain.LOG_PREFIX);

        // The same words fit a build and a lock.
        assertThat(Files.readString(notices))
                .isEqualTo("not shipped, missing from jk-lock.toml; add to [java.dependencies]:"
                        + " io.smallrye:smallrye-conditional:2.1.0\n");
    }

    @Test
    void a_platform_native_the_lock_lacks_is_called_optional_never_advised_into_the_manifest(@TempDir Path dir)
            throws Exception {
        Path appJar = Files.writeString(dir.resolve("app.jar"), "APP");
        ApplicationModelBuilder model = new ApplicationModelBuilder();
        model.setAppArtifact(ResolvedDependencyBuilder.newInstance()
                .setGroupId("com.example")
                .setArtifactId("app")
                .setVersion("1.0.0")
                .setResolvedPaths(PathList.of(appJar)));
        model.addDependency(runtime("io.quarkus", "quarkus-core", "4.0.2", dir.resolve("quarkus-core.jar")));
        // brotli4j's POM adds the machine's own natives by an OS profile; the lock holds none.
        model.addDependency(
                runtime("com.aayushatharva.brotli4j", "native-linux-x86_64", "1.24.0", dir.resolve("native.jar")));
        model.addDependency(runtime("io.smallrye", "smallrye-conditional", "2.1.0", dir.resolve("conditional.jar")));
        LockedClosure lock = LockedClosure.of(List.of(new LockedClosure.Artifact(
                "io.quarkus", "quarkus-core", "4.0.2", dir.resolve("store/quarkus-core-4.0.2.jar"), false)));
        Path notices = dir.resolve("notices.txt");

        ApplicationModel enforced =
                LockedAppModel.enforce(model.build(), lock, ForkNotices.to(notices), QuarkusAugmentMain.LOG_PREFIX);

        assertThat(enforced.getRuntimeDependencies())
                .extracting(ResolvedDependency::getArtifactId)
                .containsExactly("quarkus-core");
        assertThat(Files.readAllLines(notices))
                .containsExactly(
                        "not shipped, optional and platform-specific:"
                                + " com.aayushatharva.brotli4j:native-linux-x86_64:1.24.0, this machine's native"
                                + " library, which its POM adds for this platform only; jk-lock.toml locks no"
                                + " per-platform artifacts yet, so the application goes without it and loses Brotli"
                                + " (br) HTTP compression; do not add it to [java.dependencies], which would pin this"
                                + " platform's jar on every platform",
                        "not shipped, missing from jk-lock.toml; add to [java.dependencies]:"
                                + " io.smallrye:smallrye-conditional:2.1.0");
    }

    @Test
    void platform_specific_means_an_os_and_an_architecture_in_the_artifact_or_classifier() {
        assertThat(LockedAppModel.platformSpecific("com.aayushatharva.brotli4j:native-osx-aarch64:1.24.0"))
                .isTrue();
        assertThat(LockedAppModel.platformSpecific("io.netty:netty-transport-native-epoll:linux-x86_64:4.2.0"))
                .isTrue();
        assertThat(LockedAppModel.platformSpecific("io.netty:netty-tcnative:windows-x86_64:2.0.70"))
                .isTrue();
        assertThat(LockedAppModel.platformSpecific("com.aayushatharva.brotli4j:brotli4j:1.24.0"))
                .isFalse();
        assertThat(LockedAppModel.platformSpecific("io.smallrye:smallrye-conditional:2.1.0"))
                .isFalse();
        // The group is not read: linux.x86_64 there names no artifact's platform.
        assertThat(LockedAppModel.platformSpecific("org.linux.x86_64:tools:1.0"))
                .isFalse();
    }

    @Test
    void a_closure_the_lock_covers_says_nothing(@TempDir Path dir) throws Exception {
        LockedClosure lock = LockedClosure.of(List.of(
                new LockedClosure.Artifact("io.quarkus", "quarkus-core", "4.0.2", dir.resolve("core.jar"), false),
                new LockedClosure.Artifact(
                        "io.smallrye", "smallrye-conditional", "2.1.0", dir.resolve("conditional.jar"), false)));
        Path notices = dir.resolve("notices.txt");

        LockedAppModel.enforce(resolved(dir), lock, ForkNotices.to(notices), QuarkusAugmentMain.LOG_PREFIX);

        FakeBuildIo step = new FakeBuildIo(dir.resolve("step"), "quarkus");
        ForkNotices.relay(notices, step);
        assertThat(notices).doesNotExist();
        assertThat(step.diagnostics()).isEmpty();
    }

    @Test
    void a_fork_named_no_notices_file_only_prints(@TempDir Path dir) throws Exception {
        assertThat(System.getProperty(ForkNotices.PROPERTY)).isNull();
        ForkNotices.fromProperty().say("jk-quarkus-augment", "not shipped, missing from jk-lock.toml: a:b:1");
        try (var listing = Files.list(dir)) {
            assertThat(listing).isEmpty();
        }
    }
}
