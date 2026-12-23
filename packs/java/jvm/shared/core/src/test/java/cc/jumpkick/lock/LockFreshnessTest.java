// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LockFreshnessTest {

    @Test
    void needsRefresh_when_lock_missing(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        assertThat(LockFreshness.needsRefresh(dir)).isTrue();
        // Digest-only: no lock file is not "stale". Invisible freshen must use needsRefresh
        // (LockCascade) or it will no-op and never write the first lock.
        assertThat(LockFreshness.isStale(dir, dir.resolve("jk-lock.toml"))).isFalse();
    }

    @Test
    void digest_mismatch_is_stale(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        Lockfile lock = Lockfile.empty("test").withManifestsSha256("0".repeat(64));
        // Bypass LockfileWriter.stamp so we keep the wrong digest.
        Files.writeString(lockFile, LockfileWriter.render(lock));

        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
        assertThat(LockFreshness.needsRefresh(dir)).isTrue();
    }

    @Test
    void missing_digest_is_always_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        // Legacy lock with no manifests-sha256 — even if mtime is newer on the lock.
        Lockfile lock = Lockfile.empty("test"); // null digest
        Files.writeString(lockFile, LockfileWriter.render(lock));
        // render may omit the field; Writer.write would stamp — we use render only.
        assertThat(lock.manifestsSha256()).isNull();
        assertThat(Files.readString(lockFile)).doesNotContain("manifests-sha256");

        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
        assertThat(LockFreshness.needsRefresh(dir)).isTrue();
    }

    @Test
    void invalid_digest_is_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        Lockfile lock = Lockfile.empty("test").withManifestsSha256("not-a-sha");
        Files.writeString(lockFile, LockfileWriter.render(lock));
        assertThat(LockFreshness.isValidDigest("not-a-sha")).isFalse();
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
    }

    @Test
    void matching_digest_is_fresh(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        String digest = LockManifestDigest.compute(dir);
        Lockfile lock = Lockfile.empty("test").withManifestsSha256(digest);
        Files.writeString(lockFile, LockfileWriter.render(lock));
        // Mtime of toml newer is irrelevant — only digest matters.
        Files.setLastModifiedTime(toml, FileTime.fromMillis(System.currentTimeMillis() + 60_000));

        assertThat(LockFreshness.isValidDigest(digest)).isTrue();
        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();
        assertThat(LockFreshness.needsRefresh(dir)).isFalse();
    }

    @Test
    void a_lock_whose_variants_the_build_jdk_would_choose_otherwise_is_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test").withVariants(new Lockfile.VariantJdk(17, 11, 20)), lockFile);
        int[] jdk = {17};
        LockFreshness.installBuildJdk(owner -> jdk[0]);
        try {
            assertThat(LockFreshness.staleReason(dir, lockFile)).isNull();
            jdk[0] = 20;
            assertThat(LockFreshness.staleReason(dir, lockFile)).isNull();
            jdk[0] = 21;
            String newer = Objects.requireNonNull(LockFreshness.staleReason(dir, lockFile));
            jdk[0] = 8;
            String older = LockFreshness.staleReason(dir, lockFile);
            jdk[0] = 0;
            String unknown = LockFreshness.staleReason(dir, lockFile);

            assertThat(newer).isEqualTo("jk-lock.toml is stale: its Gradle variants were chosen for JDK 17, not 21");
            assertThat(LockFreshness.jdkMoved(newer)).isTrue();
            assertThat(StaleLock.refreshFailed(newer, "offline"))
                    .startsWith(newer + ", and updating it failed: offline\n")
                    .contains("variants chosen for another JDK");
            assertThat(older).isEqualTo("jk-lock.toml is stale: its Gradle variants were chosen for JDK 17, not 8");
            assertThat(unknown).isNull();
        } finally {
            LockFreshness.installBuildJdk(owner -> 0);
        }
    }

    @Test
    void a_lock_that_chose_no_variant_for_a_jdk_is_fresh_on_any(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        LockFreshness.installBuildJdk(owner -> 8);
        try {
            assertThat(LockFreshness.staleReason(dir, lockFile)).isNull();
        } finally {
            LockFreshness.installBuildJdk(owner -> 0);
        }
    }

    @Test
    void writer_stamps_digest_on_write(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        Lockfile back = LockfileReader.read(lockFile);
        assertThat(back.manifestsSha256()).isEqualTo(LockManifestDigest.compute(dir));
        assertThat(LockFreshness.needsRefresh(dir)).isFalse();
    }

    @Test
    void jk_libs_toml_edit_flips_staleness(@TempDir Path dir) throws Exception {
        // The workspace catalog layer changes short-name -> GA resolution, so a pin edit must
        // stale the lock exactly like a manifest edit.
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();

        Files.writeString(dir.resolve("jk-libs.toml"), """
                [libraries]
                foo = "com.example:foo"
                """);
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();

        // Re-stamp with the pins present, then edit the pin: stale again.
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();
        Files.writeString(dir.resolve("jk-libs.toml"), """
                [libraries]
                foo = "org.elsewhere:foo"
                """);
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
    }

    @Test
    void pinless_lock_over_a_native_manifest_is_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"

                [java.native]
                metadata-repository = "=1.1.4"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        // Writer stamps a clean digest; the [java.native] pin is only stamped by a real re-lock.
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        assertThat(LockfileReader.read(lockFile).nativeMetadata()).isNull();

        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
    }

    @Test
    void pinless_lock_over_a_non_native_manifest_follows_the_digest_rule(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);

        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();
    }

    @Test
    void pinned_lock_over_a_native_manifest_follows_the_digest_rule(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"

                [java.native]
                metadata-repository = "=1.1.4"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        Lockfile pinned = Lockfile.empty("test")
                .withNativeMetadata(new Lockfile.NativeMetadata("1.1.4", "sha256:" + "0".repeat(64)));
        LockfileWriter.write(pinned, lockFile);
        assertThat(LockfileReader.read(lockFile).nativeMetadata()).isNotNull();

        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();

        Files.writeString(dir.resolve("jk-libs.toml"), """
                [libraries]
                foo = "com.example:foo"
                """);
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
    }

    /**
     * A Kotlin compiler plugin an installed plugin contributes (Spring's all-open) is pinned like a
     * declared one in a module that compiles Kotlin, and asks nothing of a Java module.
     */
    @Test
    void a_contributed_kotlin_compiler_plugin_without_a_digest_row_is_stale(@TempDir Path dir) throws Exception {
        String manifest = """
                name   = "n"
                version = "1"

                [java]
                group  = "g"
                %s

                [java.spring-boot]
                version = "4.1.1"
                include-tools = false
                """;
        Lockfile loaderPinned = Lockfile.empty("test")
                .withTools(List.of(new ToolEntry(
                        "org.springframework.boot:spring-boot-loader",
                        "4.1.1",
                        "jar",
                        null,
                        "sha256:" + "b".repeat(64),
                        Map.of())));
        Path lockFile = dir.resolve("jk-lock.toml");
        Files.writeString(dir.resolve("jk.toml"), manifest.formatted("version = 25"));
        LockfileWriter.write(loaderPinned, lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).as("a Java module").isFalse();

        Files.writeString(dir.resolve("jk.toml"), manifest.formatted("kotlin = \"2.4.10\""));
        LockfileWriter.write(loaderPinned, lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();

        LockfileWriter.write(
                loaderPinned.withPlugins(List.of(new Lockfile.PluginEntry(
                        "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable",
                        "2.4.10",
                        "sha256:" + "a".repeat(64)))),
                lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();
    }

    /** A declared Kotlin compiler plugin is pinned by a digest row; a clean digest without one is stale. */
    @Test
    void a_kotlin_compiler_plugin_without_a_digest_row_is_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name   = "n"
                version = "1"

                [java]
                group  = "g"
                kotlin = "2.4.10"

                [[java.kotlin-plugins]]
                coordinate = "org.jetbrains.kotlin:kotlin-serialization-compiler-plugin-embeddable"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();

        String ga = "org.jetbrains.kotlin:kotlin-serialization-compiler-plugin-embeddable";
        LockfileWriter.write(
                Lockfile.empty("test").withPlugins(List.of(Lockfile.PluginEntry.versionOnly(ga, "2.4.10"))), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile))
                .as("a row without a digest pins no bytes")
                .isTrue();

        LockfileWriter.write(
                Lockfile.empty("test")
                        .withPlugins(List.of(new Lockfile.PluginEntry(ga, "2.4.10", "sha256:" + "a".repeat(64)))),
                lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();
    }

    /**
     * A rule pack the root jk-guards.toml extends is pinned by a digest row at the version it names;
     * an edited version, or a row without a digest (0.51.1 wrote first-party packs that way), is a
     * stale lock, so the next build relocks instead of reading the old version's unpacked rules.
     */
    @Test
    void a_rule_pack_without_a_digest_row_at_its_declared_version_is_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name   = "n"
                version = "1"

                [java]
                group  = "g"
                """);
        Path rules = dir.resolve("jk-guards.toml");
        Files.writeString(rules, "[guards]\nextends = [\"cc.jumpkick.guards:library:0.51.1\"]\n");
        String ga = "cc.jumpkick.guards:library";
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).as("no row").isTrue();

        LockfileWriter.write(
                Lockfile.empty("test").withPlugins(List.of(Lockfile.PluginEntry.versionOnly(ga, "0.51.1"))), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile))
                .as("a row without a digest pins no bytes")
                .isTrue();

        LockfileWriter.write(
                Lockfile.empty("test")
                        .withPlugins(List.of(Lockfile.PluginEntry.fetched(
                                ga, "0.51.1", "sha256:" + "a".repeat(64), "jumpkick+https://jumpkick.build/repo/"))),
                lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).isFalse();

        Files.writeString(rules, "[guards]\nextends = [\"cc.jumpkick.guards:library:0.50.2\"]\n");
        assertThat(LockFreshness.isStale(dir, lockFile))
                .as("the rules file names a version the lock does not pin")
                .isTrue();
    }

    @Test
    void conflicting_native_selectors_are_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "n"
                version = "1"

                [java]
                group   = "g"

                [workspace]
                members = ["a", "b"]
                """);
        Files.createDirectories(dir.resolve("a"));
        Files.createDirectories(dir.resolve("b"));
        Files.writeString(
                dir.resolve("a/jk.toml"), "name = \"a\"\n\n[java.native]\nmetadata-repository = \"=1.1.4\"\n");
        Files.writeString(
                dir.resolve("b/jk.toml"), "name = \"b\"\n\n[java.native]\nmetadata-repository = \"=2.0.0\"\n");
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);

        // Fail closed: the re-lock surfaces LockNativePin's conflict message.
        assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
    }

    /**
     * The lock chooses a Gradle module's runtime variant for the lowest {@code java} its modules
     * declare, so lowering one member's {@code java} must stale it: the digest reads every member's
     * bytes, and a same-length edit ({@code 25} to {@code 17}) is not hidden by the digest's memo.
     */
    @Test
    void lowering_a_members_java_stales_the_workspace_lock(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "n"
                version = "1"

                [java]
                group   = "g"
                version = 25

                [workspace]
                members = ["a", "b"]
                """);
        Files.createDirectories(dir.resolve("a"));
        Files.createDirectories(dir.resolve("b"));
        Path member = Files.writeString(dir.resolve("a/jk.toml"), "name = \"a\"\n\n[java]\nversion = 25\n");
        Files.writeString(dir.resolve("b/jk.toml"), "name = \"b\"\n");
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile);
        assertThat(LockFreshness.staleReason(dir, lockFile)).isNull();

        Files.writeString(member, "name = \"a\"\n\n[java]\nversion = 17\n");

        assertThat(LockFreshness.staleReason(dir, lockFile)).isEqualTo(LockFreshness.STALE);
    }

    /**
     * A closure an active plugin resolves for the lock ([java.quarkus] resolves its extensions'
     * deployment closures) is pinned by a row per module, stamped by the plugin that answered it:
     * none, one for another module, or one another build of the plugin answered is a stale lock,
     * found without forking the plugin.
     */
    @Test
    void a_lock_closure_without_a_row_for_the_modules_inputs_is_stale(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name   = "n"
                version = "1"

                [java]
                group  = "g"
                version = 25

                [java.quarkus]
                version = "3.40.1"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        // Every other tool [java.quarkus] fetches is pinned, so the closure row is all that is asked.
        List<ToolEntry> tools = List.of(
                ToolEntry.closureOf(
                        Coordinate.parse("io.quarkus:quarkus-bootstrap-core:3.40.1"),
                        List.of(Coordinate.parse("io.quarkus:quarkus-bootstrap-maven-resolver:3.40.1")),
                        "io.quarkus:quarkus-bootstrap-bom:3.40.1",
                        List.of(Coordinate.parse("io.quarkus:quarkus-bootstrap-core:3.40.1"))),
                ToolEntry.single(Coordinate.parse("io.quarkus:quarkus-bootstrap-core:3.40.1"), "1".repeat(64)),
                ToolEntry.single(
                        Coordinate.parse(
                                "io.quarkus.platform:quarkus-bom-quarkus-platform-properties:3.40.1!properties"),
                        "2".repeat(64)));
        Lockfile lock = Lockfile.empty("test").withTools(tools);
        LockfileWriter.write(lock, lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile)).as("no closure row").isTrue();

        var build = JkBuildParser.parse(dir.resolve("jk.toml"));
        Map<Coordinate, String> files =
                Map.of(Coordinate.parse("io.quarkus:quarkus-arc-deployment:3.40.1"), "3".repeat(64));
        List<ToolEntry> withRows = new ArrayList<>(tools);
        for (var closure : PluginContributions.lockClosures(build, dir)) {
            withRows.add(ToolEntry.resolved(
                    closure.resolvedBy(), null, LockClosureStamp.of(closure.manifest()), "5".repeat(64), files));
        }
        LockfileWriter.write(lock.withTools(withRows), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile))
                .as("a row per closure, this plugin's")
                .isFalse();

        List<ToolEntry> otherPlugin = new ArrayList<>(tools);
        for (var closure : PluginContributions.lockClosures(build, dir)) {
            otherPlugin.add(ToolEntry.resolved(closure.resolvedBy(), null, "quarkus 0.9.0", "5".repeat(64), files));
        }
        LockfileWriter.write(lock.withTools(otherPlugin), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile))
                .as("rows another plugin build answered")
                .isTrue();

        List<ToolEntry> otherModule = new ArrayList<>(tools);
        for (var closure : PluginContributions.lockClosures(build, dir)) {
            otherModule.add(ToolEntry.resolved(
                    closure.resolvedBy(), "api", LockClosureStamp.of(closure.manifest()), "5".repeat(64), files));
        }
        LockfileWriter.write(lock.withTools(otherModule), lockFile);
        assertThat(LockFreshness.isStale(dir, lockFile))
                .as("rows for another module")
                .isTrue();
    }

    /**
     * Why a lock is stale is said as it is: a lock whose digest matches jk.toml but that lacks a row
     * a plugin needs names the row, never "jk.toml changed since it was written", which a re-run of
     * jk lock would then seem not to fix.
     */
    @Test
    void a_lock_stale_only_for_a_missing_row_names_the_row(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name   = "n"
                version = "1"

                [java]
                group  = "g"
                version = 25

                [java.quarkus]
                version = "3.40.1"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        LockfileWriter.write(Lockfile.empty("test"), lockFile); // stamped: the digest matches

        assertThat(LockFreshness.staleReason(dir, lockFile))
                .startsWith("jk-lock.toml is stale: it has no [[tool]] row for ")
                .contains("io.quarkus")
                .doesNotContain("jk.toml changed");

        Files.writeString(lockFile, LockfileWriter.render(Lockfile.empty("test").withManifestsSha256("0".repeat(64))));
        assertThat(LockFreshness.staleReason(dir, lockFile)).isEqualTo(LockFreshness.STALE);

        Files.writeString(lockFile, LockfileWriter.render(Lockfile.empty("test")));
        assertThat(LockFreshness.staleReason(dir, lockFile))
                .isEqualTo("jk-lock.toml is stale: it carries no manifests-sha256 stamp");
    }

    @Test
    void isValidDigest_accepts_hex64_only() {
        assertThat(LockFreshness.isValidDigest(null)).isFalse();
        assertThat(LockFreshness.isValidDigest("")).isFalse();
        assertThat(LockFreshness.isValidDigest("abc")).isFalse();
        assertThat(LockFreshness.isValidDigest("0".repeat(64))).isTrue();
        assertThat(LockFreshness.isValidDigest("a".repeat(63) + "G")).isFalse();
        assertThat(LockFreshness.isValidDigest("AbCdEf0123456789".repeat(4))).isTrue();
    }

    /**
     * Within one request the answer is the owner's and is asked once; a lock the request rewrites
     * (a keep-pins re-lock) has a new stamp and is asked again, so a re-locked build reads fresh.
     */
    @Test
    void a_request_asks_once_and_asks_again_after_the_lock_is_rewritten(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "n"
                version = "1"

                [java]
                group = "g"
                """);
        Path lockFile = dir.resolve("jk-lock.toml");
        Files.writeString(lockFile, LockfileWriter.render(Lockfile.empty("test").withManifestsSha256("0".repeat(64))));
        Request.of(1, new IoLedger()).run(() -> {
            try {
                assertThat(LockFreshness.isStale(dir, lockFile)).isTrue();
                assertThat(LockFreshness.isStale(dir, lockFile))
                        .as("the request's answer")
                        .isTrue();
                String live = LockManifestDigest.compute(dir);
                Files.writeString(
                        lockFile, LockfileWriter.render(Lockfile.empty("test").withManifestsSha256(live)));
                Files.setLastModifiedTime(lockFile, FileTime.fromMillis(System.currentTimeMillis() + 5_000));
                assertThat(LockFreshness.isStale(dir, lockFile))
                        .as("re-locked: a new stamp, asked again")
                        .isFalse();
            } finally {
                RequestScope.release();
            }
        });
    }
}
