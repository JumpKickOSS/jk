// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A third-party hello-world table plugin, published to a {@code file://} repository, declared under
 * {@code [java.plugins]} — resolved, SHA-pinned, manifest-extracted, schema-validated,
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
                version = "0.1.0"

                [java]
                group = "com.demo"

                [java.m2]
                integration = false

                [java.install]
                destination = "jk"

                [java.repositories]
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
