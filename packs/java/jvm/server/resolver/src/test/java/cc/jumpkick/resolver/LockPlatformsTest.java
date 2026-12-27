// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static cc.jumpkick.resolver.ResolveObserver.NOOP;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Platform;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A lock holds every covered platform's artifact of an edge whose classifier a POM spells with a
 * platform property ({@code ${os.detected.classifier}}, {@code ${javafx.platform}}), each row marked
 * with the platforms that take it, so a lock made on one host builds frozen on another. Another
 * platform's row pins the digest its repository publishes, never downloading the artifact when
 * there is one; a project with no such edge asks for nothing more than before.
 */
class LockPlatformsTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    /** os-maven-plugin's classifier per platform word. */
    private static final Map<String, String> DETECTED = new LinkedHashMap<>();

    static {
        DETECTED.put("linux-amd64", "linux-x86_64");
        DETECTED.put("linux-arm64", "linux-aarch_64");
        DETECTED.put("darwin-amd64", "osx-x86_64");
        DETECTED.put("darwin-arm64", "osx-aarch_64");
        DETECTED.put("windows-amd64", "windows-x86_64");
        DETECTED.put("windows-arm64", "windows-aarch_64");
    }

    private final String host = Objects.requireNonNull(Platform.host()).word();
    private final List<String> notes = new ArrayList<>();
    private final List<String> warnings = new ArrayList<>();

    /** Keeps the warnings of a lock. */
    private final ResolveObserver warned = new ResolveObserver() {
        @Override
        public void onTotal(int total) {}

        @Override
        public void onPackage(String module, String version) {}

        @Override
        public void onWarning(String line) {
            warnings.add(line);
        }
    };

    @BeforeEach
    void clean() {
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
        EffectivePomBuilder.clearProcessCache();
    }

    @Test
    void every_platforms_artifact_is_a_row_marked_with_its_platform(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.values().forEach(c -> stub.bytes(jarPath(v, c), jar(c)));

        Lockfile lock = lock(dir, v, Platform.ALL);

        Lockfile.Artifact parent = row(lock, "org.demo:tcnative:jar:");
        assertThat(parent.platforms())
                .as("the declared jar is every platform's")
                .isEmpty();
        DETECTED.forEach((platform, classifier) -> {
            Lockfile.Artifact r = row(lock, "org.demo:tcnative:jar:" + classifier);
            assertThat(r.platforms()).containsExactly(platform);
            assertThat(r.deps())
                    .as("no edge onto another platform's jar, which no build takes beside it")
                    .containsExactly("org.demo:tcnative:jar:" + classifier + "@" + v);
            assertThat(r.checksum()).isEqualTo("sha256:" + sha256(jar(classifier)));
            assertThat(parent.deps()).contains("org.demo:tcnative:jar:" + classifier + "@" + v);
        });
        assertThat(notes).isEmpty();
    }

    @Test
    void another_platforms_row_pins_the_published_digest_without_its_artifact(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.values()
                .forEach(c -> stub.bytes(jarPath(v, c), jar(c)).text(jarPath(v, c) + ".sha256", sha256(jar(c))));

        Lockfile lock = lock(dir, v, Platform.ALL);

        DETECTED.forEach((platform, classifier) -> assertThat(
                        row(lock, "org.demo:tcnative:jar:" + classifier).checksum())
                .isEqualTo("sha256:" + sha256(jar(classifier))));
        for (var e : DETECTED.entrySet()) {
            long fetched = http.requestsFor(jarPath(v, e.getValue()));
            if (e.getKey().equals(host)) {
                assertThat(fetched).as("this host's jar is downloaded").isEqualTo(1);
            } else {
                assertThat(fetched)
                        .as("%s's jar is digested from its .sha256", e.getKey())
                        .isZero();
            }
        }
    }

    /**
     * Offline, another platform's row keeps the digest the replaced lock holds: its jar was never
     * downloaded, and nobody can say its digest again. Without that row the lock fails, naming it.
     */
    @Test
    void offline_another_platforms_row_keeps_the_digest_the_lock_holds(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.values()
                .forEach(c -> stub.bytes(jarPath(v, c), jar(c)).text(jarPath(v, c) + ".sha256", sha256(jar(c))));
        Lockfile online = lock(dir, v, Platform.ALL);

        clean();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
        try {
            Lockfile offline = orchestrator(dir, Platform.ALL)
                    .withHeldRows(online)
                    .withReplaced(online)
                    .lockConservative(project("org.demo:tcnative", "=" + v), online, List.of(), true, NOOP);
            assertThat(offline.artifacts()).isEqualTo(online.artifacts());

            clean();
            assertThatThrownBy(() -> orchestrator(dir, Platform.ALL)
                            .lockConservative(project("org.demo:tcnative", "=" + v), online, List.of(), true, NOOP))
                    .hasMessageContaining("org.demo:tcnative:" + v)
                    .hasMessageContaining("offline");
        } finally {
            SessionContext.reset();
        }
    }

    /**
     * Offline, a platform the replaced lock left out while it covers others is left out again, and
     * said; at a version that lock does not hold, nothing is known of any platform and the lock fails.
     */
    @Test
    void offline_a_platform_the_lock_held_no_row_for_is_left_out_again(@TempDir Path dir) throws Exception {
        String missing = host.equals("windows-arm64") ? "darwin-amd64" : "windows-arm64";
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.forEach((platform, c) -> {
            if (platform.equals(missing)) return;
            stub.bytes(jarPath(v, c), jar(c)).text(jarPath(v, c) + ".sha256", sha256(jar(c)));
        });
        Lockfile online = lock(dir, v, Platform.ALL);
        JkBuild project = project("org.demo:tcnative", "=" + v);

        clean();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
        try {
            Lockfile offline = orchestrator(dir, Platform.ALL)
                    .withHeldRows(online)
                    .withReplaced(online)
                    .lockConservative(project, online, List.of(), true, warned);
            assertThat(offline).isEqualTo(online);
            assertThat(offline.unpublished())
                    .extracting(Lockfile.Unpublished::platforms)
                    .containsExactly(List.of(missing));
            assertThat(warnings)
                    .singleElement()
                    .asString()
                    .contains("no row of org.demo:tcnative " + v + " for " + missing + ":", "online `jk lock`");

            clean();
            Lockfile another = new Lockfile(online.artifacts().stream()
                    .map(r -> r.platforms().isEmpty() ? r : atVersion(r, "0.1"))
                    .toList());
            assertThatThrownBy(() -> orchestrator(dir, Platform.ALL)
                            .withHeldRows(another)
                            .withReplaced(another)
                            .lockConservative(project, online, List.of(), true, warned))
                    .hasMessageContaining("org.demo:tcnative:" + v)
                    .hasMessageContaining("offline");
        } finally {
            SessionContext.reset();
        }
    }

    /**
     * Two expressions name one module's platform jars: what the lock holds of the one says nothing of
     * the other, and a platform one of them has no jar for does not fail a relock offline.
     */
    @Test
    void offline_a_classifier_family_is_judged_by_its_own_rows(@TempDir Path dir) throws Exception {
        String missing = host.equals("windows-arm64") ? "darwin-amd64" : "windows-arm64";
        String v = MavenStub.freshVersion();
        // fed -> tcnative's fedora jars, whose POM names the plain ones.
        MavenStub stub = tcnative(v, "${os.detected.classifier}")
                .metadata("org.demo", "fed", v)
                .pom("org.demo", "fed", v, pom("tcnative", v, "fed", List.of("${os.detected.classifier}-fedora")))
                .jar("org.demo", "fed", v);
        DETECTED.forEach((platform, c) -> {
            for (String each : List.of(c, c + "-fedora")) {
                if (platform.equals(missing) && each.endsWith("-fedora")) continue;
                stub.bytes(jarPath(v, each), jar(each)).text(jarPath(v, each) + ".sha256", sha256(jar(each)));
            }
        });
        JkBuild project = project("org.demo:fed", "=" + v);
        Lockfile online = orchestrator(dir, Platform.ALL).lock(project);

        clean();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
        try {
            Lockfile offline = orchestrator(dir, Platform.ALL)
                    .withHeldRows(online)
                    .withReplaced(online)
                    .lockConservative(project, online, List.of(), true, warned);
            assertThat(offline).isEqualTo(online);
            assertThat(warnings).singleElement().asString().contains(" for " + missing + ":");

            // The lock before knew the plain family alone: of the other nothing is known.
            clean();
            Lockfile plain = new Lockfile(online.artifacts().stream()
                    .filter(r -> !r.name().endsWith("-fedora"))
                    .toList());
            assertThatThrownBy(() -> orchestrator(dir, Platform.ALL)
                            .withHeldRows(plain)
                            .withReplaced(plain)
                            .lockConservative(project, online, List.of(), true, warned))
                    .hasMessageContaining("-fedora")
                    .hasMessageContaining("offline");
        } finally {
            SessionContext.reset();
        }
    }

    /** A snapshot redeployed without one platform's jar loses the row the lock held: said, not only logged. */
    @Test
    void a_row_the_lock_held_that_no_repository_publishes_any_more_is_said(@TempDir Path dir) throws Exception {
        String gone = host.equals("darwin-arm64") ? "linux-amd64" : "darwin-arm64";
        String never = host.equals("windows-arm64") ? "darwin-amd64" : "windows-arm64";
        String v = MavenStub.freshVersion() + "-SNAPSHOT";
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.forEach((platform, c) -> {
            if (!platform.equals(never)) stub.bytes(jarPath(v, c), jar(c));
        });
        Lockfile first = lock(dir, v, Platform.ALL);
        String c = Objects.requireNonNull(DETECTED.get(gone));
        http.served().remove(jarPath(v, c));

        clean();
        Lockfile second = orchestrator(dir.resolve("another-machine"), Platform.ALL)
                .withHeldRows(first)
                .withReplaced(first)
                .lockConservative(project("org.demo:tcnative", "=" + v), first, List.of(), true, warned);

        assertThat(second.artifacts()).noneMatch(r -> r.name().equals("org.demo:tcnative:jar:" + c));
        assertThat(warnings)
                .as("%s never had a row to lose", never)
                .singleElement()
                .asString()
                .contains("no row of org.demo:tcnative " + v + " for " + gone + ":", "no repository publishes");
    }

    /**
     * What a platform's build lacks is recorded with the row that needs it there, and no row keeps an
     * edge onto it: of two platforms that share a jar, only the one whose artifact is missing.
     */
    @Test
    void an_unpublished_artifact_is_recorded_for_the_platforms_that_need_it(@TempDir Path dir) throws Exception {
        String missing = host.equals("darwin-arm64") ? "linux-arm64" : "darwin-arm64";
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}")
                .metadata("org.demo", "ssl", v)
                .pom("org.demo", "ssl", v, pom("none", v, "ssl", List.of()))
                .metadata("org.demo", "app", v)
                .jar("org.demo", "app", v);
        // app -> tcnative's jar per operating system, both architectures' alike -> ssl's per platform.
        stub.pom("org.demo", "tcnative", v, pom("ssl", v, "tcnative", List.of("${os.detected.classifier}")));
        stub.pom("org.demo", "app", v, pom("tcnative", v, "app", List.of("${os.detected.name}")));
        for (String os : List.of("linux", "osx", "windows")) stub.bytes(jarPath(v, os), jar(os));
        DETECTED.forEach((platform, c) -> {
            if (platform.equals(missing)) return;
            stub.bytes(MavenStub.path("org.demo", "ssl", v, "-" + c + ".jar"), jar("ssl" + c));
        });

        Lockfile lock = orchestrator(dir, Platform.ALL).lock(project("org.demo:app", "=" + v), List.of(), true, warned);

        String os = missing.startsWith("darwin") ? "osx" : "linux";
        assertThat(lock.unpublished())
                .containsExactly(new Lockfile.Unpublished(
                        "org.demo:ssl:jar:" + DETECTED.get(missing),
                        v,
                        List.of(missing),
                        List.of("org.demo:tcnative:jar:" + os)));
        assertThat(row(lock, "org.demo:tcnative:jar:" + os).platforms()).hasSize(2);
        assertThat(lock.artifacts())
                .allSatisfy(r ->
                        assertThat(r.deps()).noneMatch(d -> d.contains(Objects.requireNonNull(DETECTED.get(missing)))));
        assertThat(warnings).as("no build on this machine lacks it").isEmpty();
    }

    /** An artifact only another platform's rows lead to is no gap here, published or not. */
    @Test
    void what_no_build_on_a_platform_takes_is_no_gap_of_it(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}")
                .metadata("org.demo", "ssl", v)
                .jar("org.demo", "ssl", v)
                .metadata("org.demo", "app", v)
                .jar("org.demo", "app", v)
                .metadata("org.demo", "win", v)
                .pom("org.demo", "win", v, pom("ssl", v, "win", List.of("")));
        // app -> win's jar per platform, published for Windows alone -> ssl, every platform's -> tcnative's.
        stub.pom("org.demo", "app", v, pom("win", v, "app", List.of("${os.detected.classifier}")));
        stub.pom("org.demo", "ssl", v, pom("tcnative", v, "ssl", List.of("${os.detected.classifier}")));
        stub.pom("org.demo", "tcnative", v, pom("none", v, "tcnative", List.of()));
        stub.bytes(MavenStub.path("org.demo", "win", v, "-windows-x86_64.jar"), jar("win"));

        Lockfile lock = orchestrator(dir, Platform.ALL).lock(project("org.demo:app", "=" + v), List.of(), true, warned);

        assertThat(lock.unpublished().stream()
                        .filter(u -> u.name().startsWith("org.demo:tcnative:"))
                        .toList())
                .containsExactly(new Lockfile.Unpublished(
                        "org.demo:tcnative:jar:windows-x86_64",
                        v,
                        List.of("windows-amd64"),
                        List.of("org.demo:ssl:jar:")));
        assertThat(lock.unpublished()).hasSize(6);
    }

    /**
     * Offline, a platform the replaced lock was not made for is as unknown as a new dependency: the
     * lock fails naming its artifact, whatever other platforms it holds.
     */
    @Test
    void offline_a_platform_the_lock_was_not_made_for_fails(@TempDir Path dir) throws Exception {
        String added = host.equals("darwin-arm64") ? "linux-amd64" : "darwin-arm64";
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        stub.bytes(jarPath(v, Objects.requireNonNull(DETECTED.get(host))), jar("ours"));
        JkBuild project = project("org.demo:tcnative", "=" + v);
        Lockfile narrow = orchestrator(dir, List.of(Platform.parse(host))).lock(project);
        assertThat(narrow.platforms()).containsExactly(host);

        clean();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
        try {
            assertThatThrownBy(() -> orchestrator(dir, List.of(Platform.parse(host), Platform.parse(added)))
                            .withHeldRows(narrow)
                            .withReplaced(narrow)
                            .lockConservative(project, narrow, List.of(), true, warned))
                    .hasMessageContaining(DETECTED.get(added))
                    .hasMessageContaining("offline");
        } finally {
            SessionContext.reset();
        }
    }

    /**
     * This machine's own platform without a jar is said when the lock is made: where no other platform
     * the lock covers has one either, its rows show nothing and the build passes without the jar.
     */
    @Test
    void this_machines_own_artifact_that_nobody_publishes_is_said(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.forEach((platform, c) -> {
            if (!platform.equals(host)) stub.bytes(jarPath(v, c), jar(c));
        });
        JkBuild project = project("org.demo:tcnative", "=" + v);
        for (List<Platform> platforms : List.of(List.of(Platform.parse(host)), Platform.ALL)) {
            warnings.clear();
            clean();
            Lockfile lock = orchestrator(dir, platforms).lock(project, List.of(), true, warned);

            assertThat(lock.artifacts()).noneMatch(r -> r.platforms().contains(host));
            assertThat(lock.unpublished())
                    .extracting(Lockfile.Unpublished::platforms)
                    .containsExactly(List.of(host));
            assertThat(warnings)
                    .singleElement()
                    .asString()
                    .contains(
                            "no row of org.demo:tcnative " + v + " (" + DETECTED.get(host) + ") for " + host + ",",
                            "no repository publishes",
                            "on every platform with `exclude = [\"org.demo:tcnative\"]`");
        }

        String other = host.equals("darwin-arm64") ? "linux-amd64" : "darwin-arm64";
        http.served().remove(jarPath(v, Objects.requireNonNull(DETECTED.get(other))));
        stub.bytes(jarPath(v, Objects.requireNonNull(DETECTED.get(host))), jar("ours"));
        warnings.clear();
        clean();
        orchestrator(dir.resolve("elsewhere"), Platform.ALL).lock(project, List.of(), true, warned);
        assertThat(warnings).as("another platform's is that platform's").isEmpty();
    }

    private static Lockfile.Artifact atVersion(Lockfile.Artifact r, String version) {
        return new Lockfile.Artifact(
                        r.name(),
                        version,
                        r.source(),
                        r.checksum(),
                        r.path(),
                        r.scopes(),
                        r.deps(),
                        r.pinnedBy(),
                        r.excludedBy())
                .withPlatforms(r.platforms());
    }

    /** A redeployed snapshot has other bytes at its version: its digest is read again, except offline. */
    @Test
    void another_platforms_snapshot_row_follows_a_redeploy_online(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion() + "-SNAPSHOT";
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.values()
                .forEach(c -> stub.bytes(jarPath(v, c), jar(c)).text(jarPath(v, c) + ".sha256", sha256(jar(c))));
        Lockfile first = lock(dir, v, Platform.ALL);
        JkBuild project = project("org.demo:tcnative", "=" + v);
        String other = host.equals("darwin-arm64") ? "linux-amd64" : "darwin-arm64";
        String c = Objects.requireNonNull(DETECTED.get(other));
        stub.text(jarPath(v, c) + ".sha256", sha256(jar("redeployed")));

        clean();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
        try {
            Lockfile offline = orchestrator(dir, Platform.ALL)
                    .withHeldRows(first)
                    .withReplaced(first)
                    .lockConservative(project, first, List.of(), true, NOOP);
            assertThat(row(offline, "org.demo:tcnative:jar:" + c).checksum()).isEqualTo("sha256:" + sha256(jar(c)));
        } finally {
            SessionContext.reset();
        }
        clean();
        Lockfile online = orchestrator(dir, Platform.ALL)
                .withHeldRows(first)
                .withReplaced(first)
                .lockConservative(project, first, List.of(), true, NOOP);
        assertThat(row(online, "org.demo:tcnative:jar:" + c).checksum())
                .isEqualTo("sha256:" + sha256(jar("redeployed")));
    }

    @Test
    void a_manifest_that_narrows_the_platforms_locks_theirs_alone(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.values().forEach(c -> stub.bytes(jarPath(v, c), jar(c)));

        Lockfile lock = lock(dir, v, List.of(Platform.parse("linux-amd64"), Platform.parse("darwin-arm64")));

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::name)
                .filteredOn(name -> name.startsWith("org.demo:"))
                .containsExactlyInAnyOrder(
                        "org.demo:tcnative:jar:",
                        "org.demo:tcnative:jar:linux-x86_64",
                        "org.demo:tcnative:jar:osx-aarch_64");
    }

    @Test
    void a_platform_no_repository_publishes_has_no_row_and_no_edge(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        MavenStub stub = tcnative(v, "${os.detected.classifier}");
        DETECTED.forEach((platform, c) -> {
            if (!platform.equals("windows-arm64")) stub.bytes(jarPath(v, c), jar(c));
        });

        Lockfile lock = lock(dir, v, Platform.ALL);

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::name)
                .doesNotContain("org.demo:tcnative:jar:windows-aarch_64");
        assertThat(row(lock, "org.demo:tcnative:jar:").deps())
                .noneMatch(d -> d.contains("windows-aarch_64"))
                .hasSize(5);
    }

    @Test
    void a_platform_the_expression_has_no_word_for_is_recorded(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        Map<String, String> javafx = Map.of(
                "linux-amd64", "linux",
                "linux-arm64", "linux-aarch64",
                "darwin-amd64", "mac",
                "darwin-arm64", "mac-aarch64",
                "windows-amd64", "win");
        MavenStub stub = tcnative(v, "${javafx.platform}");
        javafx.values().forEach(c -> stub.bytes(jarPath(v, c), jar(c)));

        Lockfile lock = lock(dir, v, Platform.ALL);

        javafx.forEach((platform, c) ->
                assertThat(row(lock, "org.demo:tcnative:jar:" + c).platforms()).containsExactly(platform));
        assertThat(lock.unpublished())
                .containsExactly(new Lockfile.Unpublished(
                        "org.demo:tcnative:jar:${javafx.platform}",
                        v,
                        List.of("windows-arm64"),
                        List.of("org.demo:tcnative:jar:")));
        // An exclusion of the dependency leaves nothing to lack.
        Dependency excluding = new Dependency("org.demo:tcnative", VersionSelector.parse("=" + v))
                .withExclusions(List.of("org.demo:tcnative"));
        assertThat(orchestrator(dir, Platform.ALL).lock(project(excluding)).unpublished())
                .isEmpty();
    }

    @Test
    void a_project_without_platform_classifiers_asks_for_nothing_more(@TempDir Path dir) throws Exception {
        String v = MavenStub.freshVersion();
        new MavenStub(http)
                .leaf("org.junit.jupiter", "junit-jupiter", "6.1.0")
                .leaf("org.junit.platform", "junit-platform-launcher", "6.1.0")
                .leaf("org.demo", "tcnative", v);

        Lockfile lock = lock(dir, v, Platform.ALL);

        assertThat(lock.artifacts()).allSatisfy(r -> assertThat(r.platforms()).isEmpty());
        assertThat(lock.unpublished()).isEmpty();
        assertThat(lock.platforms())
                .containsExactlyInAnyOrderElementsOf(
                        Platform.ALL.stream().map(Platform::word).toList());
        String file = "/org/demo/tcnative/" + v + "/tcnative-" + v;
        assertThat(http.requested())
                .filteredOn(p -> p.startsWith("/org/demo/tcnative/" + v + "/"))
                .as("the module's POM and jar and their checksums, nothing of any platform")
                .allMatch(p -> p.startsWith(file + ".pom") || p.startsWith(file + ".jar"));
    }

    private MavenStub tcnative(String v, String classifier) {
        return new MavenStub(http)
                .leaf("org.junit.jupiter", "junit-jupiter", "6.1.0")
                .leaf("org.junit.platform", "junit-platform-launcher", "6.1.0")
                .metadata("org.demo", "tcnative", v)
                .pom("org.demo", "tcnative", v, pom("tcnative", v, "tcnative", List.of(classifier)));
    }

    /** {@code artifact}'s POM, depending on {@code target}'s jar once per classifier. */
    private static String pom(String target, String v, String artifact, List<String> classifiers) {
        StringBuilder deps = new StringBuilder();
        for (String c : classifiers) {
            deps.append("""
                    <dependency><groupId>org.demo</groupId><artifactId>%s</artifactId><version>%s</version>
                      <classifier>%s</classifier></dependency>
                    """.formatted(target, v, c));
        }
        return """
                <project>
                  <groupId>org.demo</groupId><artifactId>%s</artifactId><version>%s</version>
                  <dependencies>%s</dependencies>
                </project>
                """.formatted(artifact, v, deps);
    }

    private static String jarPath(String v, String classifier) {
        return MavenStub.path("org.demo", "tcnative", v, "-" + classifier + ".jar");
    }

    private Lockfile lock(Path dir, String v, List<Platform> platforms) throws Exception {
        ResolveObserver observer = new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}

            @Override
            public void onNote(String line) {
                notes.add(line);
            }
        };
        return orchestrator(dir, platforms).lock(project("org.demo:tcnative", "=" + v), List.of(), true, observer);
    }

    private LockOrchestrator orchestrator(Path dir, List<Platform> platforms) {
        Cas cas = new Cas(dir.resolve("cache"));
        RepoGroup repos = RepoGroup.of(new MavenRepo("maven-stub", http.base(), new Http(), cas));
        return new LockOrchestrator(repos).withLockPlatforms(platforms);
    }

    private static Lockfile.Artifact row(Lockfile lock, String name) {
        return lock.artifacts().stream()
                .filter(a -> a.name().equals(name))
                .findFirst()
                .orElseThrow(() -> new AssertionError("no row " + name + " in " + lock.artifacts()));
    }

    private static byte[] jar(String word) {
        return ("PK" + word).getBytes(StandardCharsets.UTF_8);
    }

    private static String sha256(byte[] bytes) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(bytes));
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }

    private static JkBuild project(String ga, String selector) {
        return project(new Dependency(ga, VersionSelector.parse(selector)));
    }

    private static JkBuild project(Dependency dependency) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(Map.of(Scope.MAIN, List.of(dependency)));
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }
}
