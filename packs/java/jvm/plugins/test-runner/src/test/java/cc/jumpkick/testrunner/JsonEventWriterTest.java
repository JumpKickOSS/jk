// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.stream.IntStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JsonEventWriterTest {

    @TempDir
    Path dir;

    /** Tests interrupt their thread; a channel would close under the write. */
    @Test
    void an_interrupted_thread_still_writes() throws Exception {
        Path file = dir.resolve("r");
        try (JsonEventWriter w = new JsonEventWriter(file)) {
            Thread.currentThread().interrupt();
            w.write(EventType.STARTED, Map.of("n", 1));
            w.write(EventType.FINISHED, Map.of("n", 1));
        } finally {
            assertThat(Thread.interrupted()).isTrue();
        }
        assertThat(Files.readAllLines(file)).hasSize(2);
    }

    @Test
    void parallel_events_are_whole_lines_and_counted() throws Exception {
        Path file = dir.resolve("r");
        try (JsonEventWriter w = new JsonEventWriter(file)) {
            IntStream.range(0, 2_000).parallel().forEach(i -> {
                try {
                    w.write(EventType.STARTED, Map.of("n", i));
                } catch (IOException e) {
                    throw new AssertionError(e);
                }
            });
            w.write(EventType.RETURNED, Map.of("exit", 0));
        }
        assertThat(Files.readAllLines(file))
                .hasSize(2_001)
                .allMatch(l -> l.startsWith("{\"event\":") && l.endsWith("}"))
                .last()
                .asString()
                .contains("\"events\":2000");
    }

    /** An event the disk refused is counted among those written, so the parent misses it. */
    @Test
    void an_event_that_was_not_written_is_counted_and_kept() throws Exception {
        StringBuilder wrote = new StringBuilder();
        OutputStream full = new OutputStream() {
            private boolean first = true;

            @Override
            public void write(int b) {
                throw new AssertionError("an event is one write");
            }

            @Override
            public void write(byte[] b) throws IOException {
                if (first) {
                    first = false;
                    throw new IOException("No space left on device");
                }
                wrote.append(new String(b, StandardCharsets.UTF_8));
            }
        };
        try (JsonEventWriter w = new JsonEventWriter(full)) {
            assertThat(w.broken()).isNull();
            assertThatThrownBy(() -> w.write(EventType.FINISHED, Map.of())).hasMessageContaining("No space");
            w.write(EventType.RETURNED, Map.of("exit", 0));
            assertThat(w.broken()).hasMessageContaining("No space");
        }
        assertThat(wrote).contains("\"events\":1");
    }
}
