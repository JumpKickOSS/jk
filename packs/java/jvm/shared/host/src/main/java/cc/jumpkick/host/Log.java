// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import cc.jumpkick.host.time.Clock;
import java.io.PrintStream;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.LocalTime;
import java.time.ZoneId;
import java.time.format.DateTimeFormatter;
import java.util.Locale;
import java.util.Optional;
import java.util.function.UnaryOperator;
import java.util.logging.Formatter;
import java.util.logging.Handler;
import java.util.logging.Level;
import java.util.logging.LogRecord;
import java.util.logging.Logger;
import org.jspecify.annotations.Nullable;

/**
 * The one logger a jk process writes through: four levels ({@code debug}, {@code info}, {@code
 * warn}, {@code error}), a {@code key=value} suffix for structured detail, and {@link #install},
 * which binds one stream, one line format and one redaction. jk's lines are written here, through
 * no logging framework: a JVM that runs a project's tests holds the project's own {@link
 * System.LoggerFinder} and {@code java.util.logging} configuration, and both are the project's to
 * set off. A process nothing installs (the pack host, a test JVM) writes to {@code System.err} at
 * the level {@value #LEVEL_PROPERTY} names, {@code info} when it names none.
 */
public final class Log {

    /** The system property naming the level a process nothing {@linkplain #install installs} logs at. */
    public static final String LEVEL_PROPERTY = "jk.log.level";

    private static final DateTimeFormatter TIME = DateTimeFormatter.ofPattern("HH:mm:ss.SSS", Locale.ROOT);

    private Log() {}

    private static volatile Sink sink = requested(System.getProperty(LEVEL_PROPERTY));

    /** What a process nothing installs logs to: {@code System.err}, at the level {@code name} spells. */
    static Sink requested(@Nullable String name) {
        return new Sink(null, level(name).orElse(System.Logger.Level.INFO), UnaryOperator.identity());
    }

    /** True when a {@link #debug} line would be written; guards detail that is costly to build. */
    public static boolean debugEnabled() {
        return sink.writes(System.Logger.Level.DEBUG);
    }

    public static void debug(String message, @Nullable Object... detail) {
        log(System.Logger.Level.DEBUG, message, null, detail);
    }

    public static void debug(String message, Throwable cause) {
        log(System.Logger.Level.DEBUG, message, cause);
    }

    public static void info(String message, @Nullable Object... detail) {
        log(System.Logger.Level.INFO, message, null, detail);
    }

    public static void warn(String message, @Nullable Object... detail) {
        log(System.Logger.Level.WARNING, message, null, detail);
    }

    public static void warn(String message, Throwable cause) {
        log(System.Logger.Level.WARNING, message, cause);
    }

    public static void error(String message, @Nullable Object... detail) {
        log(System.Logger.Level.ERROR, message, null, detail);
    }

    public static void error(String message, Throwable cause) {
        log(System.Logger.Level.ERROR, message, cause);
    }

    /**
     * Structured detail as a {@code " key=value key=value"} suffix from alternating keys and
     * values; a value with whitespace is quoted so a line stays splittable on spaces.
     */
    public static String detail(@Nullable Object... pairs) {
        if (pairs.length == 0) return "";
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < pairs.length; i += 2) {
            String value = i + 1 < pairs.length ? String.valueOf(pairs[i + 1]) : "";
            boolean quote = value.isEmpty() || value.chars().anyMatch(Character::isWhitespace);
            sb.append(' ').append(pairs[i]).append('=');
            if (quote) sb.append('"').append(value.replace("\"", "\\\"")).append('"');
            else sb.append(value);
        }
        return sb.toString();
    }

    /** The level {@code name} spells ({@code debug|info|warn|error}, any case); empty otherwise. */
    public static Optional<System.Logger.Level> level(@Nullable String name) {
        if (name == null) return Optional.empty();
        return switch (name.strip().toLowerCase(Locale.ROOT)) {
            case "debug" -> Optional.of(System.Logger.Level.DEBUG);
            case "info" -> Optional.of(System.Logger.Level.INFO);
            case "warn", "warning" -> Optional.of(System.Logger.Level.WARNING);
            case "error" -> Optional.of(System.Logger.Level.ERROR);
            default -> Optional.empty();
        };
    }

    /** {@link #install(PrintStream, System.Logger.Level, UnaryOperator)} on this process's {@code System.err}. */
    public static void install(System.Logger.Level level, UnaryOperator<String> redact) {
        install(System.err, level, redact);
    }

    /**
     * Write jk's records at {@code level} or above to {@code out}, and with them every record at INFO
     * or above that code in this process logs through {@code java.util.logging}: each is one {@code
     * HH:mm:ss.SSS LEVEL message} line (a cause follows as its stack), and the whole text passes
     * through {@code redact} first. The level is jk's alone on purpose: at DEBUG the JDK's HTTP
     * server and TLS internals would otherwise drown jk's lines. Replaces whatever handlers {@code
     * java.util.logging} had, so a JVM that runs a project's own code never calls it; calling it
     * again re-binds.
     */
    public static void install(PrintStream out, System.Logger.Level level, UnaryOperator<String> redact) {
        Sink bound = new Sink(out, level, redact);
        sink = bound;
        OtherLoggers.bind(bound);
    }

    private static void log(
            System.Logger.Level level, String message, @Nullable Throwable cause, @Nullable Object... detail) {
        Sink to = sink;
        if (!to.writes(level)) return;
        to.write(level, detail.length == 0 ? message : message + detail(detail), cause, Clock.SYSTEM.instant());
    }

    /**
     * Where lines go ({@code null}: whatever {@code System.err} is when one is written), from which
     * level on, and through which redaction.
     */
    record Sink(@Nullable PrintStream out, System.Logger.Level from, UnaryOperator<String> redact) {

        boolean writes(System.Logger.Level level) {
            return level.getSeverity() >= from.getSeverity();
        }

        /**
         * One record as {@code HH:mm:ss.SSS LEVEL message\n[stack]}, redacted as one text. It is
         * formatted and redacted on the logging thread before the stream's lock is taken, so threads
         * logging at once wait only for each other's writes. A record whose redaction fails is
         * withheld, and that is said in its place.
         */
        void write(System.Logger.Level level, String message, @Nullable Throwable cause, Instant at) {
            StringBuilder sb = new StringBuilder();
            String head = TIME.format(LocalTime.ofInstant(at, ZoneId.systemDefault())) + " " + name(level) + " ";
            sb.append(head).append(message).append('\n');
            if (cause != null) {
                StringWriter stack = new StringWriter();
                cause.printStackTrace(new PrintWriter(stack));
                sb.append(stack);
            }
            String text;
            try {
                text = redact.apply(sb.toString());
            } catch (RuntimeException e) {
                text = head + "a line was withheld: its redaction failed with "
                        + e.getClass().getName() + "\n";
            }
            PrintStream to = out == null ? System.err : out;
            byte[] bytes = text.getBytes(StandardCharsets.UTF_8);
            synchronized (to) {
                to.write(bytes, 0, bytes.length);
                to.flush();
            }
        }

        private static String name(System.Logger.Level level) {
            return switch (level) {
                case ERROR, OFF -> "ERROR";
                case WARNING -> "WARN ";
                case INFO -> "INFO ";
                case ALL, TRACE, DEBUG -> "DEBUG";
            };
        }
    }

    /**
     * What a tool in this process logs through {@code java.util.logging}, written as jk's lines are.
     * A class of its own, so that nothing of {@code java.util.logging} loads until {@link #install}
     * asks for it. Closing the handler leaves the stream open: a worker's stderr is its engine's to read.
     */
    private static final class OtherLoggers extends Handler {
        private static final Formatter MESSAGES = new Formatter() {
            @Override
            public String format(LogRecord record) {
                return formatMessage(record);
            }
        };

        private final Sink sink;

        private OtherLoggers(Sink sink) {
            this.sink = sink;
            setLevel(Level.ALL);
        }

        static void bind(Sink sink) {
            Logger root = Logger.getLogger("");
            for (Handler h : root.getHandlers()) {
                h.flush();
                root.removeHandler(h);
            }
            root.addHandler(new OtherLoggers(sink));
            root.setLevel(Level.INFO);
        }

        @Override
        public void publish(LogRecord record) {
            if (!isLoggable(record)) return;
            sink.write(level(record.getLevel()), MESSAGES.format(record), record.getThrown(), record.getInstant());
        }

        private static System.Logger.Level level(Level level) {
            int severity = level.intValue();
            if (severity >= Level.SEVERE.intValue()) return System.Logger.Level.ERROR;
            if (severity >= Level.WARNING.intValue()) return System.Logger.Level.WARNING;
            if (severity >= Level.INFO.intValue()) return System.Logger.Level.INFO;
            return System.Logger.Level.DEBUG;
        }

        @Override
        public void flush() {}

        @Override
        public void close() {}
    }
}
