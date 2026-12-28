// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.testrunner.EventType;
import cc.jumpkick.testrunner.JsonEventWriter;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ResultsTailTest {

    @TempDir
    Path dir;

    private final List<Object> seen = Collections.synchronizedList(new ArrayList<>());

    /** A line longer than any buffer, one written in two halves, one of many bytes a character. */
    @Test
    void every_line_is_one_event_however_it_is_written() throws Exception {
        String wide = "é世".repeat(200_000);
        try (ResultsTail tail = started()) {
            append("{\"n\":1}\n{\"n\":");
            append("2}\n{\"n\":\"" + wide + "\"}\n");
            tail.end();
            assertThat(seen).containsExactly(1L, 2L, wide);
            assertThat(tail.missing(2)).isNull();
        }
    }

    /** What was written while nothing read is there at the end, and a look is answered at once. */
    @Test
    void a_look_reads_before_the_next_turn() throws Exception {
        CountDownLatch first = new CountDownLatch(1);
        ResultsTail tail = new ResultsTail(dir.resolve("r"));
        append("{\"n\":1}\n");
        tail.start(e -> {
            seen.add(e.get("n"));
            first.countDown();
        });
        tail.look();
        assertThat(first.await(10, TimeUnit.SECONDS)).isTrue();
        append("{\"n\":2}\n");
        tail.end();
        assertThat(seen).containsExactly(1L, 2L);
    }

    @Test
    void what_is_missing_is_said() throws Exception {
        try (ResultsTail tail = started()) {
            append("{\"n\":1}\n");
            tail.end();
            assertThat(tail.missing(0)).isNull();
            assertThat(tail.missing(2)).isEqualTo("2 of the 3 events the test JVM wrote were not read");
        }
        try (ResultsTail tail = started()) {
            append("{\"n\":1}\nnot json\n");
            tail.end();
            assertThat(tail.missing(1)).contains("1 of the 2 events", "one is no event: not json");
        }
        try (ResultsTail tail = started()) {
            append("{\"n\":1}\n{\"n\"");
            tail.end();
            assertThat(tail.missing(0)).isEqualTo("the last one is cut short");
        }
    }

    /** A long run's results come in pieces: each event once and in order, and what is read is gone. */
    @Test
    void the_pieces_of_a_long_run_are_read_and_deleted() throws Exception {
        Path results = dir.resolve("r");
        String wide = "w".repeat(1 << 20);
        int events = 100;
        List<Object> texts = Collections.synchronizedList(new ArrayList<>());
        try (ResultsTail tail = new ResultsTail(results)) {
            tail.start(e -> {
                seen.add(e.get("n"));
                texts.add(e.get("text"));
            });
            try (JsonEventWriter w = new JsonEventWriter(results)) {
                for (long i = 0; i < events; i++) w.write(EventType.STARTED, Map.of("n", i, "text", wide));
                w.write(EventType.RETURNED, Map.of("n", (long) events));
            }
            tail.end();
            assertThat(tail.missing(events)).isNull();
        }
        assertThat(seen).hasSize(events + 1).isSorted();
        assertThat(texts.subList(0, events)).containsOnly(wide);
        try (var left = Files.list(dir)) {
            assertThat(left.toList()).as("only the piece it ended in").hasSize(1);
        }
    }

    /** A result this host could not take is one it lost, never one it passed over. */
    @Test
    void a_reader_that_fails_is_a_loss() throws Exception {
        try (ResultsTail tail = new ResultsTail(dir.resolve("r"))) {
            append("{\"n\":1}\n");
            tail.start(e -> {
                throw new IllegalStateException("no room");
            });
            tail.end();
            assertThat(tail.missing(0)).contains("no room");
        }
    }

    private ResultsTail started() throws Exception {
        ResultsTail tail = new ResultsTail(dir.resolve("r"));
        tail.start(e -> seen.add(e.get("n")));
        return tail;
    }

    private void append(String text) throws Exception {
        Files.writeString(dir.resolve("r"), text, StandardOpenOption.APPEND);
    }
}
