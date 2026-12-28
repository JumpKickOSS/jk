// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.env;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * Where a probed class's {@code System.getenv} calls land. Each lookup is answered from this JVM's
 * environment and noted: the variable's name, whether it had a value, the test class running and the
 * class that asked. What a suite looked up keys its result. Values are never written.
 *
 * <p>The two {@code getenv} methods carry {@code System.getenv}'s exact names and descriptors:
 * {@link EnvProbe} repoints a class's reference to {@code java/lang/System} at this class and leaves
 * the rest of the call as compiled.
 */
public final class EnvLookups {

    /** The system property the test runner sets to the class whose tests are running. */
    public static final String CURRENT_TEST = "jk.test.class";

    /** How a lookup that found a value is written. */
    public static final String SET = "set";

    /** How a lookup that found nothing is written. */
    public static final String UNSET = "unset";

    /** The name a whole-map read is noted under. */
    public static final String WHOLE_MAP = "*";

    private static final Set<String> SEEN = ConcurrentHashMap.newKeySet();

    private static final StackWalker WALKER = StackWalker.getInstance(StackWalker.Option.RETAIN_CLASS_REFERENCE);

    private static final RecordingEnv VIEW = new RecordingEnv();

    private EnvLookups() {}

    /** {@code System.getenv(name)}, noted. */
    public static @Nullable String getenv(String name) {
        String value = lookup(name);
        note(name, value != null);
        return value;
    }

    /**
     * {@code System.getenv()}, noted as a listing of the names: a view whose values are noted as they
     * are read, so a value read through the map keys the suite as a lookup by name does, and the
     * listing keys only the names present.
     */
    public static Map<String, String> getenv() {
        note(WHOLE_MAP, true);
        return VIEW;
    }

    /** {@code name}'s value: what the test wrote for itself, else this JVM's own. */
    private static @Nullable String lookup(String name) {
        RecordingEnv.Edits edits = VIEW.edits();
        return edits.written() ? find(edits, name) : System.getenv(name);
    }

    /** The names this JVM can see. */
    static Set<String> names() {
        RecordingEnv.Edits edits = VIEW.edits();
        return new LinkedHashSet<>(
                edits.written() ? edits.keySet() : System.getenv().keySet());
    }

    private static @Nullable String find(Map<String, String> vars, String name) {
        String v = vars.get(name);
        if (v != null || !WINDOWS) return v;
        for (Map.Entry<String, String> e : vars.entrySet()) {
            if (e.getKey().equalsIgnoreCase(name)) return e.getValue();
        }
        return null;
    }

    /**
     * Whether variable names compare without case, as Windows compares them. The probe runs on the
     * boot class path with the JDK alone, so it asks the file system's separator rather than jk's
     * host predicate.
     */
    private static final boolean WINDOWS = File.separatorChar == '\\';

    private static void note(String name, boolean set) {
        String test = currentTest();
        String caller = WALKER.walk(frames -> frames.skip(2)
                .findFirst()
                .map(f -> f.getDeclaringClass().getName())
                .orElse(""));
        SEEN.add(test + '\t' + caller + '\t' + name + '\t' + (set ? SET : UNSET));
    }

    /** The running test class; "" when a security manager the test installed refuses the property, which is not its own lookup. */
    private static String currentTest() {
        try {
            return System.getProperty(CURRENT_TEST, "");
        } catch (SecurityException refused) {
            return "";
        }
    }

    /** Writes every lookup noted so far to {@code file}, one per line: an empty file says the probe ran and saw none. */
    static void writeTo(Path file) {
        try {
            Files.createDirectories(file.getParent());
            String lines = SEEN.isEmpty() ? "" : String.join("\n", SEEN) + "\n";
            Files.write(file, lines.getBytes(StandardCharsets.UTF_8));
        } catch (IOException | RuntimeException ignored) {
            // a diagnostic the JVM could not write is a diagnostic not given, never a failed suite
        }
    }
}
