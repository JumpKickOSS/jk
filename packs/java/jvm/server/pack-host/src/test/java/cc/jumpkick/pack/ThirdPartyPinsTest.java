// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptorStore;
import cc.jumpkick.repo.HostClassifiers;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.RepoGroupBuilder;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.UUID;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A third-party plugin pinned by Maven coordinate: its jar fetched at the bytes its declaration
 * pins, the lock's {@code [[plugin]]} row carrying its runtime closure (its POM's jars and the SDK
 * it compiled against) each by digest, and each file loaded only at those bytes. A repository that
 * re-publishes the plugin or a jar of its closure under the same version is refused naming the pin.
 *
 * <p>The repository is a file tree this test publishes, the only one the resolve reads (the test
 * override of the baseline: nothing reaches a network), holding the {@code cc.jumpkick} SDK and the
 * plugin's publisher's {@code com.example}; every coordinate carries a fresh version so the ambient
 * store and the process's fetch memo hold none of it.
 */
@Tag("integration")
class ThirdPartyPinsTest {

    /** The repository and the coordinates one test publishes, each at a version of its own. */
    private record Published(Path repo, String version, String sdk, String pluginSha, String utilSha) {
        Coordinate plugin() {
            return Coordinate.of("com.example", "hello-plugin", version);
        }

        Coordinate util() {
            return Coordinate.of("com.example", "hello-util", version);
        }
    }

    private static Published publish(Path repo) throws Exception {
        String run = UUID.randomUUID().toString().substring(0, 8);
        String version = "1.0-" + run;
        String sdk = "0.0.1-pins-" + run;
        for (String artifact : List.of("jk-plugin-sdk", "jk-host")) {
            String deps = artifact.equals("jk-plugin-sdk") ? dep("cc.jumpkick", "jk-host", sdk) : "";
            put(repo, "cc.jumpkick", artifact, sdk, jar(Map.of("marker.txt", artifact)), deps);
        }
        Path util = put(repo, "com.example", "hello-util", version, jar(Map.of("util.txt", "util")), "");
        Path plugin = put(
                repo,
                "com.example",
                "hello-plugin",
                version,
                jar(Map.of("jk-plugin.toml", manifest(sdk))),
                dep("com.example", "hello-util", version) + dep("cc.jumpkick", "jk-plugin-sdk", sdk));
        return new Published(repo, version, sdk, Hashing.sha256Hex(plugin), Hashing.sha256Hex(util));
    }

    private static String manifest(String sdk) {
        return """
                [plugin]
                id        = "hello"
                table     = "hello"
                version   = "0.1.0"
                sdk       = "%s"
                jk-compat = ">=0.13"

                [code]
                protocol-prefix = "##HELLO:"
                """.formatted(sdk);
    }

    /** A consumer declaring the published plugin by coordinate, pinned at {@code sha}. */
    private static JkBuild consumer(Path project, Published p, String sha) throws Exception {
        Files.createDirectories(project);
        Files.writeString(project.resolve("jk.toml"), """
                name    = "demo"
                version = "0.1.0"

                [java]
                group   = "com.demo"

                [java.m2]
                integration = false

                [java.repositories.jumpkick]
                url    = "%s"
                groups = ["cc.jumpkick", "cc.jumpkick.*"]

                [java.repositories.acme]
                url    = "%s"
                groups = ["com.example"]

                [java.plugins]
                hello = { coordinate = "%s", sha256 = "%s" }
                """.formatted(
                        p.repo().toUri(), p.repo().toUri(), p.plugin().toGav(), sha));
        return JkBuildParser.parse(project.resolve("jk.toml"));
    }

    private static Lockfile empty() {
        return new Lockfile(List.of());
    }

    @Test
    void aCoordinatePinIsFetchedAtItsBytesAndLockedWithItsClosure(@TempDir Path tmp) throws Exception {
        Published p = publish(tmp.resolve("repo"));
        Path project = tmp.resolve("proj");
        JkBuild b = consumer(project, p, p.pluginSha());
        PluginDeclaration d = b.plugins().getFirst();
        RepoGroup repos = RepoGroupBuilder.buildFor(b, p.repo().toUri(), JkStores.storeCas());

        ThirdPartyPlugins.Checked c = ThirdPartyPlugins.check(project, d, () -> repos);
        assertThat(c.problem()).isNull();
        assertThat(c.jar()).isEqualTo(JkStores.storeCas().pathFor(p.pluginSha()));
        assertThat(PluginDescriptorStore.manifestFor(project, d)).isPresent();
        assertThat(ThirdPartyPlugins.trustKey(d)).isEqualTo("sha256:" + p.pluginSha());

        List<String> notes = new ArrayList<>();
        Lockfile lock = ThirdPartyPlugins.pin(empty(), null, x -> false, project, b, repos, notes::add);
        Lockfile.PluginEntry row = ThirdPartyPlugins.row(lock, d);
        assertThat(row).isNotNull();
        assertThat(row.checksum()).isEqualTo("sha256:" + p.pluginSha());
        assertThat(row.source()).as("the repository it came from").contains("file:");
        Map<ClosureJar, String> files = row.closureFiles();
        assertThat(files.keySet())
                .extracting(ClosureJar::toString)
                .containsExactlyInAnyOrder(
                        p.util().toGav(), "cc.jumpkick:jk-plugin-sdk:" + p.sdk(), "cc.jumpkick:jk-host:" + p.sdk());
        assertThat(files).containsEntry(ClosureJar.parse(p.util().toGav()), p.utilSha());
        assertThat(notes).isEmpty();
        assertThat(ThirdPartyPlugins.covers(row, d, project)).isNull();

        // The lock reads back as it was written.
        Lockfile read = LockSection.canonical(lock);
        assertThat(ThirdPartyPlugins.row(read, d)).isEqualTo(row);

        // Loaded from the store at the pinned bytes: the plugin's fork classpath after its jar.
        PluginDescriptor manifest =
                PluginDescriptorStore.manifestFor(project, d).orElseThrow();
        List<Path> closure = ThirdPartyPlugins.closure(d, manifest, read, repos);
        assertThat(closure).hasSize(3).allSatisfy(f -> assertThat(f).isRegularFile());
        Cas cas = JkStores.storeCas();
        assertThat(closure).contains(cas.pathFor(p.utilSha()));

        // A store copy rewritten in place is not loaded: it is fetched again at the pinned bytes.
        Path blob = cas.pathFor(p.utilSha());
        Files.writeString(blob, "tampered");
        assertThat(ThirdPartyPlugins.closure(d, manifest, read, repos)).contains(blob);
        assertThat(Hashing.sha256Hex(blob)).isEqualTo(p.utilSha());
    }

    /** A jar published per platform is locked for each that has one, and a host without one is told so. */
    @Test
    void aPlatformsJarIsLockedForItsPlatform(@TempDir Path tmp) throws Exception {
        Platform host = Objects.requireNonNull(Platform.host());
        Platform other =
                Platform.ALL.stream().filter(o -> !o.equals(host)).findFirst().orElseThrow();
        String own = Objects.requireNonNull(HostClassifiers.properties(host).get("os.detected.classifier"));
        String theirs = Objects.requireNonNull(HostClassifiers.properties(other).get("os.detected.classifier"));
        Published p = publish(tmp.resolve("repo"));
        String v = p.version();
        Path nat = put(p.repo(), "com.example", "hello-native", v, jar(Map.of("n.txt", "plain")), "");
        for (String classifier : List.of(own, theirs)) {
            Files.write(
                    nat.resolveSibling("hello-native-" + v + "-" + classifier + ".jar"),
                    jar(Map.of("n.txt", classifier)));
        }
        put(
                p.repo(),
                "com.example",
                "hello-util",
                v,
                jar(Map.of("util.txt", "util")),
                dep("com.example", "hello-native", v)
                        .replace("</version>", "</version><classifier>${os.detected.classifier}</classifier>"));
        Path project = tmp.resolve("proj");
        JkBuild b = consumer(project, p, p.pluginSha());
        PluginDeclaration d = b.plugins().getFirst();
        RepoGroup repos = RepoGroupBuilder.buildFor(b, p.repo().toUri(), JkStores.storeCas());

        Lockfile lock = ThirdPartyPlugins.pin(empty(), null, x -> false, project, b, repos, n -> {});

        Lockfile.PluginEntry row = Objects.requireNonNull(ThirdPartyPlugins.row(lock, d));
        String ownJar = "com.example:hello-native:" + v + ":" + own + " for " + host.word();
        assertThat(row.closureFiles().keySet())
                .extracting(ClosureJar::toString)
                .filteredOn(j -> j.contains("native"))
                .containsExactlyInAnyOrder(
                        ownJar, "com.example:hello-native:" + v + ":" + theirs + " for " + other.word());
        assertThat(ThirdPartyPlugins.closure(d, null, lock, repos)).hasSize(4);

        Lockfile elsewhere = lock.withPlugins(List.of(new Lockfile.PluginEntry(
                row.coordinate(),
                row.version(),
                row.checksum(),
                row.source(),
                row.closure().stream().filter(l -> !l.startsWith(ownJar)).toList())));
        assertThatThrownBy(() -> ThirdPartyPlugins.closure(d, null, elsewhere, repos))
                .hasMessageContaining("plugin hello runs on com.example:hello-native")
                .hasMessageContaining("none for " + host.word())
                .hasMessageContaining("jk lock");
    }

    /** A repository serving other bytes under a pinned version: refused, naming the pin and the remedy. */
    @Test
    void aRepublishedJarIsRefusedNamingThePin(@TempDir Path tmp) throws Exception {
        Published p = publish(tmp.resolve("repo"));
        Path project = tmp.resolve("proj");

        // The plugin's own jar: the declaration pins other bytes than the repository serves.
        String other = "cd".repeat(32);
        JkBuild swapped = consumer(project, p, other);
        PluginDeclaration d = swapped.plugins().getFirst();
        RepoGroup repos = RepoGroupBuilder.buildFor(swapped, p.repo().toUri(), JkStores.storeCas());
        ThirdPartyPlugins.Checked c = ThirdPartyPlugins.check(project, d, () -> repos);
        assertThat(c.jar()).isNull();
        assertThat(c.problem())
                .contains("plugin hello", p.plugin().toGav(), other, "other bytes", "nothing of it ran", "jk lock");

        // A jar of its closure: the lock pins bytes the repository no longer serves.
        JkBuild b = consumer(project, p, p.pluginSha());
        PluginDeclaration ok = b.plugins().getFirst();
        Coordinate util = p.util();
        String pinned = Hashing.sha256Hex("the bytes once published".getBytes(StandardCharsets.UTF_8));
        Lockfile lock = empty().withPlugins(List.of(new Lockfile.PluginEntry(
                ok.coordinate(),
                ok.version(),
                "sha256:" + p.pluginSha(),
                null,
                List.of(Lockfile.PluginEntry.closureLine(ClosureJar.everywhere(util), pinned)))));
        assertThatThrownBy(() -> ThirdPartyPlugins.closure(ok, null, lock, repos))
                .hasMessageContaining("plugin hello")
                .hasMessageContaining("jk-lock.toml pins " + util.toGav())
                .hasMessageContaining(pinned)
                .hasMessageContaining("other bytes")
                .hasMessageContaining("jk update " + ok.coordinate());
        assertThat(JkStores.storeCas().pathFor(pinned)).doesNotExist();
    }

    /** An SDK jar no repository serves fails the lock, naming it: a closure without it reads as whole. */
    @Test
    void aClosureWithoutItsSdkIsNeverLocked(@TempDir Path tmp) throws Exception {
        for (String artifact : List.of("jk-plugin-sdk", "jk-host")) {
            Path repo = tmp.resolve(artifact).resolve("repo");
            Published p = publish(repo);
            // A POM that names no SDK, as a plugin that compiles against it alone publishes.
            byte[] plugin = jar(Map.of("jk-plugin.toml", manifest(p.sdk())));
            put(
                    repo,
                    "com.example",
                    "hello-plugin",
                    p.version(),
                    plugin,
                    dep("com.example", "hello-util", p.version()));
            Files.delete(
                    repo.resolve("cc/jumpkick/" + artifact + "/" + p.sdk() + "/" + artifact + "-" + p.sdk() + ".jar"));
            Path project = tmp.resolve(artifact).resolve("proj");
            JkBuild b = consumer(project, p, Hashing.sha256Hex(plugin));
            RepoGroup repos = RepoGroupBuilder.buildFor(b, p.repo().toUri(), JkStores.storeCas());

            assertThatThrownBy(() -> ThirdPartyPlugins.pin(empty(), null, x -> false, project, b, repos, n -> {}))
                    .hasMessageContaining("plugin hello")
                    .hasMessageContaining("cc.jumpkick:" + artifact + ":" + p.sdk())
                    .hasMessageContaining("jk lock");
        }
    }

    /** A jar that is not its pin fails the lock with the digest it has: a lock without its row covers no build. */
    @Test
    void aJarThatIsNotItsPinFailsTheLock(@TempDir Path tmp) throws Exception {
        Published p = publish(tmp.resolve("repo"));
        Path project = tmp.resolve("proj");
        JkBuild b = consumer(project, p, "0".repeat(64));
        RepoGroup repos = RepoGroupBuilder.buildFor(b, p.repo().toUri(), JkStores.storeCas());

        assertThatThrownBy(() -> ThirdPartyPlugins.pin(empty(), null, x -> false, project, b, repos, n -> {}))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("[java.plugins] hello pins")
                .hasMessageContaining("0".repeat(64));
    }

    /** A pin the previous lock holds keeps its closure; only a refresh (jk update) resolves it again. */
    @Test
    void aLockedPinKeepsItsBytesUntilUpdated(@TempDir Path tmp) throws Exception {
        Published p = publish(tmp.resolve("repo"));
        Path project = tmp.resolve("proj");
        JkBuild b = consumer(project, p, p.pluginSha());
        PluginDeclaration d = b.plugins().getFirst();
        RepoGroup repos = RepoGroupBuilder.buildFor(b, p.repo().toUri(), JkStores.storeCas());
        String kept = Lockfile.PluginEntry.closureLine(ClosureJar.everywhere(p.util()), "ef".repeat(32));
        Lockfile previous = empty().withPlugins(List.of(new Lockfile.PluginEntry(
                d.coordinate(), d.version(), "sha256:" + p.pluginSha(), "acme", List.of(kept))));

        Lockfile locked = ThirdPartyPlugins.pin(empty(), previous, x -> false, project, b, repos, n -> {});
        assertThat(ThirdPartyPlugins.row(locked, d).closure()).containsExactly(kept);

        Lockfile updated = ThirdPartyPlugins.pin(empty(), previous, x -> true, project, b, repos, n -> {});
        assertThat(ThirdPartyPlugins.row(updated, d).closure())
                .doesNotContain(kept)
                .contains(Lockfile.PluginEntry.closureLine(ClosureJar.everywhere(p.util()), p.utilSha()));
    }

    /** What a lock lacks to cover a declaration, as FrozenCoverage words it. */
    @Test
    void aLockCoversADeclarationOnlyAtItsBytesWithItsClosure(@TempDir Path tmp) throws Exception {
        String sha = "ab".repeat(32);
        PluginDeclaration d = new PluginDeclaration("hello", "com.example", "hello-plugin", "1.0", null, sha, Map.of());
        String line = Lockfile.PluginEntry.closureLine(
                ClosureJar.everywhere(Coordinate.of("com.example", "util", "1.0")), "cd".repeat(32));
        record Case(
                String name,
                Lockfile.@Nullable PluginEntry row,
                @Nullable String gap) {}
        List<Case> cases = List.of(
                new Case("no row", null, "has no plugin row for plugin hello (com.example:hello-plugin:1.0)"),
                new Case(
                        "other bytes",
                        new Lockfile.PluginEntry(
                                d.coordinate(), "1.0", "sha256:" + "ef".repeat(32), null, List.of(line)),
                        "pins sha256:" + "ef".repeat(32) + ", not the sha256 [java.plugins] hello pins (" + sha + ")"),
                new Case(
                        "no closure",
                        new Lockfile.PluginEntry(d.coordinate(), "1.0", "sha256:" + sha, null, List.of()),
                        "names no jar the plugin runs on"),
                new Case(
                        "covered",
                        new Lockfile.PluginEntry(d.coordinate(), "1.0", "sha256:" + sha, null, List.of(line)),
                        null));
        for (Case c : cases) {
            String gap = ThirdPartyPlugins.covers(c.row(), d, tmp);
            if (c.gap() == null) assertThat(gap).as(c.name()).isNull();
            else assertThat(gap).as(c.name()).contains(c.gap());
        }
        String missing = Objects.requireNonNull(ThirdPartyPlugins.covers(null, d, tmp));
        String refusal = FrozenCoverage.refusal("demo", FrozenCoverage.Gap.of(missing));
        assertThat(refusal).contains("jk-lock.toml does not cover demo's jk.toml", "run `jk lock`");
    }

    /** A closure line is a coordinate and a whole digest; anything else is refused as the lock is read. */
    @Test
    void aClosureLineIsACoordinateAndADigest() {
        String coord = "com.example:hello-plugin";
        record Case(String line, boolean ok) {}
        for (Case c : List.of(
                new Case("com.example:util:1.0 sha256:" + "ab".repeat(32), true),
                new Case("com.example:util:1.0", false),
                new Case("com.example:util:1.0 sha256:abc", false),
                new Case("com.example:util:1.0 sha256:../../etc/passwd" + "a".repeat(48), false),
                new Case(" sha256:" + "ab".repeat(32), false))) {
            if (c.ok()) {
                assertThat(new Lockfile.PluginEntry(coord, "1.0", "sha256:" + "ab".repeat(32), null, List.of(c.line()))
                                .closureFiles())
                        .hasSize(1);
            } else {
                assertThatThrownBy(() -> new Lockfile.PluginEntry(
                                coord, "1.0", "sha256:" + "ab".repeat(32), null, List.of(c.line())))
                        .as(c.line())
                        .isInstanceOf(IllegalArgumentException.class)
                        .hasMessageContaining("closure line");
            }
        }
    }

    private static String dep(String group, String artifact, String version) {
        return "<dependency><groupId>" + group + "</groupId><artifactId>" + artifact + "</artifactId><version>"
                + version + "</version></dependency>";
    }

    /** {@code jar} laid down as {@code group:artifact:version} in Maven's layout with its POM; answers the jar. */
    private static Path put(Path repo, String group, String artifact, String version, byte[] jar, String deps)
            throws Exception {
        Path dir = Files.createDirectories(
                repo.resolve(group.replace('.', '/')).resolve(artifact).resolve(version));
        Path file = dir.resolve(artifact + "-" + version + ".jar");
        Files.write(file, jar);
        Files.writeString(
                dir.resolve(artifact + "-" + version + ".pom"), """
                <project><modelVersion>4.0.0</modelVersion>
                <groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version>
                <dependencies>%s</dependencies>
                </project>
                """.formatted(group, artifact, version, deps));
        return file;
    }

    private static byte[] jar(Map<String, String> entries) throws Exception {
        var bytes = new ByteArrayOutputStream();
        try (OutputStream out = bytes;
                JarOutputStream jar = new JarOutputStream(out)) {
            for (var e : entries.entrySet()) {
                jar.putNextEntry(new JarEntry(e.getKey()));
                jar.write(e.getValue().getBytes(StandardCharsets.UTF_8));
                jar.closeEntry();
            }
        }
        return bytes.toByteArray();
    }
}
