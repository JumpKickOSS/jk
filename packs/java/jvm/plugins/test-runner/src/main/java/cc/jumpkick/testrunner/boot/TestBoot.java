// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.boot;

import java.io.IOException;
import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Enumeration;
import java.util.List;
import java.util.regex.Pattern;

/**
 * A test JVM's main class, with its runner loader the only classes of jk's its class path holds, as
 * Surefire's booter is the one of Maven's: the class path is the tests' own (their classes, the
 * module's test dependencies, its siblings), and jk's test runner, with the JUnit Platform launcher
 * and engines jk adds and what only they bring ({@value #PATH}), loads in a loader below it. A test
 * sees what the build declared: a TestNG suite that asserts {@code org.opentest4j} is absent finds
 * it absent, though the TestNG engine needs it; nothing of the runner's is on its class path. The
 * runner's loader is the context loader of the thread that starts it; the tests run on a thread
 * whose context loader is the application's ({@code TestThread}). The runner's loader looks in its
 * own path first: a member whose tests' class path holds jk's runner classes itself (jk's own pack
 * host depends on the runner) must not run that copy, which would link against a launcher only the
 * runner's loader holds; what the runner path lacks comes from the tests' class path and the JDK.
 */
public final class TestBoot {

    /** The system property naming the runner's class path, entries separated as a class path is. */
    public static final String PATH = "jk.test.runner.path";

    /** The system property naming the runner's main class, loaded from {@link #PATH}. */
    public static final String MAIN = "jk.test.runner.main";

    private TestBoot() {}

    public static void main(String[] args) throws Throwable {
        String path = System.getProperty(PATH);
        String main = System.getProperty(MAIN);
        if (path == null || path.isBlank() || main == null || main.isBlank()) {
            throw new IllegalStateException(
                    "jk-test-runner: the test JVM was started without -D" + PATH + " and -D" + MAIN);
        }
        System.clearProperty(PATH);
        System.clearProperty(MAIN);
        ClassLoader runner = new RunnerLoader(urls(path), ClassLoader.getSystemClassLoader());
        Thread.currentThread().setContextClassLoader(runner);
        MethodHandle entry = MethodHandles.publicLookup()
                .findStatic(
                        Class.forName(main, true, runner), "main", MethodType.methodType(void.class, String[].class));
        Thread self = Thread.currentThread();
        Thread exit = new Thread(() -> exitAfter(self), EXIT);
        exit.setDaemon(true);
        exit.start();
        entry.invokeExact(args);
        returned = true;
    }

    /** The thread that ends the JVM once the runner's entry died ({@link #exitAfter}). */
    static final String EXIT = "jk-test-runner-exit";

    /**
     * The status of a JVM whose runner died: the java launcher's for a main that threw, and jk's
     * {@code Exit.FAILURE}, which this class, alone on the tests' class path, cannot reach.
     */
    private static final int DIED = 1;

    /** Set when the runner's entry returned instead of exiting the JVM or dying. */
    private static volatile boolean returned;

    /**
     * Once {@code runner}, the thread of the runner's entry, ended by an error (the JVM has said it
     * as it says an uncaught one, or HotSpot has, the lines the pack reads a death from), the JVM
     * exits 1, as it would have had nothing else held it. A test's non-daemon thread, or the tests'
     * own, would hold it until the parent's idle watch killed it, with the runner gone and nothing
     * to print: a JVM out of Metaspace has its runner die so (the runner's report of the error needs
     * a class it can no longer define). This thread and its class are made at boot, while there is
     * room; exit, else halt.
     */
    private static void exitAfter(Thread runner) {
        try {
            runner.join();
        } catch (InterruptedException e) {
            return;
        }
        if (returned) return;
        try {
            System.exit(DIED);
        } finally {
            Runtime.getRuntime().halt(DIED);
        }
    }

    /**
     * A loader that defines what its own path holds before asking its parent: the runner's classes
     * are jk's even where the tests' class path holds a copy. Its path holds jk's runner and only
     * the platform jars nothing of the tests' reaches, so no class the tests share is defined twice.
     * A service jk's runner jar (the path's first entry) registers is looked up on its path alone:
     * this tree's runner registers none, but the pinned release that tests this tree does, and
     * starts through this class where a member's tests have it on their class path; it goes once the
     * pin is a release whose runner has a main of its own. Every other lookup (the engines, the
     * tests' classes) reaches the tests' class path as before. The test JVM reads this class from the boot
     * directory beside {@link TestBoot}.
     */
    public static final class RunnerLoader extends URLClassLoader {
        static {
            registerAsParallelCapable();
        }

        private static final String SERVICES = "META-INF/services/";

        /** jk's runner jar alone, asked whether it registers a service. */
        private final URLClassLoader runnerJar;

        RunnerLoader(URL[] urls, ClassLoader parent) {
            super("jk-test-runner", urls, parent);
            runnerJar = URLClassLoader.newInstance(urls.length == 0 ? urls : new URL[] {urls[0]}, null);
        }

        @Override
        public Enumeration<URL> getResources(String name) throws IOException {
            if (name.startsWith(SERVICES) && runnerJar.findResource(name) != null) return findResources(name);
            return super.getResources(name);
        }

        @Override
        protected Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
            synchronized (getClassLoadingLock(name)) {
                Class<?> c = findLoadedClass(name);
                if (c == null && !name.startsWith("java.")) {
                    try {
                        c = findClass(name);
                    } catch (ClassNotFoundException notOnTheRunnersPath) {
                        // the tests' or the JDK's, through the parent
                    }
                }
                if (c == null) return super.loadClass(name, resolve);
                if (resolve) resolveClass(c);
                return c;
            }
        }
    }

    /** The URLs of a class path's entries, in order. */
    static URL[] urls(String path) throws MalformedURLException {
        List<URL> urls = new ArrayList<>();
        // JDK classes only: the JVM's own separator, as it splits its class path (an allow entry of
        // the one-host-surface guard: Classpaths would put jk's host classes before the tests).
        String separator = System.getProperty("path.separator", ":");
        for (String entry : path.split(Pattern.quote(separator))) {
            if (!entry.isEmpty()) urls.add(Path.of(entry).toUri().toURL());
        }
        return urls.toArray(new URL[0]);
    }
}
