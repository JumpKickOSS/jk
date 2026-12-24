// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.resolver.LockOrchestrator;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A frozen lock that does not cover its manifest is named at plan time: the artifact a row
 * depends on that has no row, or the closure a plugin resolves for the lock that has none.
 */
class FrozenCoverageTest {

    private static final Platform LINUX = Platform.parse("linux-amd64");

    private static final Lockfile.Artifact APP = LockRows.jar(
            "g:app",
            "1.0",
            "0addec670fedcd3f113c5c8091d783280d23f75e3acb841b61a9cdb079376a08",
            Scope.MAIN,
            "g:lib:jar:@2.0");

    private static final Lockfile.Artifact LIB = LockRows.jar(
            "g:lib", "2.0", "deeac157c8de6822878d85d0c7bc8467a19cc8484d37788f7804f039dde280b1", Scope.MAIN);

    @Test
    void a_lock_whose_rows_close_over_their_deps_covers() {
        assertThat(FrozenCoverage.missingRow(LockRows.lock(APP, LIB), Set.of())).isNull();
    }

    @Test
    void a_dep_without_a_row_is_named_with_the_row_that_needs_it() {
        Lockfile lock = LockRows.lock(APP);
        assertThat(what(FrozenCoverage.missingRow(lock, Set.of())))
                .isEqualTo("it has no row for g:lib, which g:app 1.0 depends on");
        assertThat(FrozenCoverage.refusal("app", FrozenCoverage.missingRow(lock, Set.of())))
                .isEqualTo("jk-lock.toml does not cover app's jk.toml: it has no row for g:lib, which g:app 1.0"
                        + " depends on; run `jk lock` to complete it");
    }

    private static final List<String> TWO = List.of("darwin-arm64", "linux-amd64");

    /** {@code g:fx}'s jar and one per platform, made for {@link #TWO}. */
    private static Lockfile perPlatform(Lockfile.Unpublished... gaps) {
        return LockRows.lock(
                        platformJar("g:fx:jar:", List.of(), "g:fx:jar:linux@1.0", "g:fx:jar:mac@1.0"),
                        platformJar("g:fx:jar:linux", List.of("linux-amd64")),
                        platformJar("g:fx:jar:mac", List.of("darwin-arm64")))
                .withPlatforms(TWO, List.of(gaps));
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                // host, the refusal or none
                "linux-amd64 |",
                "darwin-arm64 |",
                "windows-amd64 | it was made for darwin-arm64, linux-amd64, not for windows-amd64, and g:fx is published"
                        + " per platform; add windows-amd64 to [java.resolve] lock-platforms and run `jk lock`",
            })
    void a_platform_the_lock_was_not_made_for_is_refused_once_something_is_per_platform(String host, String refusal) {
        Platform platform = Platform.parse(host);
        assertThat(refused(perPlatform(), platform))
                .isEqualTo(refusal == null ? null : "jk-lock.toml does not cover app's jk.toml: " + refusal);
        assertThat(refused(LockRows.lock(APP, LIB).withPlatforms(TWO, List.of()), platform))
                .as("every platform takes the same rows")
                .isNull();
    }

    @Test
    void a_host_no_lock_covers_is_refused_once_something_is_per_platform() {
        assertThat(refused(perPlatform(), null))
                .contains("this host is no platform a lock covers (linux-amd64, linux-arm64, darwin-amd64,")
                .doesNotContain("jk lock`");
        assertThat(refused(LockRows.lock(APP, LIB), null)).isNull();
    }

    /**
     * An artifact the lock says nobody published for a platform refuses the builds there and no other,
     * whatever else of the module has a row; its two ways out are said, as neither is sure to be one.
     */
    @Test
    void a_gap_the_lock_records_refuses_its_platforms_builds() {
        Lockfile lock = perPlatform(new Lockfile.Unpublished(
                "g:fx:jar:linux-fedora", "1.0", List.of("linux-amd64"), List.of("g:app:jar:")));
        assertThat(refused(lock, Platform.parse("darwin-arm64"))).isNull();
        assertThat(refused(lock, LINUX))
                .isEqualTo(
                        "jk-lock.toml does not cover app's jk.toml: no repository published g:fx 1.0 (linux-fedora) for"
                                + " linux-amd64 when the lock was written, which g:app depends on there; an online `jk lock` takes"
                                + " it if one does now; where nothing needs it, leave it out on every platform with"
                                + " `exclude = [\"g:fx\"]` on the dependency that brings it");

        Lockfile alone = LockRows.lock(APP, LIB)
                .withPlatforms(
                        List.of("linux-amd64"),
                        List.of(new Lockfile.Unpublished(
                                "org.openjfx:javafx-base:jar:${javafx.platform}",
                                "21",
                                List.of("linux-amd64"),
                                List.of())));
        assertThat(refused(alone, LINUX))
                .as("the one per-platform artifact, which no covered platform has")
                .contains("no repository published org.openjfx:javafx-base 21 (${javafx.platform}) for linux-amd64");
        assertThat(refused(alone, Platform.parse("darwin-arm64"))).contains("not for darwin-arm64");
    }

    /** The refusal of a build on {@code host} over {@code lock}, or null. */
    private static @Nullable String refused(Lockfile lock, @Nullable Platform host) {
        FrozenCoverage.Gap gap = FrozenCoverage.unpublished(lock, host);
        if (gap == null) gap = FrozenCoverage.otherPlatforms(lock, host);
        if (gap == null) gap = FrozenCoverage.missingRow(lock, Set.of());
        return gap == null ? null : FrozenCoverage.refusal("app", gap);
    }

    /** The refusal says what the solve warned of this machine's artifact, and nothing of another's. */
    @Test
    void a_refusal_repeats_the_warning_of_the_same_artifact() {
        FrozenCoverage.Gap gap = FrozenCoverage.Gap.of(
                "no repository published g:lib 1.0 (linux-x86_64) for linux-amd64 when the lock was written");
        String same = LockOrchestrator.NO_ROW
                + "g:lib 1.0 (linux-x86_64) for linux-amd64, this machine's platform: no repository publishes it";

        assertThat(FrozenCoverage.repeats(same, gap)).isTrue();
        assertThat(FrozenCoverage.repeats(same.replace("g:lib", "g:other"), gap))
                .isFalse();
        assertThat(FrozenCoverage.repeats("a tool passed over a release", gap)).isFalse();
    }

    private static @Nullable String what(FrozenCoverage.@Nullable Gap gap) {
        return gap == null ? null : gap.what();
    }

    private static Lockfile.Artifact platformJar(String name, List<String> platforms, String... deps) {
        return new Lockfile.Artifact(
                        name,
                        "1.0",
                        LockRows.CENTRAL,
                        "sha256:0addec670fedcd3f113c5c8091d783280d23f75e3acb841b61a9cdb079376a08",
                        null,
                        List.of(deps))
                .withPlatforms(platforms);
    }

    /** A workspace member serves its own coordinate: the lock holds no row for it. */
    @Test
    void a_dep_a_sibling_serves_needs_no_row() {
        assertThat(FrozenCoverage.missingRow(LockRows.lock(APP), Set.of("g:lib")))
                .isNull();
    }

    @Test
    void a_plugin_closure_without_its_row_is_named(@TempDir Path dir) {
        var quarkus = JkBuildParser.parse("""
                name = "n"
                version = "1"

                [java]
                group = "g"

                [java.quarkus]
                version = "3.40.1"
                """);
        List<PluginContributions.LockClosureDep> closures = PluginContributions.lockClosures(quarkus, dir);
        assertThat(what(FrozenCoverage.missingClosure(LockRows.lock(APP, LIB), closures)))
                .isEqualTo("it has no quarkus/deployment entries (the closure the quarkus plugin resolves for the"
                        + " lock)");
        assertThat(FrozenCoverage.missingClosure(LockRows.lock(APP, LIB), List.of()))
                .isNull();
    }
}
