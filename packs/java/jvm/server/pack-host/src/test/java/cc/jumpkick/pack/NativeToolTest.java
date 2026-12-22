// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.GraalLauncher;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The native-image launcher is found in the caller's environment, whichever process plans the image. */
class NativeToolTest {

    @TempDir
    Path dir;

    private final Set<String> reads = new TreeSet<>();

    @Test
    void theCallersGraalvmHomeSuppliesTheLauncher() throws Exception {
        Path graal = graal("graal", "one");
        NativeTool.Found found = NativeTool.find(jdk(), Map.of("GRAALVM_HOME", graal.toString(), "PATH", ""), reads);
        assertThat(found.launcher()).isEqualTo(launcher(graal));
    }

    @Test
    void theCallersPathSuppliesTheLauncher() throws Exception {
        Path graal = graal("graal", "one");
        NativeTool.Found found =
                NativeTool.find(jdk(), Map.of("PATH", graal.resolve("bin").toString()), reads);
        assertThat(found.launcher()).isEqualTo(launcher(graal));
    }

    @Test
    void theMembersOwnGraalComesFirst() throws Exception {
        Path own = graal("own", "one");
        Path other = graal("other", "two");
        assertThat(NativeTool.find(own, Map.of("GRAALVM_HOME", other.toString()), reads)
                        .launcher())
                .isEqualTo(launcher(own));
    }

    @Test
    void withNoneTheErrorNamesTheHomesAndCommandsThatInstallOne() throws Exception {
        Path jdk = jdk();
        Path wrong = Files.createDirectories(dir.resolve("wrong"));
        assertThatThrownBy(() -> NativeTool.find(jdk, Map.of("GRAALVM_HOME", wrong.toString(), "PATH", ""), reads))
                .isInstanceOf(IOException.class)
                .hasMessageContaining(jdk.toString())
                .hasMessageContaining(wrong.toString())
                .hasMessageContaining("jk toolchain install jdk \"=graalvm-ce-25\"");
        assertThat(reads)
                .as("a GraalVM put where the search looked must plan the image again")
                .anyMatch(r -> r.startsWith(wrong.toString()));
    }

    @Test
    void anotherGraalvmIsAnotherImage() throws Exception {
        Path graal = graal("graal", "one");
        Map<String, String> env = Map.of("GRAALVM_HOME", graal.toString());
        String before = NativeTool.find(jdk(), env, reads).identity();
        assertThat(reads).contains(graal.resolve("release").toRealPath().toString());
        Files.writeString(graal.resolve("release"), "two");
        assertThat(NativeTool.find(jdk(), env, reads).identity()).isNotEqualTo(before);
    }

    private Path jdk() throws IOException {
        return Files.createDirectories(dir.resolve("temurin"));
    }

    private Path graal(String name, String release) throws IOException {
        Path home = dir.resolve(name);
        Files.createDirectories(home.resolve("bin"));
        Files.writeString(home.resolve("release"), release);
        Path launcher = Files.writeString(launcher(home), "#!/bin/sh\n");
        launcher.toFile().setExecutable(true);
        return home;
    }

    private static Path launcher(Path home) {
        return home.resolve("bin").resolve(GraalLauncher.filenames().getFirst());
    }
}
