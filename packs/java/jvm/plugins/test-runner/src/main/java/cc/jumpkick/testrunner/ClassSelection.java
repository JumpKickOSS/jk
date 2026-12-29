// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;
import org.junit.platform.launcher.TestIdentifier;
import org.junit.platform.launcher.TestPlan;

/**
 * The classes a run names ({@code --filter}), read off what an engine found. The Platform's class
 * name filter is a request each engine honours or not: Jupiter, Spock, TestNG and Kotest 5 do,
 * Kotest 6 answers a scan of the root with every spec whatever the filter says. An engine whose
 * part of a plan holds a class the run does not name is asked again by class selectors ({@link
 * LauncherPath}), which name nothing else; and what an engine still runs beyond them is said.
 *
 * @param classes the pattern of the whole binary name; null for every class
 */
record ClassSelection(@Nullable Pattern classes) {

    /** The selection of a {@code --filter}; every class for null or a blank one. */
    static ClassSelection of(@Nullable String filter) {
        return new ClassSelection(
                filter == null || filter.isBlank() ? null : Pattern.compile(TestRunner.classNamePattern(filter)));
    }

    /** The selection of {@code className} and its nested classes: what a pull worker was given. */
    static ClassSelection only(String className) {
        return new ClassSelection(Pattern.compile(Pattern.quote(className) + "(\\$.*)?"));
    }

    /**
     * Whether the run names {@code className}; a test in no class (a Cucumber scenario) has the
     * empty name, which a filter that leaves classes out admits and one that names classes does not.
     */
    boolean admits(String className) {
        return classes == null || classes.matcher(className).matches();
    }

    /**
     * What each engine found outside the selection, by engine id: outermost classes neither named
     * themselves nor holding a class or a method of a class that is, and the empty name for tests in
     * no class. Empty when every engine kept to it.
     */
    Map<String, List<String>> outside(TestPlan plan) {
        Map<String, List<String>> out = new LinkedHashMap<>();
        if (classes == null) return out;
        for (TestIdentifier engine : plan.getRoots()) {
            List<String> strays = new ArrayList<>();
            for (TestIdentifier node : plan.getChildren(engine)) strays(plan, node, strays);
            if (!strays.isEmpty()) out.put(LauncherPath.engineOf(engine), strays);
        }
        return out;
    }

    private void strays(TestPlan plan, TestIdentifier node, List<String> out) {
        Optional<String> type = classOf(node);
        if (type.isPresent() || node.isTest()) {
            if (!holds(plan, node) && !out.contains(type.orElse(""))) out.add(type.orElse(""));
            return;
        }
        for (TestIdentifier child : plan.getChildren(node)) strays(plan, child, out);
    }

    private boolean holds(TestPlan plan, TestIdentifier node) {
        Optional<String> type = classOf(node);
        if (admits(type.orElse(node.isTest() ? "" : "."))) return true;
        for (TestIdentifier child : plan.getChildren(node))
            if (classOf(child).isPresent() && holds(plan, child)) return true;
        return false;
    }

    /** The class {@code node} is, or whose method it is. */
    private static Optional<String> classOf(TestIdentifier node) {
        return node.getSource()
                .map(source -> source instanceof ClassSource type
                        ? type.getClassName()
                        : source instanceof MethodSource method ? method.getClassName() : null);
    }

    /**
     * The binary names of the classes under {@code root} the run names, nested ones too; anonymous
     * and local ones, which hold no test, left out.
     */
    List<String> names(Path root) {
        return all(root).stream().filter(name -> !LOCAL.matcher(name).find()).toList();
    }

    /** {@link #names} with the anonymous and local classes. */
    List<String> all(Path root) {
        List<String> out = new ArrayList<>();
        for (List<String> batch : ClassByClass.batches(root, null)) {
            for (String name : batch) if (admits(name)) out.add(name);
        }
        return out;
    }

    private static final Pattern LOCAL = Pattern.compile("\\$\\d");

    /** The warning for {@code strays}, the classes {@code engine} runs though the run does not name them. */
    static String ignoredMessage(String engine, List<String> strays) {
        int named = Math.min(strays.size(), LauncherPath.NAMED_CLASSES);
        return "the " + engine + " engine does not keep to the selection: it also ran "
                + String.join(", ", strays.subList(0, named))
                + (strays.size() > named ? " and " + (strays.size() - named) + " more" : "");
    }
}
