// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.JkThreads;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Function;
import java.util.function.Supplier;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * Facts derived once per request, and never carried into the next one.
 *
 * <p>Every cache wanted was blocked on the same question — when may it answer? — and the
 * answer here is structural rather than a policy: a scope is keyed on the job's {@code IoLedger},
 * which is created once per job and shared by every copy of its {@code Request} and {@code Session},
 * so a scope cannot outlive the request that made it. Nothing to invalidate, and a {@code jk watch} iteration
 * gets a new scope because it is a new request.
 */
class RequestScopeTest {

    @AfterEach
    void clear() {
        RequestScope.clearAll();
        SessionContext.reset();
    }

    @Test
    void a_fact_is_computed_once_within_one_request() {
        AtomicInteger computed = new AtomicInteger();

        inRequest(() -> {
            for (int i = 0; i < 20; i++) {
                String v = RequestScope.current().get("k", k -> {
                    computed.incrementAndGet();
                    return "value";
                });
                assertThat(v).isEqualTo("value");
            }
        });

        assertThat(computed.get()).isEqualTo(1);
    }

    @Test
    void a_fact_may_ask_for_other_facts_while_it_is_computed() {
        // A module list probes each module's sources, a fact of its own: computing one fact inside
        // another must not re-enter the map, whichever bins the keys land in.
        inRequest(() -> {
            for (int outer = 0; outer < 200; outer++) {
                int o = outer;
                String v = RequestScope.current().get("outer-" + o, k -> {
                    StringBuilder all = new StringBuilder();
                    for (int inner = 0; inner < 50; inner++) {
                        String piece = RequestScope.current().get("inner-" + o + "-" + inner, ik -> "x");
                        all.append(piece);
                    }
                    return all.toString();
                });
                assertThat(v).hasSize(50);
            }
        });
    }

    @Test
    void a_weighed_fact_past_the_request_bound_is_computed_on_every_ask() {
        AtomicInteger small = new AtomicInteger();
        AtomicInteger large = new AtomicInteger();

        inRequest(() -> {
            for (int i = 0; i < 3; i++) {
                RequestScope.current().get("small", k -> small.incrementAndGet(), v -> 1024);
                RequestScope.current().get("large", k -> large.incrementAndGet(), v -> RequestScope.MAX_WEIGHED_BYTES);
            }
            assertThat(RequestScope.current().weighedBytes()).isEqualTo(1024);
        });

        assertThat(small.get()).as("within the bound: remembered").isEqualTo(1);
        assertThat(large.get()).as("past the bound: never remembered").isEqualTo(3);
    }

    @Test
    void a_second_request_does_not_see_the_first_ones_facts() {
        // The property that makes invalidation unnecessary: a new request is a new ledger, so it is a
        // new scope. This is what a `jk watch` iteration gets.
        AtomicInteger computed = new AtomicInteger();
        inRequest(() -> RequestScope.current().get("k", k -> computed.incrementAndGet()));
        inRequest(() -> RequestScope.current().get("k", k -> computed.incrementAndGet()));

        assertThat(computed.get()).as("each request computes its own").isEqualTo(2);
    }

    @Test
    void a_caller_with_no_request_still_gets_a_correct_answer() {
        // Off a request — a unit test, a CLI-side helper — every lookup misses. Correct, just not
        // cached; the alternative would be a process-lifetime cache with no invalidation story, which
        // is the thing this design exists to avoid.
        AtomicInteger computed = new AtomicInteger();
        for (int i = 0; i < 5; i++) {
            String v = RequestScope.current().get("k", k -> {
                computed.incrementAndGet();
                return "value";
            });
            assertThat(v).isEqualTo("value");
        }
        assertThat(computed.get()).isEqualTo(5);
        assertThat(RequestScope.current().size())
                .as("nothing is retained off a request")
                .isZero();
    }

    @Test
    void two_requests_do_not_share_a_scope_object() {
        RequestScope[] seen = new RequestScope[2];
        inRequest(() -> seen[0] = RequestScope.current());
        inRequest(() -> seen[1] = RequestScope.current());
        assertThat(seen[0]).isNotSameAs(seen[1]);
    }

    @Test
    void a_cpu_pool_task_runs_in_its_own_requests_scope() {
        // The step bodies that scan for sources are TaskKind.CPU, so they run on JkThreads.cpu() —
        // a process-wide ForkJoinPool whose workers outlive every request. The scope a task sees
        // there must be the scope of the request that submitted it, or the memo is answering for
        // somebody else's build.
        RequestScope[] onSubmitter = new RequestScope[1];
        RequestScope[] onWorker = new RequestScope[1];

        inRequest(() -> {
            onSubmitter[0] = RequestScope.current();
            onWorker[0] = onCpuPool(RequestScope::current);
        });

        assertThat(onWorker[0])
                .as("a CPU pool task shares the submitting request's scope")
                .isSameAs(onSubmitter[0]);
    }

    @Test
    void a_cpu_pool_worker_does_not_carry_one_requests_scope_into_the_next() {
        // The pool grows lazily, so its workers are created inside whichever request first needed
        // them. A worker that kept that request would hand every later build's CPU steps the FIRST
        // build's derived facts: a module with no src/test/java when the pool warmed would have that
        // scan memoized empty, and `jk test` would say "no test sources" — and exit green — for
        // every test written afterwards.
        AtomicInteger computed = new AtomicInteger();

        inRequest(() -> onCpuPool(() -> RequestScope.current().get("scan", k -> computed.incrementAndGet())));
        inRequest(() -> onCpuPool(() -> RequestScope.current().get("scan", k -> computed.incrementAndGet())));

        assertThat(computed.get())
                .as("the second request rescans rather than reusing the first request's answer")
                .isEqualTo(2);
    }

    @Test
    void a_cpu_pool_task_submitted_off_a_request_is_unscoped() {
        // The honest answer off a request is "no request" — uncached, never stale. A worker that
        // kept some earlier request would instead report that request, and cache into a scope nobody
        // can invalidate.
        inRequest(() -> onCpuPool(RequestScope::current));
        assertThat(onCpuPool(RequestScope::hasRequest))
                .as("no request submitted this, so the worker must be bound to none")
                .isFalse();
    }

    @Test
    void a_request_that_is_no_job_is_unscoped() throws Exception {
        // A synchronous read carries the caller's shell and keychain in a request of id 0; it has no
        // job teardown, so it must not cache, retain or charge anything.
        AtomicInteger computed = new AtomicInteger();
        Request.detached().run(() -> {
            assertThat(RequestScope.hasRequest()).isFalse();
            RequestScope.current().get("k", k -> computed.incrementAndGet());
            RequestScope.current().get("k", k -> computed.incrementAndGet());
        });
        assertThat(computed.get()).isEqualTo(2);
    }

    @Test
    void a_job_under_a_narrower_fork_scope_keeps_its_request_scope() {
        // A compile scope opened inside a job registers its forks under an id of its own; the work
        // still serves the job, so it reads and adds to the job's facts rather than going uncached.
        IoLedger ledger = new IoLedger();
        Request.of(7, ledger).run(() -> {
            RequestScope job = RequestScope.current();
            Request.currentOrDetached().withId(-3).run(() -> {
                assertThat(Request.currentOrDetached().id()).isEqualTo(-3);
                assertThat(RequestScope.hasRequest()).isTrue();
                assertThat(RequestScope.current()).isSameAs(job);
            });
        });
        Request.detached().withId(-3).run(() -> assertThat(RequestScope.hasRequest())
                .as("a compile scope off a job is still no job")
                .isFalse());
    }

    @Test
    void release_ends_the_scope_while_a_thread_still_holds_the_ledger() {
        // The weak key is not what ends a scope: a straggling task or a thread the job started still
        // holds the request — and the scope, and every listing the job memoised. JobEnvelope releases
        // explicitly, so the next request starts clean even though this reference is still live.
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger).run(() -> {
            RequestScope before = RequestScope.current();
            before.get("k", k -> "heavy");
            assertThat(before.size()).isEqualTo(1);
            RequestScope.release();
            RequestScope after = RequestScope.current();
            assertThat(after).isNotSameAs(before);
            assertThat(after.size())
                    .as("a fresh scope: the released facts are not visible")
                    .isZero();
        });
        assertThat(ledger).isNotNull(); // still strongly held here, and the scope is gone regardless
    }

    @Test
    void a_named_ledgers_scope_can_be_released_from_a_thread_that_does_not_hold_it() throws Exception {
        // The engine gives up waiting on an abandoned runner and releases its scope from the
        // connection thread; the runner's own release, whenever it comes, finds nothing to do.
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger).run(() -> {
            RequestScope before = RequestScope.current();
            before.get("k", k -> "heavy");
            Thread other = Thread.ofPlatform().start(() -> RequestScope.release(ledger));
            other.join(10_000);
            assertThat(RequestScope.current()).isNotSameAs(before);
            assertThat(RequestScope.current().size()).isZero();
            RequestScope.release();
        });
    }

    /** Run {@code work} on the shared CPU pool and hand back its result. */
    private static <T> T onCpuPool(Supplier<T> work) {
        return CompletableFuture.supplyAsync(work, JkThreads.cpu()).join();
    }

    /**
     * Run {@code body} the way a real job runs: with its {@link Request} bound around it.
     *
     * <p>Installing a {@code Session} is not enough, and that distinction is the design. The session
     * is never null — off a request it is {@code Session.defaults()} — so a scope keyed on it would
     * live for the process. A job's request is bound in exactly one place, {@code JobEnvelope}, which
     * is what makes "a request exists" answerable at all.
     */
    @Test
    void under_an_overlay_a_request_remembers_apart_from_its_disk_reads_and_other_overlays() throws Exception {
        Path toml = Path.of("/ws/app/jk.toml").toAbsolutePath();
        AtomicInteger computed = new AtomicInteger();
        Function<String, String> count = k -> "v" + computed.incrementAndGet();
        IoLedger ledger = new IoLedger();
        Request request = Request.of(1, ledger);
        String a1 = request.call(() -> ManifestOverlay.reading(
                Map.of(toml, "a"), () -> RequestScope.current().get("k", count)));
        String a2 = request.call(() -> ManifestOverlay.reading(
                Map.of(toml, "a"), () -> RequestScope.current().get("k", count)));
        String b = request.call(() -> ManifestOverlay.reading(
                Map.of(toml, "b"), () -> RequestScope.current().get("k", count)));
        String disk = request.call(() -> RequestScope.current().get("k", count));
        String otherRequest = Request.of(2, new IoLedger())
                .call(() -> ManifestOverlay.reading(
                        Map.of(toml, "a"), () -> RequestScope.current().get("k", count)));

        assertThat(a2).isEqualTo(a1);
        assertThat(List.of(a1, b, disk, otherRequest)).doesNotHaveDuplicates();
        assertThat(computed.get()).isEqualTo(4);
    }

    private static void inRequest(Runnable body) {
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger)
                .run(() -> SessionContext.runWhere(Session.defaults().withIo(ledger), body));
    }
}
