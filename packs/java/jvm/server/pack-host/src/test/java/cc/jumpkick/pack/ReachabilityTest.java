// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import java.nio.file.Path;
import java.util.List;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/** An entry of the metadata repository that overrides a module has native-image leave the module's own out. */
class ReachabilityTest {

    @Test
    void anOverriddenJarsOwnConfigurationIsLeftOut() {
        List<String> args = Reachability.excluded(
                List.of(
                        new ReachabilityMetadata.Config("io.netty", "netty-codec-http2", null, true),
                        new ReachabilityMetadata.Config("io.netty", "netty-common", Path.of("common"), false)),
                List.of(
                        pkg("maven:io.netty:netty-common", "netty-common-4.2.20.Final.jar"),
                        pkg("maven:io.netty:netty-codec-http2", "netty-codec-http2-4.2.20.Final.jar"),
                        pkg("maven:io.netty:netty-codec-http2-extra", "netty-codec-http2-extra-1.jar")));

        assertThat(args).hasSize(3).startsWith("--exclude-config").endsWith("/META-INF/native-image/");
        Pattern jar = Pattern.compile(args.get(1));
        assertThat(jar.matcher("/var/jk/exec/7/netty-codec-http2-4.2.20.Final.jar")
                        .find())
                .isTrue();
        assertThat(jar.matcher("C:\\jk\\exec\\7\\netty-codec-http2-4.2.20.Final.jar")
                        .find())
                .isTrue();
        assertThat(jar.matcher("/var/jk/exec/7/netty-common-4.2.20.Final.jar").find())
                .isFalse();
    }

    /** A workspace's lock holds every member's rows: an image asks for its own packages' metadata alone. */
    @Test
    void onlyTheMembersOwnPackagesAreAskedFor() {
        String own = "a".repeat(64);
        Lockfile lock = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.74.0"
                resolution-algorithm = "pubgrub-v1"

                [[artifact]]
                name = "io.netty:netty-common"
                version = "4.2.20.Final"
                source = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%s"
                scopes = ["main"]

                [[artifact]]
                name = "org.postgresql:postgresql"
                version = "42.7.8"
                source = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:%s"
                scopes = ["main"]
                """.formatted(own, "b".repeat(64)));
        Resolutions.Pkg netty = new Resolutions.Pkg(
                "maven:io.netty:netty-common", "4.2.20.Final", "central", "n.jar", null, null, "sha256:" + own, 1);
        assertThat(Reachability.own(lock, List.of(netty)))
                .extracting(Lockfile.Artifact::name)
                .containsExactly("io.netty:netty-common");
    }

    private static Resolutions.Pkg pkg(String id, String file) {
        return new Resolutions.Pkg(id, "4.2.20.Final", "central", file, null, null, "sha256:0", 1);
    }
}
