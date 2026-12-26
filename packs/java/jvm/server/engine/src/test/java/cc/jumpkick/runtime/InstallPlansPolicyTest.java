// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.repo.M2CompatWriter;
import cc.jumpkick.repo.M2InstallMemo;
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import cc.jumpkick.wire.runtime.ModuleOutcome.Installed.Change;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What an install may do to a Maven local repository slot: write it, leave it, replace it, or refuse. */
class InstallPlansPolicyTest {

    private static final String STORE_PROPERTY = "jk.env.JK_STORE_DIR";
    private static final String RELEASE = "1.0.0";
    private static final String SNAPSHOT = "1.0.0-SNAPSHOT";

    @TempDir
    Path tmp;

    private Path m2;

    @BeforeEach
    void isolateTheStore() {
        System.setProperty(STORE_PROPERTY, tmp.resolve("store").toAbsolutePath().toString());
        m2 = tmp.resolve("m2/repository");
    }

    @AfterEach
    void forgetTheStore() {
        System.clearProperty(STORE_PROPERTY);
    }

    private static Coordinate money(String version) {
        return Coordinate.of("ex.acme", "money", version);
    }

    /** Installs {@code money} at {@code version}, its jar holding {@code jarBytes}, with {@code attachments}. */
    private ModuleOutcome.Installed install(String version, String jarBytes, Path... attachments) throws IOException {
        Path jar = built("money-" + version + ".jar", jarBytes);
        byte[] pom = "<project/>".getBytes(StandardCharsets.UTF_8);
        return InstallPlans.installToM2(money(version), jar, pom, List.of(attachments), m2);
    }

    private Path built(String name, String content) throws IOException {
        return Files.writeString(Files.createDirectories(tmp.resolve("out")).resolve(name), content);
    }

    private Path slotJar(String version) {
        return m2.resolve(MavenLayout.artifactPath(money(version)));
    }

    private Path memo(String version) {
        return M2InstallMemo.file(tmp.resolve("store"), m2, money(version));
    }

    /** An install that ends between the jar and the POM leaves jk's own slot, whatever is installed next. */
    @Test
    void a_snapshot_install_cut_short_is_still_jk_s_to_replace() throws Exception {
        install(SNAPSHOT, "v1");
        Path pom = slotJar(SNAPSHOT).resolveSibling("money-1.0.0-SNAPSHOT.pom");
        byte[] before = Files.readAllBytes(pom);
        Files.delete(pom);
        Files.createDirectories(pom.resolve("in-the-way")); // the POM cannot be written
        assertThatThrownBy(() -> install(SNAPSHOT, "v2")).isInstanceOf(IOException.class);
        assertThat(slotJar(SNAPSHOT)).hasContent("v2");
        Files.delete(pom.resolve("in-the-way"));
        Files.delete(pom);
        Files.write(pom, before);

        assertThat(install(SNAPSHOT, "v3").change()).isEqualTo(Change.REPLACED);
        assertThat(slotJar(SNAPSHOT)).hasContent("v3");
    }

    @Test
    void an_empty_slot_is_written_with_maven_sidecars_and_remembered() throws Exception {
        ModuleOutcome.Installed out = install(RELEASE, "v1");

        assertThat(out.change()).isEqualTo(Change.NEW);
        assertThat(out.destination()).isEqualTo(InstallDestination.M2);
        Path jar = slotJar(RELEASE);
        assertThat(jar).hasContent("v1");
        assertThat(jar.resolveSibling("money-1.0.0.pom")).hasContent("<project/>");
        for (String sidecar : List.of("jar.sha1", "jar.md5", "pom.sha1", "pom.md5")) {
            assertThat(jar.resolveSibling("money-1.0.0." + sidecar)).exists();
        }
        assertThat(Files.readAllLines(jar.resolveSibling("_remote.repositories")))
                .as("Maven's own installs name no repository, so a build without one still accepts the files")
                .contains("money-1.0.0.jar>=", "money-1.0.0.pom>=");
        assertThat(M2InstallMemo.read(memo(RELEASE))).isPresent();
    }

    @Test
    void a_release_with_other_bytes_is_refused_and_left_alone() throws Exception {
        install(RELEASE, "v1");

        assertThatThrownBy(() -> install(RELEASE, "v2"))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("ex.acme:money:1.0.0 is already installed")
                .hasMessageContaining("raise the version in jk.toml");
        assertThat(slotJar(RELEASE)).hasContent("v1");
    }

    /**
     * A store sharing the Maven local repository judges a file by its memo's size and mtime, so a
     * replaced snapshot of the same size is stamped after the file it replaces, under the lock
     * every store takes to publish there.
     */
    @Test
    void a_replaced_snapshot_is_published_under_the_share_lock_and_newer_than_the_file_it_replaces() throws Exception {
        install(SNAPSHOT, "v1");
        Path jar = slotJar(SNAPSHOT);
        Path pom = jar.resolveSibling("money-1.0.0-SNAPSHOT.pom");
        long ahead = System.currentTimeMillis() + 3_600_000;
        Files.setLastModifiedTime(jar, FileTime.fromMillis(ahead));
        Files.setLastModifiedTime(pom, FileTime.fromMillis(ahead));

        ModuleOutcome.Installed out = install(SNAPSHOT, "v2");

        assertThat(out.change()).isEqualTo(Change.REPLACED);
        assertThat(jar).hasContent("v2");
        assertThat(out.jarSha256()).isEqualTo(Hashing.sha256Hex(jar));
        assertThat(Files.getLastModifiedTime(jar).toMillis()).isGreaterThan(ahead);
        assertThat(Files.getLastModifiedTime(pom).toMillis()).isGreaterThan(ahead);
        assertThat(m2.resolve(RepoArtifactStore.M2_LOCK_NAME)).exists();
    }

    @Test
    void a_snapshot_edited_after_jk_wrote_it_is_not_jk_s_to_replace() throws Exception {
        install(SNAPSHOT, "v1");
        Files.writeString(slotJar(SNAPSHOT), "hand edited");

        refusedAsForeign("v2");

        assertThat(slotJar(SNAPSHOT)).hasContent("hand edited");
    }

    @Test
    void identical_bytes_in_a_slot_nobody_recorded_are_adopted() throws Exception {
        install(RELEASE, "v1");
        Files.delete(memo(RELEASE));

        assertThat(install(RELEASE, "v1").change()).isEqualTo(Change.UNCHANGED);
        assertThat(M2InstallMemo.read(memo(RELEASE))).isPresent();
    }

    @Test
    void with_no_memo_a_snapshot_slot_bearing_jk_s_sidecars_is_replaced() throws Exception {
        slotWithSidecars("#NOTE: This is a jk-written provenance hint for Maven tooling.\n", "v1");

        assertThat(install(SNAPSHOT, "v2").change()).isEqualTo(Change.REPLACED);

        assertThat(slotJar(SNAPSHOT)).hasContent("v2");
        assertThat(M2InstallMemo.read(memo(SNAPSHOT)))
                .as("the replaced slot is remembered again")
                .isPresent();
    }

    @Test
    void with_no_memo_a_snapshot_slot_bearing_maven_s_sidecars_is_refused() throws Exception {
        slotWithSidecars(
                "#NOTE: This is a Maven Resolver internal implementation file, its format can be changed without"
                        + " prior notice.\n#Wed Nov 18 10:00:00 UTC 2026\n",
                "from maven");

        refusedAsForeign("v1");

        assertThat(slotJar(SNAPSHOT)).hasContent("from maven");
    }

    @Test
    void with_no_memo_a_snapshot_overwritten_after_jk_wrote_it_is_refused() throws Exception {
        install(SNAPSHOT, "v1");
        Files.delete(memo(SNAPSHOT));
        Files.writeString(slotJar(SNAPSHOT), "from gradle");

        refusedAsForeign("v2");

        assertThat(slotJar(SNAPSHOT)).hasContent("from gradle");
    }

    /** An attachment beside the jar follows the slot's rules file by file. */
    @Test
    void an_attachment_is_replaced_in_a_snapshot_and_refused_in_a_release_or_over_another_tool_s() throws Exception {
        install(SNAPSHOT, "v1", built("money-1.0.0-SNAPSHOT-sources.jar", "sources one"));
        install(SNAPSHOT, "v1", built("money-1.0.0-SNAPSHOT-sources.jar", "sources two"));
        Path sources = slotJar(SNAPSHOT).resolveSibling("money-1.0.0-SNAPSHOT-sources.jar");
        assertThat(sources).hasContent("sources two");
        assertThat(M2InstallMemo.installedByJk(sources)).isTrue();

        Files.writeString(sources, "from maven");
        Path rebuilt = built("money-1.0.0-SNAPSHOT-sources.jar", "sources three");
        assertThatThrownBy(() -> install(SNAPSHOT, "v1", rebuilt)).hasMessageContaining("JumpKick did not install it");
        assertThat(sources).hasContent("from maven");

        install(RELEASE, "v1", built("money-1.0.0-sources.jar", "sources one"));
        Path other = built("money-1.0.0-sources.jar", "sources two");
        assertThatThrownBy(() -> install(RELEASE, "v1", other)).hasMessageContaining("is already installed");
        assertThat(slotJar(RELEASE).resolveSibling("money-1.0.0-sources.jar")).hasContent("sources one");
    }

    private void refusedAsForeign(String jarBytes) {
        assertThatThrownBy(() -> install(SNAPSHOT, jarBytes))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("JumpKick did not install it");
    }

    /** A snapshot slot with its checksum sidecars and a {@code _remote.repositories} opening with {@code header}. */
    private void slotWithSidecars(String header, String jarContent) throws IOException {
        Path dir = Files.createDirectories(slotJar(SNAPSHOT).getParent());
        withSidecars(dir, "money-1.0.0-SNAPSHOT.jar", jarContent);
        withSidecars(dir, "money-1.0.0-SNAPSHOT.pom", "<project>theirs</project>");
        Files.writeString(
                dir.resolve("_remote.repositories"),
                header + "money-1.0.0-SNAPSHOT.jar>=\nmoney-1.0.0-SNAPSHOT.pom>=\n");
    }

    private static void withSidecars(Path dir, String name, String content) throws IOException {
        Path file = dir.resolve(name);
        Files.writeString(file, content);
        M2CompatWriter.writeMavenSidecars(file, Hashing.fileHex("SHA-1", file), Hashing.fileHex("MD5", file));
    }
}
