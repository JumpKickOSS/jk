// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.lang.invoke.CallSite;
import java.lang.invoke.LambdaMetafactory;
import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.util.ArrayDeque;
import java.util.Iterator;
import java.util.NoSuchElementException;
import java.util.Objects;
import java.util.Queue;
import java.util.TimeZone;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;
import org.junit.platform.launcher.Launcher;
import org.junit.platform.launcher.LauncherDiscoveryRequest;
import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.TestPlan;

/**
 * Where the tests run: one thread for the JVM's life, named {@code main} as the thread Surefire
 * runs them on is, whose stack below the JUnit Platform holds the JDK's frames alone. A test that
 * reads its own stack sees what it would under Maven: AssertJ's soft assertions name the first
 * frame that is neither the JDK's, the Platform's, Surefire's nor an IDE's as the failing line, and
 * on the runner's own thread that was {@code LauncherPath.runOneShot} (49 of assertj-core's cases).
 * The call into the Launcher is a {@link LambdaMetafactory} class bound straight to {@link
 * Launcher#execute}: a hidden class, whose frame no stack trace shows. So is the loop that takes
 * the calls ({@link Tasks}): the outermost frames are {@code Iterator.forEachRemaining} and {@code
 * Thread.run}, methods of top-level classes as Surefire's are, where a pool's is {@code
 * ThreadPoolExecutor$Worker.run} (logstash-logback-encoder makes a pattern of the last two frames'
 * names, and the {@code $} matched nothing).
 *
 * <p>The thread's context class loader is the runner's ({@code TestBoot}'s loader below the tests'
 * class path) while the launcher opens its session, finds its engines and discovers, and the
 * application's, where the tests' classes are, while the plan executes, as under Surefire: Spring
 * Data makes a JDK proxy of a non-public repository interface in the context loader, which must be
 * the one that defined it ({@link AppLoader}).
 */
final class TestThread {

    /** The name the tests' thread carries, Surefire's and the {@code java} launcher's. */
    static final String NAME = "main";

    /** What the JVM's first thread is renamed to once the tests have a thread of their own. */
    static final String RUNNER_NAME = "jk-test-runner";

    private static @Nullable Tasks thread;

    /** The tests' thread, once started. */
    private static volatile @Nullable Thread tests;

    private TestThread() {}

    /** {@code launcher.execute(request, listener)} on the tests' thread; returns when it does. */
    static void execute(Launcher launcher, LauncherDiscoveryRequest request, TestExecutionListener listener) {
        run(bound(LauncherDiscoveryRequest.class, launcher, request, listener));
    }

    /** {@code launcher.execute(plan, listener)} on the tests' thread; returns when it does. */
    static void execute(Launcher launcher, TestPlan plan, TestExecutionListener listener) {
        run(bound(TestPlan.class, launcher, plan, listener));
    }

    /**
     * A {@link Runnable} whose {@code run} is {@code launcher.execute(what, listener)} and nothing
     * else: the metafactory's class calls the interface method directly, with no frame of this
     * plugin between the thread's and the Platform's.
     */
    private static Runnable bound(Class<?> kind, Launcher launcher, Object what, TestExecutionListener listener) {
        try {
            MethodHandles.Lookup lookup = MethodHandles.lookup();
            MethodHandle execute = lookup.findVirtual(
                    Launcher.class, "execute", MethodType.methodType(void.class, kind, TestExecutionListener[].class));
            CallSite site = LambdaMetafactory.metafactory(
                    lookup,
                    "run",
                    MethodType.methodType(Runnable.class, Launcher.class, kind, TestExecutionListener[].class),
                    MethodType.methodType(void.class),
                    execute,
                    MethodType.methodType(void.class));
            return (Runnable)
                    site.getTarget().invoke(launcher, what, new TestExecutionListener[] {new AppLoader(), listener});
        } catch (RuntimeException | Error e) {
            throw e;
        } catch (Throwable t) {
            throw new IllegalStateException("cannot bind the Launcher's execute", t);
        }
    }

    /**
     * What the tests' thread runs, one after the other, until {@link #end}. It waits on a monitor: a
     * {@code BlockingQueue}'s wait is a {@code Condition}'s, which starts the JVM's common pool, and
     * the width a test class sets for that as it loads would come too late.
     */
    static final class Tasks implements Iterator<Runnable> {
        private static final Runnable END = () -> {};

        private final Queue<Runnable> queue = new ArrayDeque<>();
        private @Nullable Runnable next;
        volatile boolean ended;

        Future<?> submit(Runnable task) {
            FutureTask<?> f = new FutureTask<>(task, null);
            add(f);
            return f;
        }

        void end() {
            ended = true;
            add(END);
        }

        private synchronized void add(Runnable task) {
            queue.add(task);
            notifyAll();
        }

        private synchronized Runnable take() throws InterruptedException {
            while (true) {
                Runnable head = queue.poll();
                if (head != null) return head;
                wait();
            }
        }

        /** Waits for the next task; an interrupt a test left on the thread is not one to end on. */
        @Override
        public boolean hasNext() {
            while (next == null) {
                try {
                    next = take();
                } catch (InterruptedException left) {
                    // cleared by the throw
                }
            }
            return next != END;
        }

        @Override
        public Runnable next() {
            if (!hasNext()) throw new NoSuchElementException();
            Runnable task = Objects.requireNonNull(next);
            next = null;
            return task;
        }
    }

    /** A {@link Runnable} whose {@code run} is {@code tasks.forEachRemaining(Runnable::run)}, with no frame of this plugin. */
    static Runnable looping(Tasks tasks) {
        Consumer<Runnable> each = Runnable::run;
        try {
            MethodHandles.Lookup lookup = MethodHandles.lookup();
            CallSite site = LambdaMetafactory.metafactory(
                    lookup,
                    "run",
                    MethodType.methodType(Runnable.class, Iterator.class, Consumer.class),
                    MethodType.methodType(void.class),
                    lookup.findVirtual(
                            Iterator.class, "forEachRemaining", MethodType.methodType(void.class, Consumer.class)),
                    MethodType.methodType(void.class));
            return (Runnable) site.getTarget().invoke((Iterator<?>) tasks, each);
        } catch (RuntimeException | Error e) {
            throw e;
        } catch (Throwable t) {
            throw new IllegalStateException("cannot bind the tests' loop", t);
        }
    }

    /** The name of the loader {@code TestBoot} starts the runner in. */
    static final String RUNNER_LOADER = "jk-test-runner";

    /**
     * The application's loader as the context loader while a plan executes, the runner's back
     * after; left alone when something else installed one first (Quarkus's launcher interceptor
     * installs its own around the whole request).
     */
    static final class AppLoader implements TestExecutionListener {
        private @Nullable ClassLoader runner;

        @Override
        public void testPlanExecutionStarted(TestPlan plan) {
            Thread t = Thread.currentThread();
            ClassLoader current = t.getContextClassLoader();
            if (current == null || !RUNNER_LOADER.equals(current.getName())) return;
            runner = current;
            t.setContextClassLoader(ClassLoader.getSystemClassLoader());
        }

        @Override
        public void testPlanExecutionFinished(TestPlan plan) {
            ClassLoader r = runner;
            if (r == null) return;
            runner = null;
            Thread.currentThread().setContextClassLoader(r);
        }
    }

    private static void run(Runnable task) {
        // A launcher a test itself drives (the runner's own suite) runs on a thread of its own as
        // well: the tests' one is busy with that test, and waiting on it would never end.
        Future<?> done;
        Thread worker;
        if (Thread.currentThread() == tests) {
            FutureTask<?> once = new FutureTask<>(task, null);
            worker = new Thread(once, NAME);
            worker.start();
            done = once;
        } else {
            done = tasks().submit(task);
            worker = tests;
        }
        try {
            await(done, worker);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            done.cancel(true);
            throw new IllegalStateException("interrupted while the tests ran", e);
        } catch (ExecutionException e) {
            Throwable cause = e.getCause() == null ? e : e.getCause();
            if (cause instanceof RuntimeException r) throw r;
            if (cause instanceof Error err) throw err;
            throw new IllegalStateException(cause);
        }
    }

    /**
     * Wait for {@code done}, run on {@code worker}. A thread that ends without completing it died of
     * an error its task could not even record: a test that keeps the heap it filled leaves none for
     * the future's own bookkeeping, and the {@code OutOfMemoryError} that follows kills the thread.
     * The wait ends then with an error of its own, as the runner's thread ended when the tests ran on
     * it, and the JVM exits (its heap mark written by HotSpot as before) instead of waiting forever.
     */
    static void await(Future<?> done, @Nullable Thread worker) throws InterruptedException, ExecutionException {
        while (true) {
            try {
                done.get(1, TimeUnit.SECONDS);
                return;
            } catch (TimeoutException waiting) {
                if (worker != null && !worker.isAlive() && !done.isDone()) {
                    throw new OutOfMemoryError("the tests' thread ended before its tests did, of an error it could not"
                            + " record (the heap was full)");
                }
            }
        }
    }

    private static synchronized Tasks tasks() {
        Tasks t = thread;
        if (t != null && !t.ended) return t;
        Thread runner = Thread.currentThread();
        if (NAME.equals(runner.getName())) runner.setName(RUNNER_NAME);
        reopenZone();
        t = new Tasks();
        tests = newThread(looping(t));
        tests.start();
        thread = t;
        release(t, runner);
        return t;
    }

    /**
     * Forget the default time zone the JVM worked out by itself, so that a {@code user.timezone} the
     * project's code sets as its first class loads is still read. The flight recorder that lists what
     * a suite reads asks for the zone as it starts and again on a thread of its own as it writes. A
     * zone the project set already (a launcher listener's) is not the one the property names, and stays.
     */
    static void reopenZone() {
        String derived = System.getProperty("user.timezone");
        if (derived != null && derived.equals(TimeZone.getDefault().getID())) TimeZone.setDefault(null);
    }

    /**
     * The tests' thread, as the {@code java} launcher's main thread is under Surefire: not a daemon
     * (a thread inherits its creator's flag, and commons-lang asserts a {@code new Thread()} is not
     * one), normal priority, in the creating thread's group, with its context loader; no uncaught
     * exception handler of its own.
     */
    static Thread newThread(Runnable r) {
        Thread started = new Thread(r, NAME);
        started.setDaemon(false);
        started.setPriority(Thread.NORM_PRIORITY);
        return started;
    }

    /**
     * Once {@code runner} (the thread that runs the runner's entry) ends, the tests' queue ends,
     * so its idle thread no longer holds the JVM where nothing exits it (a launcher driven in
     * a JVM of its own; a test JVM's entry exits, by an {@code Error} too: {@code TestBoot}). A hung
     * test is the parent's to end (its idle watch kills the JVM).
     */
    static void release(Tasks tasks, Thread runner) {
        Thread watch = new Thread(
                () -> {
                    try {
                        runner.join();
                    } catch (InterruptedException e) {
                        return;
                    }
                    tasks.end();
                },
                RUNNER_NAME + "-release");
        watch.setDaemon(true);
        watch.start();
    }
}
