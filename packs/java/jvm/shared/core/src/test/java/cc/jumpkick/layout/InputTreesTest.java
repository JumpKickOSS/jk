// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.StatIdentity;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A request's snapshot of its input trees: what is walked once, what is asked live, and what is unknown. */
class InputTreesTest {

    @TempDir
    Path dir;

    private Path src;

    @BeforeEach
    void aSourceTree() throws Exception {
        src = Files.createDirectories(dir.resolve("src/main/java"));
        Files.writeString(src.resolve("A.java"), "class A {}");
        PathUtil.resetWalks();
    }

    @AfterEach
    void clear() {
        PathUtil.resetWalks();
    }

    @Test
    void a_nested_root_is_answered_from_the_walk_that_covers_it() throws Exception {
        Files.writeString(
                Files.createDirectories(dir.resolve("src/main/resources")).resolve("x.txt"), "x");
        inRequest(() -> {
            assertThat(InputTrees.of(dir.resolve("src"))).isInstanceOf(InputTrees.Listing.class);
            assertThat(InputTrees.of(src).withExtension(".java")).containsExactly(src.resolve("A.java"));
            assertThat(InputTrees.of(src).withExtension(".txt"))
                    .as("the prefix holds its own files alone")
                    .isEmpty();
            assertThat(PathUtil.walks()).isEqualTo(1);
        });
    }

    @Test
    void a_root_outside_the_covering_walk_is_walked_for_itself() throws Exception {
        Path overlay = Files.createDirectories(dir.resolve("overlay"));
        Files.writeString(overlay.resolve("B.java"), "class B {}");
        inRequest(() -> {
            assertThat(InputTrees.of(dir.resolve("src")).withExtension(".java")).containsExactly(src.resolve("A.java"));
            assertThat(InputTrees.of(overlay).withExtension(".java")).containsExactly(overlay.resolve("B.java"));
            assertThat(InputTrees.of(overlay).withExtension(".java")).hasSize(1);
            assertThat(PathUtil.walks()).isEqualTo(2);
        });
    }

    /** With no request there is nothing that ends, so nothing is kept and each ask reads the disk. */
    @Test
    void off_a_request_every_ask_is_live() throws Exception {
        assertThat(InputTrees.of(src)).isInstanceOf(InputTrees.Overflow.class);
        assertThat(InputTrees.of(src).withExtension(".java")).hasSize(1);
        Files.writeString(src.resolve("B.java"), "class B {}");
        assertThat(InputTrees.of(src).withExtension(".java")).hasSize(2);
    }

    /**
     * A subdirectory this process cannot open makes the tree unknown, not empty: a retained listing
     * would answer "no files" for the whole request.
     */
    @Test
    void an_unopenable_subdirectory_is_never_a_covering_listing_with_a_hole() throws Exception {
        assumeTrue(!Os.isWindows(), "POSIX permissions");
        Files.setPosixFilePermissions(src, PosixFilePermissions.fromString("---------"));
        try {
            assumeTrue(!Files.isReadable(src), "not running as root");
            inRequest(() -> assertThat(InputTrees.of(dir.resolve("src"))).isInstanceOf(InputTrees.Overflow.class));
        } finally {
            Files.setPosixFilePermissions(src, PosixFilePermissions.fromString("rwxr-xr-x"));
        }
    }

    /** Build output is the request's own writing: a root under {@code target/} is walked at every ask. */
    @Test
    void a_root_under_build_output_is_never_retained() throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"w\"\n");
        Path generated = Files.createDirectories(dir.resolve("target/generated/ksp/java"));
        Files.writeString(generated.resolve("Gen.java"), "class Gen {}");
        inRequest(() -> {
            InputTrees.Snapshot snapshot = InputTrees.of(generated);
            assertThat(snapshot.withExtension(".java")).hasSize(1);
            Files.writeString(generated.resolve("Gen2.java"), "class Gen2 {}");
            assertThat(snapshot.withExtension(".java"))
                    .as("the same question at a later step has a new answer")
                    .hasSize(2);
        });
    }

    /**
     * The manifest anchors the rule: a package named {@code target} under {@code src/} is the
     * user's input.
     */
    @Test
    void a_directory_merely_named_target_is_not_build_output() throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"w\"\n");
        assertThat(InputTrees.isBuildOutput(dir.resolve("target/classes/main"))).isTrue();
        assertThat(InputTrees.isBuildOutput(src.resolve("com/acme/target"))).isFalse();
        assertThat(InputTrees.isBuildOutput(dir.resolve("src/target-practice/x")))
                .isFalse();
        assertThat(InputTrees.isBuildOutput(Path.of("/target/x")))
                .as("a root-level target has no owner")
                .isFalse();
    }

    @Test
    void a_listed_file_carries_the_identity_of_its_stat() throws Exception {
        inRequest(() -> {
            InputTrees.Listing listing = (InputTrees.Listing) InputTrees.of(src);
            assertThat(listing.files()).hasSize(1);
            InputTrees.FileRef ref = listing.files().getFirst();
            assertThat(ref.name()).isEqualTo("A.java");
            assertThat(ref.identity()).isEqualTo(StatIdentity.of(src.resolve("A.java")));
        });
    }

    /** Threads a request starts carry it, and so share its one table. */
    @Test
    void concurrent_asks_for_one_root_walk_once() throws Exception {
        for (int i = 0; i < 19; i++) Files.writeString(src.resolve("B" + i + ".java"), "class B" + i + " {}");
        inRequest(() -> {
            AtomicInteger full = new AtomicInteger();
            CountDownLatch go = new CountDownLatch(1);
            Thread[] threads = new Thread[8];
            for (int t = 0; t < threads.length; t++) {
                threads[t] = SessionContext.startPlatform("jk-input-trees-test", () -> {
                    try {
                        go.await();
                    } catch (InterruptedException e) {
                        throw new IllegalStateException(e);
                    }
                    for (int i = 0; i < 25; i++) {
                        if (InputTrees.of(src).withExtension(".java").size() == 20) full.incrementAndGet();
                    }
                });
            }
            go.countDown();
            for (Thread t : threads) t.join();
            assertThat(full).as("every ask on every thread saw every file").hasValue(8 * 25);
            assertThat(PathUtil.walks()).isEqualTo(1);
        });
    }

    @Test
    void a_directory_s_children_are_listed_once_per_request() throws Exception {
        Files.createDirectories(dir.resolve("integration"));
        inRequest(() -> {
            assertThat(InputTrees.childDirectoryNames(dir)).containsExactlyInAnyOrder("src", "integration");
            Files.createDirectories(dir.resolve("late"));
            assertThat(InputTrees.childDirectoryNames(dir)).containsExactlyInAnyOrder("src", "integration");
        });
        assertThat(InputTrees.childDirectoryNames(dir)).contains("late");
        assertThat(InputTrees.childDirectoryNames(dir.resolve("absent"))).isEqualTo(List.of());
    }

    private static void inRequest(Request.Action<Exception> body) throws Exception {
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger).run(() -> {
            try {
                body.run();
            } finally {
                RequestScope.release(ledger);
            }
        });
    }
}
