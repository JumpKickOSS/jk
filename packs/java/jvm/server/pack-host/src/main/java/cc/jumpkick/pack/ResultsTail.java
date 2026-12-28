// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Cuts;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.testrunner.JsonEventWriter;
import java.io.ByteArrayOutputStream;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * What one child JVM tells this host, read as the JVM writes it: a file this host makes and the
 * child appends to, a JSON line an event: a test JVM's results ({@link JsonEventWriter}), a plugin
 * worker's replies ({@link PluginFork}). Nothing the child prints is in it, and nothing else holds it open, so once the JVM has exited it is whole: what the JVM wrote before it
 * died is read, however it died.
 *
 * <p>An empty line says the child goes on in the next file ({@link JsonEventWriter#piece}); the one it
 * ends is deleted once read, so a run of a million cases keeps only what is still to be read.
 *
 * <p>A look every {@value #LOOK_MS} ms finds what is new; {@link #look} asks for one now, for a JVM
 * that waits on the answer.
 */
final class ResultsTail implements AutoCloseable {

    /** How often the file is looked at while its JVM runs. */
    static final long LOOK_MS = 50;

    private final Path file;
    private @Nullable Future<?> reader;

    /** Guarded by this. */
    private boolean asked;

    private volatile boolean ended;
    /** The events read. Written by the reader alone. */
    private volatile long read;
    /** Why something in the file is no event; null while everything was. */
    private volatile @Nullable String unread;

    /** The results of a JVM not started yet, in {@code file}, made here, empty. */
    ResultsTail(Path file) throws IOException {
        this.file = file;
        Files.write(file, new byte[0]);
    }

    /** End {@code jvm}'s command line with the runner's argument that names the file. */
    void attach(ProcessBuilder jvm) {
        List<String> command = new ArrayList<>(jvm.command());
        command.add(JsonEventWriter.RESULTS + file);
        jvm.command(command);
    }

    /** Read from now on: {@code each} takes every event, in order, on a thread of the tail's. */
    void start(Consumer<Map<String, Object>> each) throws IOException {
        startLines(line -> take(line, each));
    }

    /** {@link #start}, each event as the JSON it was written in. */
    void startLines(Consumer<String> each) throws IOException {
        InputStream first = new FileInputStream(file.toFile());
        reader = JkThreads.platform().submit(() -> {
            try {
                InputStream in = first;
                for (int piece = 0; read(in, each); piece++) {
                    drop(piece);
                    in = new FileInputStream(
                            JsonEventWriter.piece(file, piece + 1).toFile());
                }
            } catch (IOException | RuntimeException e) {
                unread = "reading them failed: " + e;
            }
        });
    }

    /** Read one file to its end and close it; whether another follows. */
    private boolean read(InputStream file, Consumer<String> each) throws IOException {
        try (InputStream in = file) {
            return readLines(in, each);
        }
    }

    /** Delete piece {@code n}, read; and the one before, which Windows may have held for its writer. */
    private void drop(int n) {
        for (int i = Math.max(0, n - 1); i <= n; i++) {
            try {
                Files.deleteIfExists(JsonEventWriter.piece(file, i));
            } catch (IOException held) {
                // Its writer has not closed it yet: the next turn, or whoever made the folder, deletes it.
            }
        }
    }

    private boolean readLines(InputStream in, Consumer<String> each) throws IOException {
        ByteArrayOutputStream line = new ByteArrayOutputStream();
        byte[] buf = new byte[64 << 10];
        while (true) {
            // Asked before the read: what the JVM wrote before its end is there by now.
            boolean last = ended;
            for (int n; (n = in.read(buf)) > 0; ) {
                int from = 0;
                for (int i = 0; i < n; i++) {
                    if (buf[i] != '\n') continue;
                    line.write(buf, from, i - from);
                    from = i + 1;
                    if (line.size() == 0) return true;
                    each.accept(line.toString(StandardCharsets.UTF_8));
                    line.reset();
                }
                line.write(buf, from, n - from);
            }
            if (last) {
                if (line.size() > 0) unread = "the last one is cut short";
                return false;
            }
            synchronized (this) {
                try {
                    if (!asked && !ended) wait(LOOK_MS);
                } catch (InterruptedException e) {
                    throw new IOException("interrupted", e);
                }
                asked = false;
            }
        }
    }

    private void take(String line, Consumer<Map<String, Object>> each) {
        Map<String, Object> event;
        try {
            event = Rpc.asMap(MiniJson.parse(line));
        } catch (RuntimeException e) {
            unread = "one is no event: " + Cuts.head(line, 80);
            return;
        }
        read++;
        each.accept(event);
    }

    /** Look now. */
    synchronized void look() {
        asked = true;
        notifyAll();
    }

    /** The JVM has exited: read what is left of its results. Returns once all of it was taken. */
    void end() throws InterruptedException {
        synchronized (this) {
            ended = true;
            notifyAll();
        }
        Future<?> r = reader;
        if (r == null) return;
        try {
            r.get();
        } catch (ExecutionException e) {
            unread = "reading them failed: " + e.getCause();
        }
    }

    /**
     * What is missing of the results once they ended, the runner having said {@code said} events
     * came before its last: null when nothing is.
     */
    @Nullable
    String missing(long said) {
        long lost = said + 1 - read;
        String why = unread;
        if (lost == 0 && why == null) return null;
        String n = lost > 0 ? lost + " of the " + (said + 1) + " events the test JVM wrote were not read" : "";
        if (why == null) return n;
        return n.isEmpty() ? why : n + " (" + why + ")";
    }

    /** Why something the child wrote could not be read; null when all of it was. */
    @Nullable
    String unread() {
        return unread;
    }

    /** Stop reading at what is there now, whatever the JVM still writes. */
    @Override
    public synchronized void close() {
        ended = true;
        notifyAll();
    }
}
