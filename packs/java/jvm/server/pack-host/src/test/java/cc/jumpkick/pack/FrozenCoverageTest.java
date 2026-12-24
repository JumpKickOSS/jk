// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.nio.file.Path;
import java.util.ArrayList;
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
        assertThat(FrozenCoverage.missingRow(LockRows.lock(APP, LIB), Set.of(), LINUX))
                .isNull();
    }

    @Test
    void a_dep_without_a_row_is_named_with_the_row_that_needs_it() {
        Lockfile lock = LockRows.lock(APP);
        assertThat(what(FrozenCoverage.missingRow(lock, Set.of(), LINUX)))
                .isEqualTo("it has no row for g:lib, which g:app 1.0 depends on");
        assertThat(FrozenCoverage.refusal("app", FrozenCoverage.missingRow(lock, Set.of(), LINUX)))
                .isEqualTo("jk-lock.toml does not cover app's jk.toml: it has no row for g:lib, which g:app 1.0"
                        + " depends on; run `jk lock` to complete it");
    }

    /** {@code g:fx}'s jar, depending on its platform jars, and one row per {@code platforms} entry. */
    private static Lockfile platformLock(String... platforms) {
        List<Lockfile.Artifact> rows = new ArrayList<>();
        List<String> deps = new ArrayList<>();
        for (String p : platforms) {
            deps.add("g:fx:jar:" + p + "@1.0");
            rows.add(new Lockfile.Artifact(
                            "g:fx:jar:" + p,
                            "1.0",
                            LockRows.CENTRAL,
                            "sha256:0addec670fedcd3f113c5c8091d783280d23f75e3acb841b61a9cdb079376a08",
                            null,
                            List.of())
                    .withPlatforms(List.of(p)));
        }
        rows.add(LockRows.jar(
                "g:fx",
                "1.0",
                "deeac157c8de6822878d85d0c7bc8467a19cc8484d37788f7804f039dde280b1",
                Scope.MAIN,
                deps.toArray(String[]::new)));
        return new Lockfile(rows);
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                // locked for, host, the gap or none
                "linux-amd64 darwin-arm64 | darwin-arm64 |",
                "linux-amd64 darwin-arm64 | linux-amd64 |",
                "linux-amd64 | darwin-arm64 | it holds no darwin-arm64 artifact of g:fx, which g:fx 1.0 depends on per"
                        + " platform (it holds linux-amd64's; [java.resolve] lock-platforms names the platforms a"
                        + " lock covers)",
                "linux-amd64 linux-arm64 | windows-arm64 | it holds no windows-arm64 artifact of g:fx, which g:fx 1.0"
                        + " depends on per platform (it holds linux-amd64, linux-arm64's; [java.resolve]"
                        + " lock-platforms names the platforms a lock covers)",
            })
    void a_frozen_build_needs_its_platforms_row(String locked, String host, String gap) {
        Lockfile lock = platformLock(locked.split(" "));
        assertThat(what(FrozenCoverage.missingPlatform(lock, Platform.parse(host))))
                .isEqualTo(gap);
    }

    @Test
    void a_lock_without_platform_rows_covers_every_host() {
        Lockfile lock = LockRows.lock(APP, LIB);
        assertThat(FrozenCoverage.missingPlatform(lock, Platform.parse("windows-arm64")))
                .isNull();
        assertThat(FrozenCoverage.missingPlatform(lock, null)).isNull();
    }

    @Test
    void a_host_no_lock_covers_is_refused_once_a_row_is_per_platform() {
        assertThat(what(FrozenCoverage.missingPlatform(platformLock("linux-amd64"), null)))
                .startsWith("this host is no platform a lock covers (linux-amd64, linux-arm64, darwin-amd64,");
    }

    /**
     * A platform's jar that depends on another module's jar for that platform, which no repository
     * publishes, is no gap elsewhere and refuses a build there, naming it. A row two platforms share
     * lacks only the one of them its edges have no row for.
     */
    @Test
    void a_platforms_edge_without_a_row_is_that_platforms_gap() {
        Lockfile.Artifact mac = platformJar(
                "g:fx:jar:mac",
                List.of("darwin-amd64", "darwin-arm64"),
                "g:ssl:jar:osx-x86_64@1.0",
                "g:ssl:jar:osx-aarch_64@1.0");
        Lockfile.Artifact win = platformJar("g:fx:jar:win", List.of("windows-amd64"), "g:ssl:jar:windows-x86_64@1.0");
        Lockfile.Artifact ssl = platformJar("g:ssl:jar:osx-x86_64", List.of("darwin-amd64"));
        Lockfile lock = new Lockfile(List.of(mac, win, ssl));

        for (String covered : List.of("linux-amd64", "darwin-amd64")) {
            assertThat(FrozenCoverage.missingRow(lock, Set.of(), Platform.parse(covered)))
                    .isNull();
            assertThat(FrozenCoverage.missingPlatform(lock, Platform.parse(covered)))
                    .isNull();
        }
        assertThat(what(FrozenCoverage.missingRow(lock, Set.of(), Platform.parse("windows-amd64"))))
                .isEqualTo("it holds no windows-amd64 artifact of g:ssl (g:ssl:jar:windows-x86_64), which"
                        + " g:fx:jar:win 1.0 depends on there");
        Platform arm = Platform.parse("darwin-arm64");
        assertThat(FrozenCoverage.missingRow(lock, Set.of(), arm)).isNull();
        assertThat(what(FrozenCoverage.missingPlatform(lock, arm)))
                .startsWith("it holds no darwin-arm64 artifact of g:ssl");
    }

    /**
     * One platform's jar needs every artifact it names: another family's jar of the module being there
     * excuses none. An ordinary row, every platform's, has no such excuse either.
     */
    @Test
    void one_platforms_row_needs_each_of_the_artifacts_it_names() {
        String plain = "g:ssl:jar:windows-x86_64";
        Lockfile.Artifact ssl = platformJar(plain, List.of("windows-amd64"));
        Lockfile.Artifact win =
                platformJar("g:fx:jar:win", List.of("windows-amd64"), plain + "@1.0", plain + "-fedora@1.0");
        Platform windows = Platform.parse("windows-amd64");
        assertThat(refused(new Lockfile(List.of(win, ssl)), windows))
                .contains("it holds no windows-amd64 artifact of g:ssl (g:ssl:jar:windows-x86_64-fedora), which"
                        + " g:fx:jar:win 1.0 depends on there");
        assertThat(refused(new Lockfile(List.of(win, ssl)), LINUX)).isNull();

        Lockfile.Artifact every = platformJar("g:fx:jar:", List.of(), plain + "@1.0", plain + "-fedora@1.0");
        assertThat(refused(new Lockfile(List.of(every, ssl)), windows))
                .contains("it has no row for g:ssl, which g:fx 1.0 depends on; run `jk lock`");
        assertThat(refused(new Lockfile(List.of(platformJar("g:fx:jar:", List.of(), plain + "@1.0"), ssl)), windows))
                .isNull();
    }

    /**
     * A lock that holds other rows of this platform was made for it: an artifact it lacks is one no
     * repository published, which locking again does not change. Where nothing shows that, {@code jk
     * lock} is the way out.
     */
    @Test
    void a_gap_locking_again_does_not_close_names_the_exclusion() {
        String excluded = "no repository published it for windows-amd64 when the lock was written, so `jk lock` adds it"
                + " only once one does; where nothing needs it, leave it out on every platform with"
                + " `exclude = [\"g:ssl\"]` on the dependency that brings it";
        Platform windows = Platform.parse("windows-amd64");
        Lockfile.Artifact win = platformJar("g:fx:jar:win", List.of("windows-amd64"), "g:ssl:jar:windows-x86_64@1.0");
        assertThat(refused(new Lockfile(List.of(win)), windows))
                .isEqualTo("jk-lock.toml does not cover app's jk.toml: it holds no windows-amd64 artifact of g:ssl"
                        + " (g:ssl:jar:windows-x86_64), which g:fx:jar:win 1.0 depends on there; " + excluded);

        Lockfile.Artifact mac = platformJar("g:ssl:jar:osx-x86_64", List.of("darwin-amd64"));
        Lockfile.Artifact ssl = platformJar("g:ssl:jar:", List.of(), "g:ssl:jar:osx-x86_64@1.0");
        Lockfile.Artifact other = platformJar("g:fx:jar:win", List.of("windows-amd64"));
        assertThat(refused(new Lockfile(List.of(ssl, mac, other)), windows))
                .isEqualTo("jk-lock.toml does not cover app's jk.toml: it holds no windows-amd64 artifact of g:ssl,"
                        + " which g:ssl 1.0 depends on per platform (it holds darwin-amd64's); " + excluded);
        assertThat(refused(new Lockfile(List.of(ssl, mac)), windows))
                .contains("lock-platforms")
                .endsWith("; run `jk lock` to complete it");
    }

    private static @Nullable String what(FrozenCoverage.@Nullable Gap gap) {
        return gap == null ? null : gap.what();
    }

    /** The refusal of a build on {@code host} over {@code lock}'s rows, or null. */
    private static @Nullable String refused(Lockfile lock, Platform host) {
        FrozenCoverage.Gap gap = FrozenCoverage.missingRow(lock, Set.of(), host);
        if (gap == null) gap = FrozenCoverage.missingPlatform(lock, host);
        return gap == null ? null : FrozenCoverage.refusal("app", gap);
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
        assertThat(FrozenCoverage.missingRow(LockRows.lock(APP), Set.of("g:lib"), LINUX))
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
