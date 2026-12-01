// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The classes a split suite's JUnit 3 and 4 tests are queued as, named from the test root's class
 * files without discovering them. A discovery of a JUnit 3 or 4 class builds its runner: every
 * {@code suite()} it declares runs, as running the class does again, so the list a split is made
 * from cost the whole suite's discovery once more before its first test (guava-tests: 66 s of one
 * JVM). A class named here that holds no test of the Vintage engine's runs nothing in the JVM it
 * is handed to; one the loader cannot produce fails the list, as its discovery would have ({@link
 * DiscoveryFailures#loading}). The names are the root's own: a discovery's plan also holds the
 * classes a {@code suite()} built its tests from (guava's {@code *Tester} classes, in another
 * module), which, queued as classes of their own, ran on their own (1,032 extra skipped cases).
 */
final class VintageNames {

    private VintageNames() {}

    /**
     * Whether a list of the Vintage engine's classes may be named without discovering them: no tag
     * expression (a named class the tags drop is reported by a discovery) and no method selection.
     */
    static boolean listable(List<MethodSelection> methods, TagFilters tags) {
        return methods.isEmpty() && tags.include().isEmpty() && tags.exclude().isEmpty();
    }

    /**
     * The classes under {@code root} the class {@code filter} admits that could hold a JUnit 3 or 4
     * test ({@link TestClassShape#mayBeJUnit4}): the top-level ones, and their nested ones when the
     * run keeps nested classes ({@link MemberClasses#kept}).
     */
    static List<String> of(Path root, @Nullable String filter, TestClassShape shape) {
        Pattern only = filter == null || filter.isBlank() ? null : Pattern.compile(TestRunner.classNamePattern(filter));
        List<String> out = new ArrayList<>();
        for (List<String> batch : ClassByClass.batches(root, filter)) {
            for (String name : batch) {
                if (name.indexOf('$') >= 0 && !MemberClasses.kept()) continue;
                if (only != null && !only.matcher(name).matches()) continue;
                if (shape.mayBeJUnit4(name)) out.add(name);
            }
        }
        return out;
    }
}
