// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A compiler's closure that a worker's spec names is read by the plan: jkd's plan cache keeps the
 * plan only while each jar is there and holds what the plan hashed into the compile's key, and the
 * host's own memo of the closure drops it once a jar is gone, so a closure the store lost (its
 * collector, a person's rm) is resolved again rather than handed to a worker that cannot load it.
 */
class LangsToolReadsTest {

    @TempDir
    Path dir;

    private Langs.Tool tool(Path... jars) throws Exception {
        Map<Path, String> shas = new LinkedHashMap<>();
        for (Path jar : jars) {
            Files.writeString(jar, jar.getFileName().toString(), StandardCharsets.UTF_8);
            shas.put(jar, Hashing.sha256Hex(jar));
        }
        return new Langs.Tool("1.0", List.of(jars), List.of(jars[jars.length - 1]), Map.of(), "digest", shas);
    }

    @Test
    void theClosureIsReadWithTheContentItWasKeyedBy() throws Exception {
        Path compiler = dir.resolve("compiler.jar"), library = dir.resolve("library.jar");
        Langs.Tool t = tool(compiler, library);
        Planner.Picked picked = new Planner.Picked(TestPick.of(Map.of()), new ArrayList<>());

        Langs.read(t, picked);

        assertThat(picked.readFiles).containsExactlyInAnyOrder(compiler.toString(), library.toString());
        assertThat(picked.readDigests)
                .containsOnly(
                        Map.entry(compiler.toString(), "sha256:" + Hashing.sha256Hex(compiler)),
                        Map.entry(library.toString(), "sha256:" + Hashing.sha256Hex(library)));
    }

    @Test
    void aClosureWithAJarGoneIsNotServedFromTheMemo() throws Exception {
        Path compiler = dir.resolve("compiler.jar"), bridge = dir.resolve("bridge.jar");
        Langs.Tool t = tool(compiler, bridge);
        String key = "test@" + dir;
        Langs.TOOLS.put(key, t);
        try {
            assertThat(Langs.held(key)).isSameAs(t);
            Files.delete(bridge);
            assertThat(Langs.held(key)).isNull();
            assertThat(Langs.TOOLS).doesNotContainKey(key);
        } finally {
            Langs.TOOLS.remove(key);
        }
    }
}
