// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * What a test run owes at its end. A run is green only when every engine, and every class it found,
 * said it finished and passed, or was skipped; no failed test says that one did not. This holds what
 * the test JVMs said of the rest: the engines that ended otherwise, with the reason they gave, and
 * the classes that were to run and that no engine ran. Each is a case with no result ({@code
 * aborted}, {@link #cases}), which jkd takes for no pass whatever else the run did. A JVM that ends
 * early, and a node that started and never ended, are {@link TestWatch}'s to say.
 */
final class Owed {

    /** How many classes a message names before it counts the rest. */
    private static final int NAMED = 5;

    /** An engine that ended otherwise than passing, for one reason. */
    private static final class Engine {
        final String name;
        final String status;
        final Map<String, Object> thrown;
        /** The classes its JVMs held, of a suite that runs as a queue. */
        final Set<String> held = new HashSet<>();

        Engine(String name, String status, Map<String, Object> thrown) {
            this.name = name;
            this.status = status;
            this.thrown = thrown;
        }
    }

    private final Map<String, Engine> engines = new LinkedHashMap<>();
    /** The classes an engine found and passed over, with its name. */
    private final Map<String, String> passedOver = new TreeMap<>();
    /** The classes listed as tests in which no engine found one once they were to run. */
    private final Set<String> unfound = new TreeSet<>();
    /** The classes listed for their shape alone, which may hold no test. */
    private final Set<String> guessed = new HashSet<>();
    /** Those of {@link #guessed} that held none, and whether they declare one. */
    private final Map<String, Boolean> empty = new TreeMap<>();
    /** Whether anything but an engine ended or was skipped. */
    private boolean heard;

    /** The listing named {@code classes} by their shape: no engine was asked about them. */
    synchronized void guessed(Set<String> classes) {
        guessed.addAll(classes);
    }

    /**
     * Takes {@code e} of a test JVM holding class {@code held} (null for a suite in one JVM) when it
     * is about an engine or a class that did not run, and no case of the run.
     */
    synchronized boolean took(Map<String, Object> e, @Nullable String held) {
        String kind = J.str(e, "event", "");
        if (kind.equals("unrun")) {
            unrun(J.str(e, "class", ""), J.str(e, "engine"), J.bool(e, "test"));
            return true;
        }
        boolean finished = kind.equals("finished");
        if (!finished && !kind.equals("skipped")) return false;
        if (!isEngine(J.str(e, "uniqueId", ""))) {
            heard = true;
            return false;
        }
        String status = J.str(e, "status", "");
        if (finished && !status.equals("SUCCESSFUL")) {
            String name = J.str(e, "display", J.str(e, "uniqueId", ""));
            Map<String, Object> thrown = J.map(e, "throwable");
            Engine engine = engines.computeIfAbsent(
                    name + "\n" + J.str(thrown, "message", ""), k -> new Engine(name, status, thrown));
            if (held != null) engine.held.add(held);
        }
        return true;
    }

    private void unrun(String name, @Nullable String engine, boolean test) {
        if (engine != null) passedOver.put(name, engine);
        else if (guessed.contains(name)) empty.put(name, test);
        else unfound.add(name);
    }

    /** Whether {@code uniqueId} is an engine's own node, at the top or under a suite. */
    static boolean isEngine(String uniqueId) {
        return uniqueId.startsWith("[engine:", uniqueId.lastIndexOf("/[") + 1);
    }

    /** {@code classes} run again, every one for null: what was owed of them is forgotten. */
    synchronized void again(@Nullable Set<String> classes) {
        if (classes == null) {
            engines.clear();
            passedOver.clear();
            unfound.clear();
            empty.clear();
            return;
        }
        passedOver.keySet().removeAll(classes);
        unfound.removeAll(classes);
        empty.keySet().removeAll(classes);
        engines.values().removeIf(e -> e.held.removeAll(classes) && e.held.isEmpty());
    }

    /** Whether the run owes anything so far. */
    synchronized boolean any() {
        return !engines.isEmpty() || !passedOver.isEmpty() || !unfound.isEmpty();
    }

    /** A case with no result for each engine that did not pass, and for each class no engine ran. */
    synchronized List<Map<String, Object>> cases() {
        List<Map<String, Object>> out = new ArrayList<>();
        Map<String, String> over = new TreeMap<>(passedOver);
        for (Engine e : engines.values()) {
            List<String> classes = new ArrayList<>();
            over.forEach((c, engine) -> {
                if (engine.equals(e.name)) classes.add(c);
            });
            over.keySet().removeAll(classes);
            String why = J.str(e.thrown, "message", "");
            String said = "the test engine " + e.name + (e.status.equals("ABORTED") ? " gave up: " : " failed: ")
                    + (why.isBlank() ? J.str(e.thrown, "class", "it gave no reason") : why)
                    + (classes.isEmpty() ? "" : "; not run: " + named(classes));
            Map<String, Object> c = aborted(e.name, said, e.thrown);
            c.put("selector", Map.of()); // no selection reaches an engine: only the whole run does
            out.add(c);
        }
        over.forEach((c, engine) -> out.add(aborted(
                c,
                "the test engine " + engine + " found this class and ended without running it or saying it skipped it",
                Map.of())));
        for (String c : unfound) {
            out.add(aborted(
                    c, "listed as a test class, but no test engine found a test in it when it was to run", Map.of()));
        }
        return out;
    }

    private static Map<String, Object> aborted(String container, String message, Map<String, Object> thrown) {
        return J.obj(
                "test",
                J.obj("container", new ArrayList<Object>(List.of(container))),
                "outcome",
                "aborted",
                "message",
                message,
                "exception",
                J.str(thrown, "class"),
                "stack",
                J.str(thrown, "stack"));
    }

    /**
     * A run of classes listed for their shape, none of which held a test, says so to {@code warn} as
     * the runner says it of a suite in one JVM: an error when one of them declares a test.
     */
    synchronized void emptyRun(Consumer<Map<String, Object>> warn) {
        if (heard || empty.isEmpty() || any()) return;
        List<String> declare = empty.keySet().stream().filter(c -> empty.get(c)).toList();
        boolean none = declare.isEmpty();
        List<String> classes = none ? List.copyOf(empty.keySet()) : declare;
        warn.accept(J.obj(
                "code",
                none ? RunnerWarnings.NO_TEST_CLASSES : RunnerWarnings.NO_TESTS,
                "message",
                (none ? "no test classes: no test in " : "no test was found in classes that declare some: ")
                        + named(classes)));
    }

    /** {@code classes}, the first of them by name and the rest by number. */
    private static String named(List<String> classes) {
        int n = Math.min(classes.size(), NAMED);
        return String.join(", ", classes.subList(0, n))
                + (classes.size() > n ? " and " + (classes.size() - n) + " more" : "");
    }
}
