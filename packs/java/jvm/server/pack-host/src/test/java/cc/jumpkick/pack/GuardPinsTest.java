// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.RepoRoot;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class GuardPinsTest {

    private static Path pack(Path dir, String rules) throws Exception {
        Files.createDirectories(dir.resolve("guard-fixtures/no-x"));
        Files.writeString(dir.resolve(GuardPacks.FRAGMENT), rules, StandardCharsets.UTF_8);
        Files.writeString(dir.resolve("guard-fixtures/no-x/Bad.java"), "class Bad {}\n", StandardCharsets.UTF_8);
        return dir;
    }

    @Test
    void aShippedPackIsTheSameJarFromTheSameFilesWhateverTheirTimes(@TempDir Path tmp) throws Exception {
        Path a = pack(tmp.resolve("a/library"), "[guards.no-x]\nkind = \"forbid\"\n");
        Path b = pack(tmp.resolve("b/library"), "[guards.no-x]\nkind = \"forbid\"\n");
        Files.setLastModifiedTime(b.resolve(GuardPacks.FRAGMENT), FileTime.fromMillis(0));
        assertThat(GuardPins.jar(a)).isEqualTo(GuardPins.jar(b));
        Files.writeString(b.resolve(GuardPacks.FRAGMENT), "[guards.no-y]\nkind = \"forbid\"\n");
        assertThat(GuardPins.jar(a)).isNotEqualTo(GuardPins.jar(b));
    }

    @Test
    void aStagedPackIsFoundByItsPinAndUnpacksForTheLoader(@TempDir Path tmp) throws Exception {
        pack(tmp.resolve("guards/library"), "[guards.no-x]\nkind = \"forbid\"\n");
        Files.createDirectories(tmp.resolve("guards/not-a-pack"));
        Map<String, GuardPins.Shipped> shipped = GuardPins.shippedIn(tmp.resolve("guards"));
        assertThat(shipped).containsOnlyKeys("library");
        GuardPins.Shipped lib = shipped.get("library");
        assertThat(lib.sha256()).isEqualTo(Hashing.sha256Hex(lib.jar()));

        Path store = tmp.resolve("store");
        GuardPins.stage(store, shipped.values());
        GuardPins.stage(store, shipped.values()); // a second stage leaves the first
        GuardPacks.Coordinate c = GuardPacks.Coordinate.parse("cc.jumpkick.guards:library:" + PackHostMain.VERSION);
        GuardPins.Pin pin = new GuardPins.Pin(".", c.ga(), c.version(), lib.sha256(), GuardPins.SHIPPED_SOURCE);
        Path jar = GuardPacks.locateJar(c, pin.plugin(), store);
        assertThat(jar).isNotNull();
        assertThat(Hashing.sha256Hex(jar)).isEqualTo(lib.sha256());
        Path unpacked = tmp.resolve("unpacked");
        GuardPacks.unpack(jar, unpacked, lib.sha256());
        assertThat(unpacked.resolve(GuardPacks.FRAGMENT)).content().contains("[guards.no-x]");
        assertThat(unpacked.resolve("guard-fixtures/no-x/Bad.java")).exists();
    }

    @Test
    void aPinIsALockSectionRowAndAPluginRowOfJksLock() {
        GuardPins.Pin pin = new GuardPins.Pin(
                "svc", "cc.jumpkick.guards:spring", PackHostMain.VERSION, "ab".repeat(32), GuardPins.SHIPPED_SOURCE);
        assertThat(GuardPins.Pin.of(pin.row())).isEqualTo(pin);
        assertThat(GuardPins.Pin.of(Map.of("root", "."))).isNull();

        Lockfile lock = new Lockfile(Lockfile.CURRENT_VERSION, "jkd", Lockfile.RESOLUTION_ALGORITHM, List.of())
                .withPlugins(List.of(pin.plugin()));
        Lockfile.PluginEntry read =
                LockfileReader.parse(LockfileWriter.render(lock)).plugins().getFirst();
        assertThat(read.coordinate()).isEqualTo("cc.jumpkick.guards:spring");
        assertThat(read.sha256Hex()).isEqualTo("ab".repeat(32));
        assertThat(read.source()).isEqualTo(GuardPins.SHIPPED_SOURCE);
    }

    @Test
    void aStarterPackAtAnEarlierReleaseIsShippedOnlyWhenThatReleaseShippedTheseFiles(@TempDir Path tmp)
            throws Exception {
        Path guards = tmp.resolve("guards");
        Path lib = pack(guards.resolve("library"), "[guards.no-x]\nkind = \"forbid\"\n");
        String files = GuardPins.filesDigest(lib);
        Files.writeString(
                guards.resolve(GuardPins.RELEASED),
                "# a comment\n0.69.0 library " + files + "\n0.68.0 library " + "0".repeat(64) + "\n",
                StandardCharsets.UTF_8);
        GuardPins.Starters all = new GuardPins.Starters(GuardPins.shippedIn(guards), GuardPins.releasedIn(guards));
        GuardPins.Shipped now = all.shipped().get("library");
        assertThat(now.files()).isEqualTo(files);

        assertThat(GuardPins.shippedFor(at("library", PackHostMain.VERSION), all))
                .isSameAs(now);
        // The record says 0.69.0 shipped these files: the same jar answers its pin.
        assertThat(GuardPins.shippedFor(at("library", "0.69.0"), all)).isSameAs(now);
        assertThat(GuardPins.otherRules(at("library", "0.69.0"), all)).isFalse();
        // 0.68.0 shipped other rules: never answered with these, and said so.
        assertThat(GuardPins.shippedFor(at("library", "0.68.0"), all)).isNull();
        assertThat(GuardPins.otherRules(at("library", "0.68.0"), all)).isTrue();
        // A version the record does not name, a pack this pack does not ship, another group.
        assertThat(GuardPins.shippedFor(at("library", "0.0.1"), all)).isNull();
        assertThat(GuardPins.otherRules(at("library", "0.0.1"), all)).isFalse();
        assertThat(GuardPins.shippedFor(at("spring", "0.69.0"), all)).isNull();
        assertThat(GuardPins.shippedFor(GuardPacks.Coordinate.parse("com.acme:library:" + PackHostMain.VERSION), all))
                .isNull();
    }

    @Test
    void theFilesDigestIsTheOneTheGoTestRecords(@TempDir Path tmp) throws Exception {
        // sha256 over "a-b\0x\0" + "a/c\0y\0" (path order puts '-' before '/'), as version_test.go sums it.
        Path dir = Files.createDirectories(tmp.resolve("p/a"));
        Files.writeString(dir.resolve("c"), "y");
        Files.writeString(tmp.resolve("p/a-b"), "x");
        assertThat(GuardPins.filesDigest(tmp.resolve("p")))
                .isEqualTo(Hashing.sha256Hex("a-b\0x\0a/c\0y\0".getBytes(StandardCharsets.UTF_8)));
        assertThat(GuardPins.releasedIn(tmp)).isEmpty();
    }

    @Test
    void theTreesStarterPacksAreRecordedAtThisVersion() throws Exception {
        Path guards = RepoRoot.dir(GuardPinsTest.class, "../guards");
        Map<String, String> released = GuardPins.releasedIn(guards);
        Map<String, GuardPins.Shipped> shipped = GuardPins.shippedIn(guards);
        assertThat(shipped).isNotEmpty();
        for (GuardPins.Shipped s : shipped.values()) {
            assertThat(released.get(PackHostMain.VERSION + " " + s.artifact()))
                    .as(s.artifact() + " at " + PackHostMain.VERSION + " in " + GuardPins.RELEASED)
                    .isEqualTo(s.files());
        }
    }

    /** A file: repository that holds nothing. */
    private static GuardPins.Repos emptyRepository(Path tmp) throws Exception {
        Path m2 = Files.createDirectories(tmp.resolve("m2"));
        RepoGroup group =
                new RepoGroup(List.of(new MavenRepo("acme", m2.toUri(), new Http(), new Cas(tmp.resolve("cas")))));
        return () -> group;
    }

    private static Path rules(Path root, String extended) throws Exception {
        Files.createDirectories(root);
        Files.writeString(
                root.resolve(GuardPacks.FRAGMENT),
                "[guards]\nextends = [\"" + extended + "\"]\n",
                StandardCharsets.UTF_8);
        return root;
    }

    @Test
    void aPinWhoseJarTheStoreHoldsIsKeptWithoutAskingAnyRepository(@TempDir Path tmp) throws Exception {
        Path root = rules(tmp.resolve("proj"), "com.acme:rules:1.0.0");
        byte[] jar = GuardPins.jar(pack(tmp.resolve("acme"), "[guards.no-x]\nkind = \"forbid\"\n"));
        GuardPins.Shipped staged = new GuardPins.Shipped("rules", jar, Hashing.sha256Hex(jar), "");
        Path store = tmp.resolve("store");
        GuardPins.stage(store, List.of(staged));
        GuardPins.Pin prior =
                new GuardPins.Pin(".", "com.acme:rules", "1.0.0", staged.sha256(), "acme+https://repo.acme.test/");
        GuardPins.Repos never = () -> {
            throw new AssertionError("a kept pin asks no repository");
        };
        List<String> problems = new ArrayList<>();
        assertThat(GuardPins.pin(root, ".", never, store, List.of(prior), false, problems))
                .containsExactly(prior);
        assertThat(problems).isEmpty();
    }

    @Test
    void aPinNothingServesKeepsItsRowAndFailsNamingItAndWhereItWasLookedFor(@TempDir Path tmp) throws Exception {
        Path root = rules(tmp.resolve("proj"), "com.acme:rules:1.0.0");
        GuardPins.Pin prior =
                new GuardPins.Pin(".", "com.acme:rules", "1.0.0", "ab".repeat(32), "acme+https://repo.acme.test/");
        GuardPins.Repos none = emptyRepository(tmp);
        List<String> problems = new ArrayList<>();
        // The store does not hold its jar, and no repository serves it: the row stays, and the resolve fails.
        assertThat(GuardPins.pin(root, ".", none, tmp.resolve("store"), List.of(prior), false, problems))
                .containsExactly(prior);
        assertThat(problems)
                .singleElement()
                .asString()
                .contains("com.acme:rules:1.0.0")
                .contains("looked in: acme (file:")
                .contains("jk-lock.toml keeps its pin (sha256 abababababab")
                .contains("move the pin in [guards] extends");
        // A resolve that moves pins (jk build --update-lock) fails the same way and keeps the row.
        problems.clear();
        assertThat(GuardPins.pin(root, ".", none, tmp.resolve("store"), List.of(prior), true, problems))
                .containsExactly(prior);
        assertThat(problems).hasSize(1);
        // With no row to keep there is none, and the same refusal.
        problems.clear();
        assertThat(GuardPins.pin(root, ".", none, tmp.resolve("store"), List.of(), false, problems))
                .isEmpty();
        assertThat(problems)
                .singleElement()
                .asString()
                .contains("com.acme:rules:1.0.0 is not in any repository the project reads (looked in: ")
                .contains("add the repository that publishes it")
                .doesNotContain("keeps its pin");
        // A row of another version is not this pin's.
        problems.clear();
        GuardPins.Pin other =
                new GuardPins.Pin(".", "com.acme:rules", "0.9.0", "cd".repeat(32), "acme+https://repo.acme.test/");
        assertThat(GuardPins.pin(root, ".", none, tmp.resolve("store"), List.of(other), false, problems))
                .isEmpty();
    }

    @Test
    void aRepositoryURLsUserInformationIsNeverSaid() {
        assertThat(GuardPins.withoutUserInfo(URI.create("https://user:secret@repo.acme.test/m2/")))
                .isEqualTo("https://repo.acme.test/m2/");
        assertThat(GuardPins.withoutUserInfo(URI.create("https://repo.acme.test/m2/")))
                .isEqualTo("https://repo.acme.test/m2/");
    }

    private static GuardPacks.Coordinate at(String pack, String version) {
        return GuardPacks.Coordinate.parse("cc.jumpkick.guards:" + pack + ":" + version);
    }
}
