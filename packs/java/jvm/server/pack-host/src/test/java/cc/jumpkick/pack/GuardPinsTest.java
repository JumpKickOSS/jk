// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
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
    void onlyAStarterPackAtThisPacksVersionIsShipped() throws Exception {
        assertThat(GuardPins.shippedFor(GuardPacks.Coordinate.parse("cc.jumpkick.guards:library:0.60.0")))
                .isNull();
        assertThat(GuardPins.shippedFor(GuardPacks.Coordinate.parse("cc.jumpkick.guards:library:0.0.1")))
                .isNull();
        // An earlier release with the same starter packs: the same jar as this version's, so its pins hold.
        for (String earlier : GuardPins.SAME_STARTER_PACKS_AS) {
            assertThat(GuardPins.shippedFor(GuardPacks.Coordinate.parse("cc.jumpkick.guards:library:" + earlier)))
                    .isSameAs(GuardPins.shippedFor(
                            GuardPacks.Coordinate.parse("cc.jumpkick.guards:library:" + PackHostMain.VERSION)));
        }
        assertThat(GuardPins.shippedFor(GuardPacks.Coordinate.parse("com.acme:library:" + PackHostMain.VERSION)))
                .isNull();
    }
}
