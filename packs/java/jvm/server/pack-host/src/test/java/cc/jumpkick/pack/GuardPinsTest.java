// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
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
        GuardPacks.Coordinate c = GuardPacks.Coordinate.parse("cc.jumpkick.guards:library");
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
    void aPinIsALockSectionRowAndAPluginRowOfTheGuardsLock() {
        GuardPins.Pin pin =
                new GuardPins.Pin("svc", "com.acme:rules", "1.0.0", "ab".repeat(32), "corp+https://repo.acme.test/");
        assertThat(GuardPins.Pin.of(Map.of("guards", List.of(pin.row())))).containsExactly(pin);
        assertThat(GuardPins.Pin.of(Map.of())).isEmpty();

        Lockfile lock = new Lockfile(List.of()).withPlugins(List.of(pin.plugin()));
        Lockfile.PluginEntry read = LockSection.canonical(lock).plugins().getFirst();
        assertThat(read.coordinate()).isEqualTo("com.acme:rules");
        assertThat(read.sha256Hex()).isEqualTo("ab".repeat(32));
        assertThat(read.source()).isEqualTo(pin.source());
    }

    @Test
    void aStarterPackIsPinnedToTheOneShippedAndHasNoLockRow(@TempDir Path tmp) throws Exception {
        Path guards = tmp.resolve("guards");
        pack(guards.resolve("library"), "[guards.no-x]\nkind = \"forbid\"\n");
        Map<String, GuardPins.Shipped> shipped = GuardPins.shippedIn(guards);

        GuardPins.Pin pin = Objects.requireNonNull(GuardPins.starter(at("cc.jumpkick.guards:library"), ".", shipped));
        assertThat(pin.sha256()).isEqualTo(shipped.get("library").sha256());
        assertThat(pin.locked()).isFalse();
        assertThat(GuardPins.starter(at("cc.jumpkick.guards:nosuch"), ".", shipped))
                .isNull();
        assertThat(GuardPins.starter(at("com.acme:library:1.0.0"), ".", shipped))
                .isNull();
    }

    /** A version in the name is another release's: refused with what to write, asking no repository. */
    @Test
    void aStarterPackNamedWithAVersionOrUnknownIsRefused(@TempDir Path tmp) throws Exception {
        List<String> problems = new ArrayList<>();
        for (String extended : List.of("cc.jumpkick.guards:library:0.75.0", "cc.jumpkick.guards:nosuch")) {
            Path root = rules(tmp.resolve("proj"), extended);
            assertThat(GuardPins.pin(
                            root,
                            ".",
                            () -> {
                                throw new AssertionError("asked a repository");
                            },
                            tmp.resolve("store"),
                            List.of(),
                            false,
                            problems,
                            new ArrayList<>()))
                    .isEmpty();
        }
        assertThat(problems.getFirst()).contains("takes no version: write `cc.jumpkick.guards:library`");
        assertThat(problems.getLast())
                .startsWith(
                        "rule pack cc.jumpkick.guards:nosuch: this jk (" + PackHostMain.VERSION + ") ships no such");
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
        GuardPins.Shipped staged = new GuardPins.Shipped("rules", jar, Hashing.sha256Hex(jar));
        Path store = tmp.resolve("store");
        GuardPins.stage(store, List.of(staged));
        GuardPins.Pin prior =
                new GuardPins.Pin(".", "com.acme:rules", "1.0.0", staged.sha256(), "acme+https://repo.acme.test/");
        GuardPins.Repos never = emptyRepository(tmp);
        List<String> problems = new ArrayList<>();
        assertThat(GuardPins.pin(root, ".", never, store, List.of(prior), false, problems, new ArrayList<>()))
                .containsExactly(prior);
        assertThat(problems).isEmpty();
    }

    /** A row locked before another repository claimed the pack's group is kept, and said, with the way out. */
    @Test
    void aKeptPinOfAnotherRepositoryThanTheClaimantIsAWarning(@TempDir Path tmp) throws Exception {
        Path root = rules(tmp.resolve("proj"), "com.acme:rules:1.0.0");
        byte[] jar = GuardPins.jar(pack(tmp.resolve("acme"), "[guards.no-x]\nkind = \"forbid\"\n"));
        GuardPins.Shipped staged = new GuardPins.Shipped("rules", jar, Hashing.sha256Hex(jar));
        Path store = tmp.resolve("store");
        GuardPins.stage(store, List.of(staged));
        MavenRepo corp = new MavenRepo("corp", tmp.resolve("m2").toUri(), new Http(), new Cas(tmp.resolve("cas")));
        RepoGroup group = new RepoGroup(List.of(corp), List.of(List.of("com.acme")));
        for (String source : List.of("central+https://repo.example/", "corp+" + corp.baseUrl())) {
            GuardPins.Pin prior = new GuardPins.Pin(".", "com.acme:rules", "1.0.0", staged.sha256(), source);
            List<String> warnings = new ArrayList<>();
            assertThat(GuardPins.pin(root, ".", () -> group, store, List.of(prior), false, new ArrayList<>(), warnings))
                    .containsExactly(prior);
            if (source.startsWith("corp")) assertThat(warnings).isEmpty();
            else
                assertThat(warnings)
                        .singleElement()
                        .asString()
                        .contains("rule pack com.acme:rules:1.0.0", "from central", "run `jk update`");
        }
    }

    @Test
    void aPinNothingServesKeepsItsRowAndFailsNamingItAndWhereItWasLookedFor(@TempDir Path tmp) throws Exception {
        Path root = rules(tmp.resolve("proj"), "com.acme:rules:1.0.0");
        GuardPins.Pin prior =
                new GuardPins.Pin(".", "com.acme:rules", "1.0.0", "ab".repeat(32), "acme+https://repo.acme.test/");
        GuardPins.Repos none = emptyRepository(tmp);
        List<String> problems = new ArrayList<>();
        // The store does not hold its jar, and no repository serves it: the row stays, and the resolve fails.
        assertThat(GuardPins.pin(
                        root, ".", none, tmp.resolve("store"), List.of(prior), false, problems, new ArrayList<>()))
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
        assertThat(GuardPins.pin(
                        root, ".", none, tmp.resolve("store"), List.of(prior), true, problems, new ArrayList<>()))
                .containsExactly(prior);
        assertThat(problems).hasSize(1);
        // With no row to keep there is none, and the same refusal.
        problems.clear();
        assertThat(GuardPins.pin(root, ".", none, tmp.resolve("store"), List.of(), false, problems, new ArrayList<>()))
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
        assertThat(GuardPins.pin(
                        root, ".", none, tmp.resolve("store"), List.of(other), false, problems, new ArrayList<>()))
                .isEmpty();
    }

    @Test
    void aRepositoryURLsUserInformationIsNeverSaid() {
        assertThat(GuardPins.withoutUserInfo(URI.create("https://user:secret@repo.acme.test/m2/")))
                .isEqualTo("https://repo.acme.test/m2/");
        assertThat(GuardPins.withoutUserInfo(URI.create("https://repo.acme.test/m2/")))
                .isEqualTo("https://repo.acme.test/m2/");
    }

    private static GuardPacks.Coordinate at(String text) {
        return Objects.requireNonNull(GuardPacks.Coordinate.parse(text));
    }
}
