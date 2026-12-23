// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatIOException;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class StableJdkPointerTest {

    private Path isolatedState;

    /**
     * The inventory file lives under the STATE dir, not under the jdks root, so an instance built
     * for a temp root still reads and writes the real {@code ~/.jk/state/jk-jdks.toml} — and a
     * displacement here renames a row by id, which a temp {@code graalvm-25} shares with the row a
     * developer actually has. Isolated for the duration.
     */
    @BeforeEach
    void isolateState() throws IOException {
        isolatedState = Files.createTempDirectory("jk-state-");
        System.setProperty("jk.env.JK_STATE_DIR", isolatedState.toString());
        JdkInventory.resetShared();
    }

    @AfterEach
    void restoreState() {
        JdkInventory.resetShared();
        PathUtil.deleteRecursively(isolatedState);
    }

    private static Path fakeJdk(Path root, String name, String version) throws IOException {
        Path home = root.resolve(name);
        Files.createDirectories(home.resolve("bin"));
        Files.writeString(home.resolve("release"), "JAVA_VERSION=\"" + version + "\"\n");
        Files.writeString(JdkFingerprint.java(home), "#!/fake");
        Files.writeString(JdkFingerprint.javac(home), "#!/fake");
        return home;
    }

    @Test
    void ensure_moving_aside_moves_our_own_install_off_the_pointer_name_rather_than_deleting_it(@TempDir Path tmp)
            throws IOException {
        // A feed that reports a release with no point version — "25", as Oracle GraalVM 25 and six
        // other JDKs do — makes <vendor>-<version> and <vendor>-<major> the same string, so the
        // first install of a major lands on its own pointer. The second one then has no name to
        // aim at, and refusing here left the stable path on the older install.
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        Path ours = fakeJdk(jdks, "temurin-25", "25");
        JdkOwnership.mark(ours);
        Path fresh = fakeJdk(jdks, "temurin-25.0.4", "25.0.4");

        new StableJdkPointer(jdks).ensureMovingAside("temurin-25", fresh);

        Path displaced = jdks.resolve("temurin-25-1");
        assertThat(JdkFingerprint.java(displaced))
                .as("moved, never deleted: an install is minutes of download")
                .exists();
        assertThat(Files.readString(displaced.resolve("release"))).contains("JAVA_VERSION");
        assertThat(jdks.resolve("temurin-25").toRealPath())
                .as("and the stable name now aims at the newest install")
                .isEqualTo(fresh.toRealPath());
    }

    @Test
    void a_displaced_name_is_a_counter_and_not_a_version(@TempDir Path tmp) throws IOException {
        // -1 says only "the tree that was here first". A version would have to be invented: this
        // release calls itself 25 in the feed and in its own release file, while GRAALVM_VERSION
        // says 25.0.0 and the build says 25+37 — writing any of those on disk states something
        // nothing else claims. The counter still has to parse, though: jk reads the directory name
        // back to find the install by spec and to map it to this very pointer.
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        JdkOwnership.mark(fakeJdk(jdks, "graalvm-25", "25"));
        Path next = fakeJdk(jdks, "graalvm-25.0.1", "25.0.1");

        new StableJdkPointer(jdks).ensureMovingAside("graalvm-25", next);

        assertThat(jdks.resolve("graalvm-25-1")).isDirectory();
        assertThat(StableJdkPointer.pointerNameFor("graalvm-25-1"))
                .as("the displaced install still belongs to this pointer")
                .contains("graalvm-25");
        assertThat(JdkSelector.parseFlexible("graalvm-25-1").majorOpt())
                .as("and is still major 25 to a spec search")
                .contains(25);
    }

    @Test
    void a_second_displacement_takes_the_next_counter(@TempDir Path tmp) throws IOException {
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        JdkOwnership.mark(fakeJdk(jdks, "temurin-25", "25"));
        StableJdkPointer ptr = new StableJdkPointer(jdks);
        ptr.ensureMovingAside("temurin-25", fakeJdk(jdks, "temurin-25.0.4", "25.0.4"));

        // The name is free again (it is a link now), so only a second install landing ON it is
        // displaced — recreate that shape rather than assume it.
        PathUtil.deleteRecursively(jdks.resolve("temurin-25"));
        JdkOwnership.mark(fakeJdk(jdks, "temurin-25", "25"));
        ptr.ensureMovingAside("temurin-25", fakeJdk(jdks, "temurin-25.0.5", "25.0.5"));

        assertThat(jdks.resolve("temurin-25-1")).isDirectory();
        assertThat(jdks.resolve("temurin-25-2")).isDirectory();
        assertThat(jdks.resolve("temurin-25").toRealPath())
                .isEqualTo(jdks.resolve("temurin-25.0.5").toRealPath());
    }

    @Test
    void a_displaced_installs_inventory_row_follows_it(@TempDir Path tmp) throws IOException {
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        Path ours = fakeJdk(jdks, "graalvm-25", "25");
        JdkOwnership.mark(ours);
        JdkInventory inventory = JdkInventory.of(jdks);
        inventory.record(new InstalledJdk("graalvm-25", ours), false);
        inventory.setGraal(new InstalledJdk("graalvm-25", ours));

        new StableJdkPointer(jdks).ensureMovingAside("graalvm-25", fakeJdk(jdks, "graalvm-25.0.1", "25.0.1"));

        JdkInventory after = JdkInventory.of(jdks);
        assertThat(after.graalId())
                .as("the user chose that install, and it is still that install")
                .contains("graalvm-25-1");
        assertThat(after.homeOf("graalvm-25-1")).contains(jdks.resolve("graalvm-25-1"));
    }

    @Test
    void pointer_name_is_derived_from_the_install_identifier() {
        assertThat(StableJdkPointer.pointerNameFor("temurin-25.0.4.1")).contains("temurin-25");
        assertThat(StableJdkPointer.pointerNameFor("graalvm-25")).contains("graalvm-25");
        assertThat(StableJdkPointer.pointerNameFor("nonsense")).isEmpty();
    }

    @Test
    void a_jdk_jk_does_not_own_is_never_deleted_to_free_the_pointer_name(@TempDir Path tmp) throws IOException {
        // . The pointer name is <vendor>-<major> and the jdks root is SHARED — it is
        // IntelliJ's `~/.jdks`, not a jk-private directory. So `graalvm-25` is both a name jk wants
        // and, on a real machine, very often a JDK the user or the IDE installed there first.
        // Claiming the name by deleting what is already there destroyed real GraalVM and Temurin
        // installs on the developer's machine.
        Path jdks = tmp.resolve("jdks");
        Files.createDirectories(jdks);
        Path theirs = fakeJdk(jdks, "graalvm-25", "25"); // somebody else's install, no .jk-owned
        Path ours = fakeJdk(jdks, "graalvm-25.0.4", "25.0.4");
        JdkOwnership.mark(ours);

        assertThatIOException()
                .isThrownBy(() -> new StableJdkPointer(jdks).ensure("graalvm-25", ours))
                .withMessageContaining("it is a JDK JumpKick did not install");

        assertThat(theirs.resolve("release")).as("their JDK is untouched").exists();
        assertThat(JdkFingerprint.java(theirs)).exists();
    }

    @Test
    void symlink_points_at_patch_dir_and_repoints_on_upgrade(@TempDir Path tmp) throws IOException {
        Path jdks = tmp.resolve("jdks");
        Files.createDirectories(jdks);
        Path p3 = fakeJdk(jdks, "temurin-25.0.3", "25.0.3");
        StableJdkPointer ptr = new StableJdkPointer(jdks);

        ptr.ensure("temurin-25", p3);
        Path link = jdks.resolve("temurin-25");
        // Junction on Windows is not Files.isSymbolicLink; resolve is the cross-platform check.
        assertThat(link.toRealPath()).isEqualTo(p3.toRealPath());

        // Idempotent: a second ensure at the same target is a no-op.
        ptr.ensure("temurin-25", p3);
        assertThat(link.toRealPath()).isEqualTo(p3.toRealPath());

        // Upgrade: the symlink repoints at the new patch, the path is unchanged.
        Path p4 = fakeJdk(jdks, "temurin-25.0.4", "25.0.4");
        ptr.ensure("temurin-25", p4);
        assertThat(link.toRealPath()).isEqualTo(p4.toRealPath());
        // No Contents/Home on this layout → java home is the pointer itself.
        assertThat(ptr.javaHome("temurin-25")).isEqualTo(link);
    }

    @Test
    void java_home_resolves_macos_contents_home(@TempDir Path tmp) throws IOException {
        Path jdks = tmp.resolve("jdks");
        Files.createDirectories(jdks);
        Path install = jdks.resolve("temurin-25.0.3");
        Files.createDirectories(install.resolve("Contents/Home/bin"));
        StableJdkPointer ptr = new StableJdkPointer(jdks);

        ptr.ensure("temurin-25", install);
        assertThat(ptr.javaHome("temurin-25"))
                .isEqualTo(jdks.resolve("temurin-25").resolve("Contents").resolve("Home"));
    }

    @Test
    void no_op_and_preserves_install_when_name_equals_install_dir(@TempDir Path tmp) throws IOException {
        // Vendor-level installs (e.g. graalvm-jdk-25) name the install dir the
        // same as the stable pointer — ensure() must not delete it.
        Path jdks = tmp.resolve("jdks");
        Files.createDirectories(jdks);
        Path install = fakeJdk(jdks, "graalvm-jdk-25", "25.0.3");
        StableJdkPointer ptr = new StableJdkPointer(jdks);

        ptr.ensure("graalvm-jdk-25", install);

        assertThat(JdkFingerprint.java(install)).exists();
        assertThat(Files.isSymbolicLink(install)).isFalse();
    }

    @Test
    void missing_install_is_a_no_op(@TempDir Path tmp) throws IOException {
        Path jdks = tmp.resolve("jdks");
        Files.createDirectories(jdks);
        StableJdkPointer ptr = new StableJdkPointer(jdks);
        ptr.ensure("temurin-25", jdks.resolve("does-not-exist"));
        assertThat(Files.exists(jdks.resolve("temurin-25"))).isFalse();
    }
}
