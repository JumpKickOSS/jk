// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import cc.jumpkick.host.Errors;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.DiscoverySelector;
import org.junit.platform.engine.SelectorResolutionResult;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.discovery.ClassSelector;
import org.junit.platform.engine.discovery.MethodSelector;
import org.junit.platform.engine.discovery.NestedClassSelector;
import org.junit.platform.engine.discovery.NestedMethodSelector;
import org.junit.platform.launcher.EngineDiscoveryResult;
import org.junit.platform.launcher.Launcher;
import org.junit.platform.launcher.LauncherDiscoveryListener;
import org.junit.platform.launcher.LauncherDiscoveryRequest;
import org.junit.platform.launcher.TestPlan;

/**
 * What discovery dropped without a word. The Platform's classpath scan loads every class file under
 * the root and keeps the ones its filters admit; a class the loader cannot produce — a framework
 * loader that boots the application while loading the class and fails (Quarkus's {@code
 * FacadeClassLoader} for a {@code @QuarkusTest}), a superclass missing from the classpath, a class
 * file compiled for a newer JVM — is skipped as if it held no tests, and a run that named it ends
 * as "no test classes matched". This listener records the failures the Platform does report (a
 * selector that failed to resolve, an engine that failed) and, once discovery has finished, loads
 * every class file the request admits through the same context loader the scan used — inside the
 * launcher call, so a framework's launcher interceptor still has its loader installed — and records
 * each one that throws and is a test class by its bytes ({@link TestClassShape}); a helper the
 * loader cannot produce is not a test the run lost. {@link #report} prints them in the runner's
 * header shape, which the engine reads back as a launcher failure naming the class and the cause.
 */
final class DiscoveryFailures implements LauncherDiscoveryListener {

    /** One thing discovery could not load or run: what it was, and why. */
    record Failure(String subject, @Nullable Throwable cause) {}

    /** Frames printed under each cause: enough to name where, not the whole trace. */
    static final int FRAMES = 3;

    private static final int CAUSE_DEPTH = 6;

    private final Path root;
    private final @Nullable Pattern classNames;
    private final List<Failure> failures = new CopyOnWriteArrayList<>();
    /**
     * For a request that selects its classes by name ({@link #selected}): how a class that failed to
     * resolve is judged a test; null for a scan of the root.
     */
    private final @Nullable TestClassShape selected;

    DiscoveryFailures(Path root, @Nullable String filter) {
        this(root, filter, null);
    }

    private DiscoveryFailures(Path root, @Nullable String filter, @Nullable TestClassShape selected) {
        this.root = root;
        this.classNames =
                filter == null || filter.isBlank() ? null : Pattern.compile(TestRunner.classNamePattern(filter));
        this.selected = selected;
    }

    /**
     * The failures of a request that names its classes ({@link ClassByClass}): a selected class
     * that does not resolve is one the root's scan would have dropped, recorded only when it is a
     * top-level class that is a test by its bytes, as {@link #launcherDiscoveryFinished} judges the
     * scan's; no class is loaded again after the discovery.
     */
    static DiscoveryFailures selected(Path root, TestClassShape shape) {
        return new DiscoveryFailures(root, null, shape);
    }

    /**
     * The classes of {@code names} under {@code root} that {@code loader} cannot produce, or whose
     * declared members it cannot resolve, as a discovery that loads them would drop them: a run
     * that lists its classes without discovering them still fails on a class it would have lost.
     */
    static DiscoveryFailures loading(Path root, List<String> names, ClassLoader loader) {
        DiscoveryFailures out = new DiscoveryFailures(root, null);
        for (String name : names) {
            try {
                declaredMembers(Class.forName(name, false, loader));
            } catch (OutOfMemoryError | StackOverflowError fatal) {
                throw fatal;
            } catch (Throwable t) {
                out.failures.add(new Failure(name, t));
            }
        }
        return out;
    }

    @Override
    public void selectorProcessed(UniqueId engineId, DiscoverySelector selector, SelectorResolutionResult result) {
        if (result.getStatus() != SelectorResolutionResult.Status.FAILED) return;
        String subject = subject(selector);
        if (selected != null && selector instanceof ClassSelector) {
            if (subject.indexOf('$') >= 0 || !selected.isTestClass(subject)) return;
        }
        if (failures.stream().anyMatch(f -> f.subject().equals(subject))) return;
        failures.add(new Failure(subject, result.getThrowable().orElse(null)));
    }

    private static String subject(DiscoverySelector selector) {
        if (selector instanceof ClassSelector c) return c.getClassName();
        if (selector instanceof NestedClassSelector c) return c.getNestedClassName();
        if (selector instanceof MethodSelector m) return m.getClassName() + "#" + m.getMethodName();
        return selector instanceof NestedMethodSelector m
                ? m.getNestedClassName() + "#" + m.getMethodName()
                : selector.toString();
    }

    /**
     * What {@code launcher} finds for {@code request}, which this listens to; null once what it lost is
     * printed. Later Platforms throw for a selector that failed, naming neither the cause nor
     * the classes after the first: what was recorded says both.
     */
    @Nullable
    TestPlan plan(Launcher launcher, LauncherDiscoveryRequest request) {
        try {
            TestPlan plan = launcher.discover(request);
            return report(System.err) ? null : plan;
        } catch (RuntimeException critical) {
            if (report(System.err)) return null;
            throw critical;
        }
    }

    @Override
    public void engineDiscoveryFinished(UniqueId engineId, EngineDiscoveryResult result) {
        if (result.getStatus() != EngineDiscoveryResult.Status.FAILED) return;
        failures.add(new Failure(
                "engine " + engineId.getLastSegment().getValue(),
                result.getThrowable().orElse(null)));
    }

    /**
     * Load every top-level class file under the root the class-name filter admits, with the loader
     * the Platform scanned with, and read its declared members as the Platform's test-class filter
     * does. A class the scan already loaded is a lookup; one it dropped throws here — on the load,
     * or on the members when a type a signature names is not on the test classpath, which loading
     * never resolves — and the throwable is the reason it was dropped: recorded when the class file
     * is one Jupiter would have admitted as a test class, and left alone when it is a helper.
     */
    @Override
    public void launcherDiscoveryFinished(LauncherDiscoveryRequest request) {
        if (selected != null) return;
        ClassLoader loader = Thread.currentThread().getContextClassLoader();
        if (loader == null) loader = ClassLoader.getSystemClassLoader();
        TestClassShape shape = new TestClassShape(root, loader);
        for (String name : topLevelClassNames(root)) {
            if (classNames != null && !classNames.matcher(name).matches()) continue;
            if (failures.stream().anyMatch(f -> f.subject().equals(name))) continue;
            try {
                declaredMembers(Class.forName(name, false, loader));
            } catch (OutOfMemoryError | StackOverflowError fatal) {
                throw fatal;
            } catch (Throwable t) {
                if (shape.isTestClass(name)) failures.add(new Failure(name, t));
            }
        }
    }

    /**
     * Resolve what the Platform's filter reads off a loaded class — its methods, fields and
     * constructors, and the same of its nested classes — so a member type absent from the test
     * classpath throws here as it throws there.
     */
    private static void declaredMembers(Class<?> type) {
        type.getDeclaredMethods();
        type.getDeclaredFields();
        type.getDeclaredConstructors();
        for (Class<?> nested : type.getDeclaredClasses()) declaredMembers(nested);
    }

    /**
     * Binary names of the top-level class files under {@code root}: a nested or anonymous class is
     * part of its outer one, and {@code module-info} / {@code package-info} are not classes a
     * loader produces.
     */
    static List<String> topLevelClassNames(Path root) {
        if (root == null || !Files.isDirectory(root)) return List.of();
        List<String> names = new ArrayList<>();
        try {
            PathUtil.forEachRegularFile(root, (file, attrs) -> {
                String leaf = file.getFileName().toString();
                if (!leaf.endsWith(".class") || leaf.contains("$") || leaf.endsWith("-info.class")) return;
                String rel = root.relativize(file).toString().replace('\\', '/');
                names.add(rel.substring(0, rel.length() - ".class".length()).replace('/', '.'));
            });
        } catch (IOException | RuntimeException unreadable) {
            return List.copyOf(names);
        }
        names.sort(null);
        return List.copyOf(names);
    }

    /**
     * Print every recorded failure, or nothing. One header line the engine reads back — {@code
     * jk-test-runner: test discovery failed: <count> could not be loaded: <names>} — then the
     * root, and per failure a {@code class:} line, its cause chain as {@code caused by:} lines, and
     * the first {@link #FRAMES} frames under each cause.
     *
     * @return whether anything was printed
     */
    boolean report(PrintStream err) {
        if (failures.isEmpty()) return false;
        List<String> subjects = failures.stream().map(Failure::subject).toList();
        err.println("jk-test-runner: test discovery failed: " + headline(subjects));
        err.println("  under " + root);
        for (Failure f : failures) {
            err.println("  class: " + f.subject());
            for (Throwable c :
                    Errors.chain(f.cause()).stream().limit(CAUSE_DEPTH).toList()) {
                err.println("  caused by: " + c.getClass().getName() + ": " + c.getMessage());
                StackTraceElement[] frames = c.getStackTrace();
                for (int i = 0; i < Math.min(FRAMES, frames.length); i++) err.println("    at " + frames[i]);
            }
        }
        return true;
    }

    /**
     * {@code 1 class could not be loaded during discovery: a.B} — the count, then every name; an
     * engine among them makes it {@code discovery failed for: engine junit-jupiter, a.B}.
     */
    static String headline(List<String> subjects) {
        if (subjects.stream().anyMatch(s -> s.startsWith("engine "))) {
            return "discovery failed for: " + String.join(", ", subjects);
        }
        return subjects.size()
                + (subjects.size() == 1 ? " class" : " classes")
                + " could not be loaded during discovery: "
                + String.join(", ", subjects);
    }
}
