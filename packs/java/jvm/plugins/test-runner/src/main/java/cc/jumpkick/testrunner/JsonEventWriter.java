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
 * <p>The file is one of a run of pieces ({@link #piece}): at {@value #PIECE_BYTES} bytes an empty
 * line ends it and the events go on in the next, so the parent, which deletes each piece it has
 * read, holds what it has not read yet and no more. Guava's tests name each of a million cases by a
 * path of a kilobyte: 3.4 GB of events.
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

    /** The size at which a piece ends. */
    static final int PIECE_BYTES = 16 << 20;

    /** The first piece; null for a stream that is no file. */
    private final @Nullable Path file;

    private OutputStream out;
    private int piece;
    private long size;
    private long events;
    private @Nullable IOException broken;

    /** The writer over {@code file}, which the parent made. */
    public JsonEventWriter(Path file) throws IOException {
        this(file, new FileOutputStream(file.toFile(), true));
    }

    JsonEventWriter(OutputStream out) {
        this(null, out);
    }

    private JsonEventWriter(@Nullable Path file, OutputStream out) {
        this.file = file;
        this.out = out;
    }

    /** Piece {@code n} of the results that begin in {@code file}, piece 0. */
    public static Path piece(Path file, int n) {
        return n == 0 ? file : file.resolveSibling(file.getFileName() + "." + n);
    }

    @Override
    public synchronized void write(EventType type, Map<String, Object> payload) throws IOException {
        Map<String, Object> event = new LinkedHashMap<>();
        event.put("event", type.wire());
        event.putAll(payload);
        if (type == EventType.RETURNED) event.put("events", events);
        events++;
        try {
            byte[] line = (JsonOut.string(event) + "\n").getBytes(StandardCharsets.UTF_8);
            out.write(line);
            size += line.length;
            if (file != null && size >= PIECE_BYTES) nextPiece(file);
        } catch (IOException e) {
            if (broken == null) broken = e;
            throw e;
        }
    }

    /** Go on in the next piece, there before the one that ends says so. */
    private void nextPiece(Path file) throws IOException {
        OutputStream next = new FileOutputStream(piece(file, piece + 1).toFile());
        try {
            out.write('\n');
            out.close();
        } catch (IOException e) {
            next.close();
            throw e;
        }
        out = next;
        piece++;
        size = 0;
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
