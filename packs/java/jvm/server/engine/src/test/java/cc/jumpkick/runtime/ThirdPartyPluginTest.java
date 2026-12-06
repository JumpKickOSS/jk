// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.base.PluginDescriptorOps;
import cc.jumpkick.tool.TrustedPlugins;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A third-party hello-world table plugin, published to a {@code file://} repository, declared under
 * {@code [plugins]} — resolved, SHA-pinned, manifest-extracted, schema-validated,
 * contribution-applied, and its worker code trust-gated end to end.
 *
 * <p>The plugin forks with the SDK floor its consumer's lock carries, so the fixture repository
 * also serves {@code jk-plugin-sdk} and {@code jk-host} at the running jk's version — the jars
 * this checkout's own build packaged — and is declared under the JumpKick repository's name, the
 * one first-party coordinates resolve from; nothing reaches the network. The test needs a prior
 * {@code jk build} for those jars and skips without one.
 */
@Tag("slow")
class ThirdPartyPluginTest {

    private static final String GROUP = "com.example";
    private static final String ARTIFACT = "hello-jk-plugin";

    /**
     * Unique per run: the shared store feeds artifacts by coordinate across test runs, and the
     * fixture jar's bytes differ every publish (jar entry timestamps) — a fixed version would
     * make a later run fetch the previous run's jar and fail the SHA pin.
     */
    private static final String VERSION = "1.0." + System.currentTimeMillis();

    private static final String MANIFEST = """
            [plugin]
            id      = "hello"
            table   = "hello"
            version = "1.0.0"

            [schema]
            greeting = { type = "string", default = "hi" }
            token    = { type = "string", secret = true }

            [[contribute.compiler-args]]
            javac = ["-Averbose.greeting=${config.greeting}"]

            [code]
            protocol-prefix = "##HELLO:"
            """;

    private static final String MAIN = """
            import java.nio.file.*;
            public final class HelloPluginMain {
                public static void main(String[] args) throws Exception {
                    String spec = Files.readString(Path.of(args[0]));
                    if (spec.contains("\\"op\\":\\"describe\\"")) {
                        System.out.println("##HELLO:{\\"t\\":\\"command\\",\\"name\\":\\"hello\\",\\"description\\":\\"Say hello\\"}");
                    } else if (spec.contains("--crash")) {
                        throw new IllegalStateException("hello worker cannot start: no greeting");
                    } else if (spec.contains("\\"op\\":\\"command\\"")) {
                        System.out.println("##HELLO:{\\"t\\":\\"command-out\\",\\"line\\":\\"hello from the plugin worker\\"}");
                        String secret = "{\\"t\\":\\"secret\\",\\"key\\":\\"token\\",\\"value\\":\\"sesame\\"}";
                        String said = spec.contains(secret) ? "the token arrived" : "no token";
                        System.out.println("##HELLO:{\\"t\\":\\"command-out\\",\\"line\\":\\"" + said + "\\"}");
                    }
                }
            }
            """;

    @AfterEach
    void clearSeam() {
        System.clearProperty("jk.trust.state.dir");
    }

    @Test
    void hello_world_plugin_runs_from_a_published_coordinate(@TempDir Path tmp) throws Exception {
        Path repo = publishFixture(tmp.resolve("repo"));
        ThirdPartyPluginFixture.publishSdkFloor(repo);
        Path cache = tmp.resolve("cache");
        Path project = Files.createDirectories(tmp.resolve("proj"));
        Path stateDir = Files.createDirectories(tmp.resolve("state"));
        System.setProperty("jk.trust.state.dir", stateDir.toString());

        Path jar = repo.resolve(GROUP.replace('.', '/'))
                .resolve(ARTIFACT)
                .resolve(VERSION)
                .resolve(ARTIFACT + "-" + VERSION + ".jar");
        String hex = Hashing.sha256Hex(jar);

        Files.writeString(project.resolve("jk.toml"), """
                name = "demo"
                group = "com.demo"
                version = "0.1.0"

                # Keep the fixture jar+pom under repos/<name>/ (not ~/.m2) so worker launch
                # finds a sibling POM next to the jar.
                [m2]
                integration = false

                [install]
                destination = "jk"

                # The fixture stands in for the JumpKick repository, so the SDK floor's first-party
                # coordinates resolve from it too.
                [repositories]
                jumpkick = "%s"

                [plugins]
                hello = { group = "%s", name = "%s", version = "%s", sha256 = "%s" }

                [hello]
                greeting = "yo"
                token = "sesame"
                """.formatted(repo.toUri(), GROUP, ARTIFACT, VERSION, hex));

        // 1. Pre-lock: the declaration is unresolved — the parse stays soft, no config yet.
        JkBuild build = JkBuildParser.parse(project.resolve("jk.toml"));
        assertThat(build.pluginConfig("hello")).isEmpty();
        assertThat(build.plugins().getFirst().sha256()).isEqualTo(hex);

        // 2. Lock: resolve the coordinate exactly as lock-plugins does — fetch, SHA-pin, extract.
        // JkStores.cas, not new Cas(cache): the engine reads plugin jars through the shared
        // store root, so the fetch must land there too or ensureMaterialized sees no jar.
        // JkStores.cas ignores the temp cache path and uses the ambient product store (same
        // root PluginDescriptorOps.ensureMaterialized reads). Fetch into that store, then put the
        // jar into the CAS blob pool — matching SyncPlans.syncPlugins.
        Cas cas = JkStores.storeCas();
        RepoGroup repos = RepoGroupBuilder.buildFor(build, null, cas);
        Coordinate jarCoord = Coordinate.of(GROUP, ARTIFACT, VERSION);
        var fetched = repos.tryFetchArtifact(jarCoord).orElseThrow();
        assertThat(fetched.fetched().sha256()).isEqualTo(hex);
        // Sibling POM is required for worker classpath reconstruction.
        repos.tryFetchArtifact(new Coordinate(GROUP, ARTIFACT, VERSION, null, "pom"))
                .orElseThrow();
        cas.putFile(fetched.fetched().cachePath(), hex);
        var entry = new Lockfile.PluginEntry(
                GROUP + ":" + ARTIFACT, VERSION, "sha256:" + fetched.fetched().sha256());
        // The SDK floor the plugin forks with rides in the consumer's lock as plugin-scoped rows;
        // the manifest names no sdk, so the floor is the running jk's and the lock notes it.
        List<String> notes = new ArrayList<>();
        List<Lockfile.Artifact> sdkRows =
                PluginSdkFloor.rows(repos, build.plugins().getFirst(), null, notes::add);
        assertThat(sdkRows).extracting(Lockfile.Artifact::version).containsOnly(JkVersion.VERSION);
        assertThat(notes).singleElement().asString().contains("declares no SDK version");
        LockfileWriter.write(
                PluginSdkFloor.withRows(
                        new Lockfile(
                                Lockfile.CURRENT_VERSION,
                                "test",
                                Lockfile.RESOLUTION_ALGORITHM,
                                null,
                                null,
                                List.of(),
                                List.of(entry)),
                        sdkRows),
                project.resolve("jk-lock.toml"));
        assertThat(PluginDescriptorOps.ensureMaterialized(project, cache)).isTrue();

        // 3. Re-parse: the table validates against the extracted schema; the contribution applies.
        build = JkBuildParser.reparse(project.resolve("jk.toml"));
        assertThat(build.pluginConfig("hello")).isPresent();
        assertThat(build.pluginConfig("hello").orElseThrow().string("greeting")).isEqualTo("yo");
        assertThat(PluginContributions.javacArgs(build, project, Set.of())).contains("-Averbose.greeting=yo");

        // 3b. With the plugin resolved, a genuinely unowned table is the plan's hard error.
        Files.writeString(
                project.resolve("jk.toml"), Files.readString(project.resolve("jk.toml")) + "\n[bogus]\nx = 1\n");
        assertThatThrownBy(() -> JkBuildParser.reparse(project.resolve("jk.toml")))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[bogus]: no installed plugin reads this table");
        Files.writeString(
                project.resolve("jk.toml"),
                Files.readString(project.resolve("jk.toml")).replace("\n[bogus]\nx = 1\n", ""));
        build = JkBuildParser.reparse(project.resolve("jk.toml"));

        // 4. Untrusted: the engine refuses to fork the worker, naming the remedy.
        var active = ActivePlugins.of(build, project).getFirst();
        Path spec = Files.writeString(tmp.resolve("noop.spec"), "{\"t\":\"op\",\"op\":\"describe\"}\n");
        assertThatThrownBy(() -> PluginBuild.runWorker(active, cache, spec, WorkerEnv.strict(), null))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("not trusted")
                .hasMessageContaining("jk trust plugin " + PluginBuild.trustKey(requireNonNull(active.declaration())));

        // 5. Trusted: describe answers, and the command runs through the real command machinery,
        // its plugin's secret on the spec it reads.
        TrustedPlugins.load(stateDir).add(PluginBuild.trustKey(requireNonNull(active.declaration())));
        var report = PluginCommands.run(project, cache, "hello", List.of());
        assertThat(report.error()).isNull();
        assertThat(report.exit()).isZero();
        assertThat(report.output()).containsExactly("hello from the plugin worker", "the token arrived");

        // 6. A worker that dies before it speaks the protocol fails the command with its stderr.
        var crashed = PluginCommands.run(project, cache, "hello", List.of("--crash"));
        assertThat(crashed.found()).isTrue();
        assertThat(crashed.exit()).isEqualTo(1);
        assertThat(crashed.error())
                .contains("plugin worker hello failed (exit 1)")
                .contains("java.lang.IllegalStateException: hello worker cannot start: no greeting");
    }

    /**
     * Pin-is-law for the plugin sync path: the pinned fetch overload never serves a warm hit that
     * disagrees with the pin, and when the remote itself serves different bytes it fails closed —
     * a {@link MavenRepo.ChecksumMismatchException} naming the pin and the true digest — before
     * any byte reaches a store. The refusal poisons nothing: the right pin still answers.
     */
    @Test
    void pinned_fetch_refuses_bytes_that_disagree_with_the_lock_pin(@TempDir Path tmp) throws Exception {
        // Distinct version: JkStores.cas ignores its argument and serves the ambient shared store,
        // so sharing VERSION with the end-to-end test would cross-feed its coordinate a jar this
        // test fetched without the sibling POM.
        String version = VERSION + "1";
        Path repo = publishFixture(tmp.resolve("repo"), version);
        Path jar = repo.resolve(GROUP.replace('.', '/'))
                .resolve(ARTIFACT)
                .resolve(version)
                .resolve(ARTIFACT + "-" + version + ".jar");
        String hex = Hashing.sha256Hex(jar);

        Files.writeString(tmp.resolve("jk.toml"), """
                name = "demo"
                group = "com.demo"
                version = "0.1.0"

                [m2]
                integration = false

                [install]
                destination = "jk"

                [repositories]
                fixture = "%s"
                """.formatted(repo.toUri()));
        JkBuild build = JkBuildParser.parse(tmp.resolve("jk.toml"));
        Cas cas = JkStores.storeCas();
        RepoGroup repos = RepoGroupBuilder.buildFor(build, null, cas);
        Coordinate coord = Coordinate.of(GROUP, ARTIFACT, version);

        // Matching pin: cold then warm, both return bytes hashing to the pin.
        assertThat(repos.tryFetchArtifact(coord, hex).orElseThrow().fetched().sha256())
                .isEqualToIgnoringCase(hex);
        assertThat(repos.tryFetchArtifact(coord, hex).orElseThrow().fetched().sha256())
                .isEqualToIgnoringCase(hex);

        // A pin the remote cannot satisfy: the warm mirror hit is not blessed into the answer, and
        // the re-fetched bytes, whose true digest disagrees with the pin, are refused outright —
        // the bytes syncPlugins must never putFile are never handed to it.
        String wrongPin = "0".repeat(64);
        assertThatThrownBy(() -> repos.tryFetchArtifact(coord, wrongPin))
                .isInstanceOf(MavenRepo.ChecksumMismatchException.class)
                .hasMessageContaining(wrongPin)
                .hasMessageContaining(hex);

        // The refusal left no memo behind: the right pin still answers with the right bytes.
        assertThat(repos.tryFetchArtifact(coord, hex).orElseThrow().fetched().sha256())
                .isEqualToIgnoringCase(hex);
    }

    /** Compile the fixture main, jar it with the manifest, publish to a Maven-layout dir. */
    private static Path publishFixture(Path repo) throws Exception {
        return publishFixture(repo, VERSION);
    }

    private static Path publishFixture(Path repo, String version) throws Exception {
        return ThirdPartyPluginFixture.publish(repo, GROUP, ARTIFACT, version, "HelloPluginMain", MAIN, MANIFEST);
    }
}
