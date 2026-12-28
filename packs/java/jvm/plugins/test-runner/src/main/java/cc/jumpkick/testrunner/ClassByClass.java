// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.ServiceLoader;
import java.util.Set;
import java.util.TreeMap;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.TestEngine;
import org.junit.platform.engine.discovery.DiscoverySelectors;
import org.junit.platform.launcher.EngineFilter;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;

/**
 * The JUnit 4 and 3 tests of a suite, discovered and run one top-level class at a time, as
 * Surefire's JUnit 4 provider runs them; the other engines' tests are discovered and run in one
 * request, as its JUnit Platform provider runs them. The Vintage engine builds every runner its
 * discovery finds before any test runs (a JUnit 3 {@code suite()} builds every {@code TestCase} it
 * holds), and the plan keeps them for the whole run: guava-testlib's 1.1 million generated cases,
 * discovered over its whole test root at once, outgrew the suite's own {@code -Xmx1536M} after
 * 96,000 had run, where Surefire holds one class's suite at a time. A suite with no Vintage
 * engine runs as one request, as before.
 *
 * <p>A batch is a top-level class file and its nested ones: Vintage reports a static member class
 * as a class of its own ({@link MemberClasses} drops it, as Surefire's default exclude
 * does), and a nested class is never a batch apart from its outer class.
 */
final class ClassByClass {

    private ClassByClass() {}

    /** The engines registered for a loader: whether Vintage is among them, and the ids of the others. */
    record Engines(boolean vintage, Set<String> others) {}

    /** The engines {@code loader} registers, as the launcher finds them ({@link ServiceLoader}). */
    static Engines engines(@Nullable ClassLoader loader) {
        ClassLoader l = loader != null ? loader : ClassLoader.getSystemClassLoader();
        boolean vintage = false;
        Set<String> others = new LinkedHashSet<>();
        for (TestEngine engine : ServiceLoader.load(TestEngine.class, l)) {
            if (MemberClasses.VINTAGE_ID.equals(engine.getId())) vintage = true;
            else others.add(engine.getId());
        }
        return new Engines(vintage, others);
    }

    /** The filter that leaves the Vintage engine out of the request for the other engines. */
    static EngineFilter withoutVintage() {
        return EngineFilter.excludeEngines(MemberClasses.VINTAGE_ID);
    }

    /** A request for the Vintage engine alone over one batch's classes, member classes dropped. */
    static LauncherDiscoveryRequestBuilder vintageBatch(List<String> batch) {
        return LauncherDiscoveryRequestBuilder.request()
                .selectors(batch.stream().map(DiscoverySelectors::selectClass).toList())
                .filters(EngineFilter.includeEngines(MemberClasses.VINTAGE_ID), MemberClasses.FILTER);
    }

    /**
     * The class files under {@code root} by top-level class, in name order, each batch the
     * top-level class first and then its nested classes; with a {@code --class} {@code filter},
     * only the batches one of whose names it matches. {@code module-info} and {@code package-info}
     * are not classes a loader produces.
     */
    static List<List<String>> batches(Path root, @Nullable String filter) {
        TreeMap<String, List<String>> byTop = new TreeMap<>();
        if (root == null || !Files.isDirectory(root)) return List.of();
        try {
            PathUtil.forEachRegularFile(root, (file, attrs) -> {
                String leaf = file.getFileName().toString();
                if (!leaf.endsWith(".class") || leaf.endsWith("-info.class")) return;
                String rel = root.relativize(file).toString().replace('\\', '/');
                String name = rel.substring(0, rel.length() - ".class".length()).replace('/', '.');
                int nested = name.indexOf('$');
                String top = nested < 0 ? name : name.substring(0, nested);
                byTop.computeIfAbsent(top, k -> new ArrayList<>()).add(name);
            });
        } catch (IOException | RuntimeException unreadable) {
            // what was read is what runs: the Platform's own scan reads the same tree
        }
        Pattern only = filter == null || filter.isBlank() ? null : Pattern.compile(TestRunner.classNamePattern(filter));
        List<List<String>> out = new ArrayList<>();
        for (var e : byTop.entrySet()) {
            List<String> names = e.getValue();
            names.sort((a, b) -> a.equals(e.getKey()) ? -1 : b.equals(e.getKey()) ? 1 : a.compareTo(b));
            if (only != null && names.stream().noneMatch(n -> only.matcher(n).matches())) continue;
            out.add(List.copyOf(names));
        }
        return out;
    }
}
