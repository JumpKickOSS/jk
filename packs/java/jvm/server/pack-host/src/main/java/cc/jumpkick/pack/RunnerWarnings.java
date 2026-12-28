// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What jk's test runner warned of, said on the step under the warning's own code ({@code
 * java:<code>}): never taken for the reason a test JVM failed for something else. What a person
 * must act on goes into the step's report ({@link #reported}), so a cached run says it again. {@link
 * #NO_TESTS} is no warning to the run: its classes declare tests and no engine found one, so the
 * run is held failed ({@link #refusal}) unless a test ran after all.
 */
final class RunnerWarnings {

    /** The runner's code for classes that declare tests of which no engine on the path finds one. */
    static final String NO_TESTS = "no-tests-discovered";

    /** Its code for a test root none of whose classes declares a test: an empty run, green. */
    static final String NO_TEST_CLASSES = "no-test-classes";

    /** Its code for classes a run names of which the tags in force leave none. */
    static final String TAG_EXCLUDED = "tag-excluded";

    /** Its code for an engine that ran more than the run names. */
    static final String SELECTION_IGNORED = "selection-ignored";

    /** Its code for JUnit 4 classes no engine on the test class path runs. */
    static final String JUNIT4_UNRUN = "junit4-unrun";

    /** Its code for the other test classes in which no engine on the path finds a test. */
    static final String TESTS_UNCLAIMED = "tests-unclaimed";

    /** Its code for a test an engine refuses to run for how it is declared. */
    static final String TESTS_REFUSED = "tests-refused";

    /** Its code for the tests an engine finds in no class, where no test class selects them. */
    static final String TESTS_UNSELECTED = "tests-unselected";

    /** Every code the runner emits, with the severity it is said at ({@code warningcodes_test.go} holds the list). */
    private static final Map<String, String> SEVERITIES = Map.of(
            NO_TESTS, "error",
            NO_TEST_CLASSES, "info",
            TAG_EXCLUDED, "warning",
            SELECTION_IGNORED, "warning",
            JUNIT4_UNRUN, "warning",
            TESTS_UNCLAIMED, "warning",
            TESTS_REFUSED, "warning",
            TESTS_UNSELECTED, "warning");

    /** Where a diagnostic goes: severity, code and message. */
    @FunctionalInterface
    interface Sink {
        void say(String severity, String code, String message);
    }

    private final Sink sink;
    private final Set<String> said = new HashSet<>();
    private final List<Map<String, Object>> reported = new ArrayList<>();
    private @Nullable String noTests;

    RunnerWarnings(Sink sink) {
        this.sink = sink;
    }

    /** The suites the run left out, which it says with its results. */
    final SuitesLeft left = new SuitesLeft();

    /** Takes {@code e} when it says something of the run and not of a test: a warning or a suite left out. */
    boolean took(Map<String, Object> e) {
        switch (J.str(e, "event", "")) {
            case "warning" -> event(e);
            case "suite_left" -> left.event(e);
            default -> {
                return false;
            }
        }
        return true;
    }

    /** One {@code warning} event of a test JVM, said once however many JVMs list or run the suite. */
    synchronized void event(Map<String, Object> e) {
        String code = J.str(e, "code", "test-runner");
        String message = J.str(e, "message", "test runner warning");
        if (!said.add(code + "\n" + message)) return;
        if (code.equals(NO_TESTS)) {
            noTests = message;
            return;
        }
        String severity = SEVERITIES.getOrDefault(code, "warning");
        if (severity.equals("warning")) {
            reported.add(J.obj("severity", severity, "code", "java:" + code, "message", message));
        } else {
            sink.say(severity, "java:" + code, message);
        }
    }

    /** The warnings so far, as the diagnostics the step's report says them in. */
    synchronized List<Map<String, Object>> reported() {
        return List.copyOf(reported);
    }

    /** Whether a run that reported no case fails for it, the reason said as an error. */
    synchronized boolean refusal() {
        if (noTests == null) return false;
        sink.say("error", "java:" + NO_TESTS, noTests);
        return true;
    }
}
