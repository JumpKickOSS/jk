// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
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

    /**
     * A plugin's tool, named by its path in the store: a jar by its content, a closure or an unpacked
     * archive by the files that say it is whole, never by its directory, which each use stamps.
     */
    @Test
    void aToolThePlanNamesByItsPathIsReported() throws Exception {
        Path jar = Files.writeString(dir.resolve("tool.jar"), "tool");
        Path closure = Files.createDirectories(dir.resolve("closure"));
        Path listed = Files.writeString(closure.resolve("a.jar"), "a");
        Path listing = Files.writeString(closure.resolve(".closure"), "a.jar\n");
        Path unpacked = Files.createDirectories(dir.resolve("unpacked"));
        Path mark = Files.writeString(unpacked.resolve(".jk-unpacked"), "a.zip\n");
        Path unmarked = Files.createDirectories(dir.resolve("unmarked"));
        Planner.Picked picked = new Planner.Picked(TestPick.of(Map.of()), new ArrayList<>());

        assertThat(picked.readTool(jar)).isEqualTo(Hashing.sha256Hex(jar));
        for (Path tool : new Path[] {closure, unpacked, unmarked}) picked.readTool(tool);

        assertThat(picked.readDigests)
                .containsOnly(
                        Map.entry(jar.toString(), "sha256:" + Hashing.sha256Hex(jar)),
                        Map.entry(listing.toString(), "sha256:" + Hashing.sha256Hex(listing)),
                        Map.entry(listed.toString(), "sha256:" + Hashing.sha256Hex(listed)),
                        Map.entry(mark.toString(), "sha256:" + Hashing.sha256Hex(mark)));
        assertThat(picked.readFiles).isEqualTo(picked.readDigests.keySet());
        assertThat(picked.readListings).containsExactly(unmarked.toString());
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

    /** Planners that want one compiler at once resolve it once, and another's does not wait for it. */
    @Test
    void aToolAskedForAtOnceIsResolvedOnce() throws Exception {
        Langs.Tool t = tool(dir.resolve("once.jar"));
        AtomicInteger resolved = new AtomicInteger();
        CountDownLatch other = new CountDownLatch(1);
        try (ExecutorService planners = Executors.newFixedThreadPool(5)) {
            List<Future<Langs.Tool>> answers = new ArrayList<>();
            for (int i = 0; i < 4; i++) {
                answers.add(planners.submit(() -> Langs.once("test-once@1", () -> {
                    resolved.incrementAndGet();
                    if (!other.await(60, TimeUnit.SECONDS)) throw new IOException("the other key waited");
                    return t;
                })));
            }
            planners.submit(() -> Langs.once("test-once@2", () -> {
                        other.countDown();
                        return t;
                    }))
                    .get(60, TimeUnit.SECONDS);
            for (Future<Langs.Tool> a : answers)
                assertThat(a.get(60, TimeUnit.SECONDS)).isSameAs(t);
        } finally {
            Langs.TOOLS.remove("test-once@1");
            Langs.TOOLS.remove("test-once@2");
        }
        assertThat(resolved).hasValue(1);
    }
}
