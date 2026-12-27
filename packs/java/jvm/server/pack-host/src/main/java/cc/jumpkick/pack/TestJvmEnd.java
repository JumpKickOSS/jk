// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Os;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Consumer;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * How one test JVM's end reads as far as memory goes: from its heap mark and its own lines
 * (stdout and stderr), fed as they arrive ({@link #line}).
 *
 * <p>HotSpot runs {@code -XX:OnOutOfMemoryError} (the heap mark, {@code SuiteHeapRun}) the first
 * time the VM itself fails an allocation, never for an error a test constructs, and prints first,
 * on stdout, {@code # java.lang.OutOfMemoryError: <what>}: the mark says the VM ran out, the line
 * says of what. It marks Metaspace, the compressed class space and an array longer than the VM
 * allows as it marks the heap, and none of those is cured by a larger heap. It does not mark every
 * heap exhaustion either: an allocation in an {@code InternalOOMEMark} (a deoptimisation's
 * reallocation of scalar-replaced objects, a compile's class loading) fails without the report, and
 * a JVM whose heap a test filled for good can meet nothing but those before it dies. A JVM that
 * dies of an error then says so in words the JVM itself prints ({@link #deathMessage}): the
 * uncaught exception's line, HotSpot's own when the handler could not even print (the starved shape,
 * no message: {@code Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler
 * in thread "jk-test-runner"}), the runner's header, or the line {@code ExitOnOutOfMemoryError} and
 * {@code CrashOnOutOfMemoryError} print. Those name what ran out when the heap left room to say it.
 */
final class TestJvmEnd {

    /** What a test JVM ran out of. */
    enum Kind {
        /** Not a memory death, as far as the JVM said. */
        NONE(""),
        HEAP("heap"),
        METASPACE("Metaspace (more heap does not cure it: raise -XX:MaxMetaspaceSize in [java.test] jvm-args)"),
        DIRECT("direct buffer memory (more heap does not cure it: raise -XX:MaxDirectMemorySize in [java.test]"
                + " jvm-args)"),
        THREADS("native threads (more heap does not cure it: the machine's or the account's thread limit)"),
        ARRAY("room for one array larger than the JVM allows (more heap does not cure it)"),
        /** An OutOfMemoryError of some other words. */
        OTHER("memory");

        /** What ran out, said after "ran out of". */
        final String what;

        Kind(String what) {
            this.what = what;
        }
    }

    /** The prefix of HotSpot's line before it runs the OnOutOfMemoryError command. */
    static final String REPORTED = "# java.lang.OutOfMemoryError: ";

    private static final String OOME = "java.lang.OutOfMemoryError";

    private static final String UNCAUGHT = "Exception in thread \"main\" ";
    private static final String RUNNER = "jk-test-runner: ";

    /** The runner's header for an error: its class name, then its message. */
    private static final Pattern RUNNER_SAID = Pattern.compile(RUNNER + "[\\w$]+(\\.[\\w$]+)+(: |$)");

    /** What HotSpot's report named; null when it printed none. */
    private @Nullable String reported;

    /** The message of the JVM's death by OutOfMemoryError: "" for none (starved); null when it said no such death. */
    private @Nullable String died;

    /** What the JVM said it died of when that was no lack of memory ({@link #deathLine}); null when it said nothing. */
    private @Nullable String deathLine;

    /** One line the JVM printed (stdout or stderr: the pumps call this at once). */
    synchronized void line(String line) {
        if (reported == null && line.startsWith(REPORTED)) {
            reported = line.substring(REPORTED.length()).strip();
            return;
        }
        if (deathLine == null) deathLine = deathLine(line);
        String message = deathMessage(line);
        // The first death that names its cause; a starved one after it names nothing more.
        if (message != null && (died == null || died.isEmpty())) died = message;
    }

    /**
     * What {@code line} says the JVM's runner ended by, when it is such a line and names no lack of memory
     * (which {@link #kind} reads): an error no one caught on the main thread, or the runner's own line for
     * one it caught (a service file on the tests' class path that names a class not there, a launcher that does not link). An error on
     * any other thread is the tests' business and ends nothing.
     */
    static @Nullable String deathLine(String line) {
        if (deathMessage(line) != null) return null;
        if (line.startsWith(UNCAUGHT)) return line.substring(UNCAUGHT.length()).strip();
        return RUNNER_SAID.matcher(line).lookingAt()
                ? line.substring(RUNNER.length()).strip()
                : null;
    }

    /** {@link #deathLine} as the end of a sentence; "" when the JVM said nothing of its end. */
    synchronized String cause() {
        return deathLine == null ? "" : ": " + deathLine;
    }

    /**
     * What the JVM, exited {@code exit} by itself, ended of, as the end of a sentence: what it said it
     * died of, or the signal its status names; "" when nothing says (a call to exit says nothing).
     */
    synchronized String words(int exit) {
        if (exit == 0) return "";
        if (deathLine != null) return cause();
        if (kind(false) != Kind.NONE) return before();
        return exit > 128 && exit < 160 && !Os.isWindows()
                ? ": signal " + (exit - 128) + " ended it, and the tests after it never ran"
                : "";
    }

    /**
     * The message of the OutOfMemoryError {@code line} says the JVM died of ("" when the line names
     * none), or null when it is no such line. Only the JVM's own shapes, at the line's start: a
     * test that prints an error it caught is not a death.
     */
    static @Nullable String deathMessage(String line) {
        String rest;
        if (line.startsWith("Exception in thread \"")) {
            int at = line.indexOf("\" " + OOME);
            if (at < 0) return null;
            rest = line.substring(at + 2 + OOME.length());
        } else if (line.startsWith("Exception: " + OOME + " thrown from the UncaughtExceptionHandler")) {
            return "";
        } else if (line.startsWith("Terminating due to " + OOME)) {
            rest = line.substring("Terminating due to ".length() + OOME.length());
        } else if (line.startsWith("Aborting due to " + OOME)) {
            rest = line.substring("Aborting due to ".length() + OOME.length());
        } else if (line.startsWith("jk-test-runner: " + OOME)) {
            rest = line.substring("jk-test-runner: ".length() + OOME.length());
        } else {
            return null;
        }
        if (rest.startsWith(":")) return rest.substring(1).strip();
        return rest.isBlank() ? "" : null;
    }

    /**
     * What the JVM ran out of, {@code marked} when it left its heap mark: the message of the error
     * it died of where it named one, else what HotSpot reported, else the heap when it marked or died
     * of an OutOfMemoryError it could not even name (a heap too full to print the message); {@link
     * Kind#NONE} when the JVM said nothing of memory.
     */
    synchronized Kind kind(boolean marked) {
        if (died != null && !died.isEmpty()) return of(died);
        if (reported != null) return of(reported);
        return marked || died != null ? Kind.HEAP : Kind.NONE;
    }

    /**
     * Whether the JVM {@code who}, {@code marked} or not, ran out of the heap, which a larger one
     * cures; {@code unmarked} is set when only its words said so. A JVM that ran out of something a
     * larger heap does not cure is said to have, to {@code error}.
     */
    synchronized boolean heap(String who, boolean marked, AtomicBoolean unmarked, Consumer<String> error) {
        Kind kind = kind(marked);
        if (kind == Kind.HEAP) {
            if (!marked) unmarked.set(true);
            return true;
        }
        if (kind != Kind.NONE) {
            String named = named();
            error.accept(
                    who + " ran out of " + kind.what + (kind == Kind.OTHER && !named.isEmpty() ? ": " + named : ""));
        }
        return false;
    }

    /**
     * What the JVM, taken for hung, had run out of before, as the end of a sentence; "" when it said
     * nothing of memory. A test that catches the error and blocks hangs of it.
     */
    synchronized String before() {
        Kind kind = kind(false);
        if (kind == Kind.NONE) return "";
        String named = named();
        return "; it had run out of " + kind.what + (kind == Kind.OTHER && !named.isEmpty() ? ": " + named : "");
    }

    /** The message the JVM named what ran out with: its death's, else HotSpot's report; "" for none. */
    synchronized String named() {
        if (died != null && !died.isEmpty()) return died;
        return reported == null ? "" : reported;
    }

    /** Whether the JVM left no heap mark yet died of the heap: read from its words alone. */
    synchronized boolean unmarked(boolean marked) {
        return !marked && kind(false) == Kind.HEAP;
    }

    /** What an OutOfMemoryError's {@code message} says ran out. */
    static Kind of(String message) {
        String m = message.strip();
        if (m.isEmpty()
                || m.startsWith("Java heap space")
                || m.startsWith("GC overhead limit exceeded")
                // the runner's own, when the tests' thread died of an error it could not record
                || m.startsWith("the tests' thread ended before its tests did")) {
            return Kind.HEAP;
        }
        if (m.startsWith("Metaspace") || m.startsWith("Compressed class space")) return Kind.METASPACE;
        if (m.contains("direct buffer memory")) return Kind.DIRECT;
        if (m.contains("native thread")) return Kind.THREADS;
        if (m.startsWith("Requested array size exceeds VM limit")
                || m.startsWith("Required array length")
                || m.startsWith("Required length exceeds")) {
            return Kind.ARRAY;
        }
        return Kind.OTHER;
    }
}
