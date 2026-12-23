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
        List<String> warnings = new ArrayList<>();
        ResolveObserver warned = new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}

            @Override
            public void onWarning(String line) {
                warnings.add(line);
            }
        };

        clean();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
        try {
            Lockfile offline = orchestrator(dir, Platform.ALL)
                    .withHeldRows(online)
                    .lockConservative(project, online, List.of(), true, warned);
            assertThat(offline.artifacts()).isEqualTo(online.artifacts());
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
                            .lockConservative(project, online, List.of(), true, warned))
                    .hasMessageContaining("org.demo:tcnative:" + v)
                    .hasMessageContaining("offline");
        } finally {
            SessionContext.reset();
        }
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
                    .lockConservative(project, first, List.of(), true, NOOP);
            assertThat(row(offline, "org.demo:tcnative:jar:" + c).checksum()).isEqualTo("sha256:" + sha256(jar(c)));
        } finally {
            SessionContext.reset();
        }
        clean();
        Lockfile online = orchestrator(dir, Platform.ALL)
                .withHeldRows(first)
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
    void a_platform_the_expression_has_no_word_for_is_noted(@TempDir Path dir) throws Exception {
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
        assertThat(notes).singleElement().satisfies(note -> assertThat(note)
                .startsWith(
                        "org.demo:tcnative " + v + " depends on org.demo:tcnative with classifier `${javafx.platform}`")
                .contains("names no artifact for windows-arm64"));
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
                .pom("org.demo", "tcnative", v, pom(v, classifier));
    }

    private static String pom(String v, String classifier) {
        return """
                <project>
                  <groupId>org.demo</groupId>
                  <artifactId>tcnative</artifactId>
                  <version>%s</version>
                  <dependencies>
                    <dependency>
                      <groupId>org.demo</groupId>
                      <artifactId>tcnative</artifactId>
                      <version>%s</version>
                      <classifier>%s</classifier>
                    </dependency>
                  </dependencies>
                </project>
                """.formatted(v, v, classifier);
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
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(Map.of(Scope.MAIN, List.of(new Dependency(ga, VersionSelector.parse(selector)))));
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }
}
