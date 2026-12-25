// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.DownloadSlots;
import cc.jumpkick.run.JkThreads;
import java.io.IOException;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executor;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * The materialize fan-out is bounded: however many rows a lock has, only {@link
 * DownloadSlots#width()} of them are being assembled at once, and the rows still come back in
 * declaration order with one progress tick each.
 */
class ArtifactMaterializerTest {

    @Test
    void rows_in_flight_never_exceed_the_download_slots() throws Exception {
        int rows = DownloadSlots.width() * 4;
        AtomicInteger inFlight = new AtomicInteger();
        AtomicInteger peak = new AtomicInteger();
        ArtifactMaterializer.RowAssembler assembler = (mod, tags, abort) -> {
            int now = inFlight.incrementAndGet();
            peak.accumulateAndGet(now, Math::max);
            try {
                // Long enough for every submitted task to be running at once when nothing bounds them.
                Thread.sleep(20);
            } finally {
                inFlight.decrementAndGet();
            }
            return row(mod);
        };
        List<String> ticked = new CopyOnWriteArrayList<>();
        LockProgress progress = new LockProgress(new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {
                ticked.add(module);
            }
        });

        var ordered = ordered(rows);
        var tags = tags(rows);

        List<Lockfile.Artifact> out = new ArtifactMaterializer(assembler, progress).materialize(ordered, tags);

        assertThat(peak.get())
                .as("rows being assembled at once")
                .isLessThanOrEqualTo(DownloadSlots.width())
                .isGreaterThan(1);
        assertThat(out).extracting(Lockfile.Artifact::name).containsExactly(names(rows));
        assertThat(ticked).hasSize(rows);
    }

    @Test
    void row_tasks_alive_at_once_never_exceed_the_download_slots() throws Exception {
        // Counted from submission until the thread unwinds. The slot is returned first, so a
        // wave that finishes together overlaps the next one: two widths, not one task per row.
        int rows = DownloadSlots.width() * 4;
        AtomicInteger alive = new AtomicInteger();
        AtomicInteger peakAlive = new AtomicInteger();
        Executor counting = task -> {
            peakAlive.accumulateAndGet(alive.incrementAndGet(), Math::max);
            JkThreads.platform().execute(() -> {
                try {
                    task.run();
                } finally {
                    alive.decrementAndGet();
                }
            });
        };
        ArtifactMaterializer.RowAssembler assembler = (mod, tags, abort) -> {
            Thread.sleep(10);
            return row(mod);
        };
        LockProgress progress = silent();
        var ordered = ordered(rows);
        var tags = tags(rows);

        List<Lockfile.Artifact> out =
                new ArtifactMaterializer(assembler, progress, counting).materialize(ordered, tags);

        assertThat(peakAlive.get())
                .as("a finishing wave releases its slots before those threads unwind, so the next"
                        + " wave can be submitted while the previous one is still counted")
                .isLessThanOrEqualTo(2 * DownloadSlots.width())
                .isGreaterThan(1);
        assertThat(out).extracting(Lockfile.Artifact::name).containsExactly(names(rows));
    }

    @Test
    void locks_side_by_side_share_the_download_slots() throws Exception {
        int rows = DownloadSlots.width() * 2;
        AtomicInteger alive = new AtomicInteger();
        AtomicInteger peak = new AtomicInteger();
        ArtifactMaterializer.RowAssembler assembler = (mod, tags, abort) -> {
            peak.accumulateAndGet(alive.incrementAndGet(), Math::max);
            try {
                Thread.sleep(10);
            } finally {
                alive.decrementAndGet();
            }
            return row(mod);
        };
        var ordered = ordered(rows);
        var tags = tags(rows);
        List<Future<List<Lockfile.Artifact>>> locks = new ArrayList<>();
        for (int i = 0; i < 4; i++) {
            LockProgress progress = silent();
            locks.add(JkThreads.platform()
                    .submit(() -> new ArtifactMaterializer(assembler, progress).materialize(ordered, tags)));
        }

        for (Future<List<Lockfile.Artifact>> lock : locks) {
            assertThat(lock.get(60, TimeUnit.SECONDS))
                    .extracting(Lockfile.Artifact::name)
                    .containsExactly(names(rows));
        }
        assertThat(peak.get()).isLessThanOrEqualTo(DownloadSlots.width());
    }

    @Test
    void a_failed_row_gives_its_slot_back_and_fails_the_lock() {
        var ordered = ordered(DownloadSlots.width() * 2);
        var tags = tags(DownloadSlots.width() * 2);
        ArtifactMaterializer.RowAssembler failing = (mod, t, abort) -> {
            throw new IOException("no such file");
        };
        LockProgress progress = silent();

        // More failing locks than there are slots: one lost per lock would leave the last waiting.
        for (int i = 0; i <= DownloadSlots.width(); i++) {
            assertThatThrownBy(() -> new ArtifactMaterializer(failing, progress).materialize(ordered, tags))
                    .hasMessageContaining("no such file");
        }
    }

    /** One lock's slow row does not hold back its other rows once another lock gives its slots back. */
    @Test
    void a_slot_another_lock_frees_starts_a_row_beside_a_slow_one() throws Exception {
        int rows = 3;
        CountDownLatch slowRuns = new CountDownLatch(1);
        CountDownLatch endSlow = new CountDownLatch(1);
        CountDownLatch othersRan = new CountDownLatch(rows - 1);
        ArtifactMaterializer.RowAssembler assembler = (mod, tags, abort) -> {
            if (mod.module().equals("com.example:lib0")) {
                slowRuns.countDown();
                endSlow.await();
            } else {
                othersRan.countDown();
            }
            return row(mod);
        };
        // The other lock: every slot but the one the slow row takes.
        int held = DownloadSlots.width() - 1;
        for (int i = 0; i < held; i++) DownloadSlots.acquire();
        Future<List<Lockfile.Artifact>> lock;
        try {
            lock = JkThreads.platform()
                    .submit(() -> new ArtifactMaterializer(assembler, silent()).materialize(ordered(rows), tags(rows)));
            assertThat(slowRuns.await(20, TimeUnit.SECONDS)).isTrue();
            // Long enough that the lock has looked for a second slot, found none and is waiting.
            Thread.sleep(100);
            assertThat(othersRan.getCount()).isEqualTo(rows - 1);
        } finally {
            for (int i = 0; i < held; i++) DownloadSlots.release();
        }
        try {
            assertThat(othersRan.await(20, TimeUnit.SECONDS))
                    .as("the other rows ran while the first still did")
                    .isTrue();
        } finally {
            endSlow.countDown();
        }
        assertThat(lock.get(20, TimeUnit.SECONDS))
                .extracting(Lockfile.Artifact::name)
                .containsExactly(names(rows));
    }

    @Test
    void a_row_no_thread_could_be_started_for_fails_the_lock_once_its_siblings_have_ended() {
        CountDownLatch refused = new CountDownLatch(1);
        CompletableFuture<Void> siblingRuns = new CompletableFuture<Void>().orTimeout(20, TimeUnit.SECONDS);
        AtomicInteger started = new AtomicInteger();
        AtomicBoolean siblingEnded = new AtomicBoolean();
        Executor onlyOne = task -> {
            if (started.getAndIncrement() > 0) {
                // A sibling whose thread starts only after the lock has failed skips its row.
                siblingRuns.join();
                refused.countDown();
                throw new OutOfMemoryError("unable to create native thread");
            }
            JkThreads.platform().execute(task);
        };
        ArtifactMaterializer.RowAssembler assembler = (mod, tags, abort) -> {
            siblingRuns.complete(null);
            refused.await();
            Thread.sleep(200);
            siblingEnded.set(true);
            return row(mod);
        };

        // More locks than there are slots: one lost per lock would leave the last waiting.
        for (int i = 0; i <= DownloadSlots.width(); i++) {
            started.set(i == 0 ? 0 : 1);
            assertThatThrownBy(() ->
                            new ArtifactMaterializer(assembler, silent(), onlyOne).materialize(ordered(4), tags(4)))
                    .isInstanceOf(OutOfMemoryError.class);
            assertThat(siblingEnded).as("no row still writes").isTrue();
        }
    }

    private static List<Map.Entry<String, Resolution.ResolvedModule>> ordered(int rows) {
        List<Map.Entry<String, Resolution.ResolvedModule>> ordered = new ArrayList<>();
        for (int i = 0; i < rows; i++) {
            ordered.add(Map.entry(
                    "com.example:lib" + i + "@1.0",
                    new Resolution.ResolvedModule("com.example:lib" + i, "1.0", List.of(), Map.of(), List.of())));
        }
        return ordered;
    }

    private static Map<String, EnumSet<Scope>> tags(int rows) {
        Map<String, EnumSet<Scope>> tags = new HashMap<>();
        for (int i = 0; i < rows; i++) tags.put("com.example:lib" + i + "@1.0", EnumSet.of(Scope.MAIN));
        return tags;
    }

    private static LockProgress silent() {
        return new LockProgress(new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}
        });
    }

    private static String[] names(int rows) {
        String[] names = new String[rows];
        for (int i = 0; i < rows; i++) names[i] = "com.example:lib" + i;
        return names;
    }

    private static Lockfile.Artifact row(Resolution.ResolvedModule mod) {
        return new Lockfile.Artifact(
                mod.module(),
                mod.version(),
                "test+http://127.0.0.1/",
                null,
                null,
                List.of(Scope.MAIN),
                List.of(),
                null);
    }
}
