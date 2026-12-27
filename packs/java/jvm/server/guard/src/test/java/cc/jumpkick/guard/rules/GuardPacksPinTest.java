// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.rules;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.lock.HeldLock;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.GuardsConfig;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.ConcurrentHashMap;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A pack's rules are the bytes the lock pins for the version the rules file names, first-party or
 * not: a row with no digest is relocked, and a version the lock does not pin is never served from
 * what an earlier build unpacked for another version.
 */
class GuardPacksPinTest {

    /** The lock of each project made here, by its root: what its rules are loaded with. */
    private static final Map<Path, Lockfile> LOCKS = new ConcurrentHashMap<>();

    private static final String FRAGMENT = """
            [guards.no-system-out]
            kind       = "forbid"
            signatures = ["java.lang.System#out"]
            owner      = "com.acme.Log"
            instead    = "Log.info"
            why        = "stdout is not a log"
            """;

    private static GuardPacks.Coordinate coordinate(String text) {
        return Objects.requireNonNull(GuardPacks.Coordinate.parse(text));
    }

    @Test
    void a_first_party_row_with_its_digest_is_unpacked_and_stamped(@TempDir Path tmp) throws Exception {
        GuardPacks.Coordinate c = coordinate("cc.jumpkick.guards:library:0.51.1");
        Path store = tmp.resolve("store");
        Path jar = shelve(store, c);
        Path root = project(tmp, c, c.version(), Hashing.sha256Hex(jar));

        assertThat(ensure(root, store)).isEmpty();
        Path dir = GuardPacks.unpackedDir(root, c);
        assertThat(GuardPacks.fragment(dir)).hasContent(FRAGMENT);
        assertThat(GuardPacks.unpackedAs(dir, Hashing.sha256Hex(jar))).isTrue();
    }

    @Test
    void a_version_the_lock_does_not_pin_is_not_served_from_another_versions_unpack(@TempDir Path tmp)
            throws Exception {
        GuardPacks.Coordinate pinned = coordinate("cc.jumpkick.guards:library:0.51.1");
        Path store = tmp.resolve("store");
        Path jar = shelve(store, pinned);
        Path root = project(tmp, pinned, pinned.version(), Hashing.sha256Hex(jar));
        assertThat(ensure(root, store)).isEmpty();

        // The rules file now names another version; the lock and target/ still hold 0.51.1's.
        GuardPacks.Coordinate edited = coordinate("cc.jumpkick.guards:library:0.50.2");
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), "[guards]\nextends = [\"" + edited.gav() + "\"]\n");

        assertThat(ensure(root, store))
                .singleElement()
                .asString()
                .contains(edited.gav(), "not in jk-lock.toml", "run jk lock");
    }

    @Test
    void a_load_without_the_store_refuses_another_versions_unpack_too(@TempDir Path tmp) throws Exception {
        GuardPacks.Coordinate pinned = coordinate("cc.jumpkick.guards:library:0.51.1");
        Path store = tmp.resolve("store");
        Path jar = shelve(store, pinned);
        Path root = project(tmp, pinned, pinned.version(), Hashing.sha256Hex(jar));
        assertThat(held(root, () -> GuardRules.load(root, GuardsConfig.ABSENT, store))
                        .hasErrors())
                .isFalse();
        assertThat(held(root, () -> GuardRules.load(root, GuardsConfig.ABSENT)).hasErrors())
                .as("what the build unpacked is the pinned bytes")
                .isFalse();

        Files.writeString(
                root.resolve(GuardsPresence.RULES_FILE),
                "[guards]\nextends = [\"cc.jumpkick.guards:library:0.50.2\"]\n");

        LoadResult load = held(root, () -> GuardRules.load(root, GuardsConfig.ABSENT));
        assertThat(load.problems())
                .extracting(LoadError::message)
                .anySatisfy(m -> assertThat(m).contains("cc.jumpkick.guards:library:0.50.2", "run jk build"));
        assertThat(load.rules().ids()).doesNotContain("no-system-out");
    }

    private static Lockfile lock(Lockfile.PluginEntry pin) {
        return Lockfile.EMPTY.withPlugins(List.of(pin));
    }

    private static List<String> ensure(Path root, Path store) throws Exception {
        return held(root, () -> GuardPacks.ensure(root, store));
    }

    private static <T> T held(Path root, HeldLock.Body<T> body) throws Exception {
        return HeldLock.holding(Objects.requireNonNull(LOCKS.get(root)), body);
    }

    /** A project extending {@code c}, whose lock pins {@code version} at {@code sha256}. */
    private static Path project(Path tmp, GuardPacks.Coordinate c, String version, String sha256) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("proj"));
        Files.writeString(root.resolve("jk.toml"), """
                name  = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), "[guards]\nextends = [\"" + c.gav() + "\"]\n");
        LOCKS.put(
                root,
                lock(Lockfile.PluginEntry.fetched(
                        c.ga(), version, "sha256:" + sha256, "jumpkick+https://jumpkick.build/repo/")));
        return root;
    }

    /** The pack jar where a download from the JumpKick repository lands in the store. */
    private static Path shelve(Path store, GuardPacks.Coordinate c) throws Exception {
        Path dir = Files.createDirectories(store.resolve("repos/jumpkick")
                .resolve(c.group().replace('.', '/'))
                .resolve(c.artifact())
                .resolve(c.version()));
        Path jar = dir.resolve(c.artifact() + "-" + c.version() + ".jar");
        try (OutputStream out = Files.newOutputStream(jar);
                JarOutputStream jos = new JarOutputStream(out)) {
            jos.putNextEntry(new JarEntry(GuardPacks.FRAGMENT));
            jos.write(FRAGMENT.getBytes(StandardCharsets.UTF_8));
            jos.closeEntry();
        }
        return jar;
    }

    @Test
    void two_groups_packs_of_one_artifact_name_are_both_unpacked(@TempDir Path tmp) throws Exception {
        GuardPacks.Coordinate ours = coordinate("cc.jumpkick.guards:library:0.51.1");
        GuardPacks.Coordinate theirs = coordinate("com.acme.guards:library:1.0.0");
        Path store = tmp.resolve("store");
        String hex = Hashing.sha256Hex(shelve(store, ours));
        String hexToo = Hashing.sha256Hex(shelve(store, theirs));
        Path root = project(tmp, ours, ours.version(), hex);
        Files.writeString(
                root.resolve(GuardsPresence.RULES_FILE),
                "[guards]\nextends = [\"" + ours.gav() + "\", \"" + theirs.gav() + "\"]\n");
        String origin = "jumpkick+https://jumpkick.build/repo/";
        LOCKS.put(
                root,
                Lockfile.EMPTY.withPlugins(List.of(
                        Lockfile.PluginEntry.fetched(ours.ga(), ours.version(), "sha256:" + hex, origin),
                        Lockfile.PluginEntry.fetched(theirs.ga(), theirs.version(), "sha256:" + hexToo, origin))));

        assertThat(ensure(root, store)).isEmpty();
        assertThat(GuardPacks.unpackedDir(root, ours)).isNotEqualTo(GuardPacks.unpackedDir(root, theirs));
        assertThat(GuardPacks.unpackedAs(GuardPacks.unpackedDir(root, ours), hex))
                .isTrue();
        assertThat(GuardPacks.unpackedAs(GuardPacks.unpackedDir(root, theirs), hexToo))
                .isTrue();
    }
}
