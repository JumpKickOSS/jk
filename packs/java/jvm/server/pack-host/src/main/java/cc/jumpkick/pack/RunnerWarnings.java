// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.HashSet;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What jk's test runner warned of, said on the step under the warning's own code ({@code
 * java:<code>}): never taken for the reason a test JVM failed for something else. {@link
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

    /** Every code the runner emits, with the severity it is said at ({@code warningcodes_test.go} holds the list). */
    private static final Map<String, String> SEVERITIES =
            Map.of(NO_TESTS, "error", NO_TEST_CLASSES, "info", TAG_EXCLUDED, "warning");

    /** Where a diagnostic goes: severity, code and message. */
    @FunctionalInterface
    interface Sink {
        void say(String severity, String code, String message);
    }

    private final Sink sink;
    private final Set<String> said = new HashSet<>();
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
        sink.say(SEVERITIES.getOrDefault(code, "warning"), "java:" + code, message);
    }

    /** Whether a run that reported no case fails for it, the reason said as an error. */
    synchronized boolean refusal() {
        if (noTests == null) return false;
        sink.say("error", "java:" + NO_TESTS, noTests);
        return true;
    }
}
