// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.io.FileOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The events as JSON lines, appended to a file of their own that the parent made and reads as it
 * grows ({@link #RESULTS}). The file is opened before any test class loads and nothing a test prints
 * reaches it: {@code System.out}, whatever a test puts in its place, a child that inherits the
 * streams and a native write to descriptor 1 all go elsewhere. A line is one write to the operating
 * system, so what was written before the JVM died is there however it died, on every system.
 *
 * <p>A {@link FileOutputStream}, not a channel: a channel closes when the writing thread is
 * interrupted, and tests interrupt their thread.
 *
 * <p>The last event says how many came before it ({@code events}), each counted before it is
 * encoded, so one that failed to be written is missed by the parent, never passed over.
 */
public final class JsonEventWriter implements EventWriter {

    /** The argument that names the file the events go to. */
    public static final String RESULTS = "--results=";

    private final OutputStream out;
    private long events;
    private @Nullable IOException broken;

    /** The writer over {@code file}, which the parent made. */
    public JsonEventWriter(Path file) throws IOException {
        this(new FileOutputStream(file.toFile(), true));
    }

    JsonEventWriter(OutputStream out) {
        this.out = out;
    }

    @Override
    public synchronized void write(EventType type, Map<String, Object> payload) throws IOException {
        Map<String, Object> event = new LinkedHashMap<>();
        event.put("event", type.wire());
        event.putAll(payload);
        if (type == EventType.RETURNED) event.put("events", events);
        events++;
        try {
            out.write((JsonOut.string(event) + "\n").getBytes(StandardCharsets.UTF_8));
        } catch (IOException e) {
            if (broken == null) broken = e;
            throw e;
        }
    }

    /** Why an event could not be written; null while every one was. */
    synchronized @Nullable IOException broken() {
        return broken;
    }

    @Override
    public synchronized void close() throws IOException {
        out.close();
    }
}
