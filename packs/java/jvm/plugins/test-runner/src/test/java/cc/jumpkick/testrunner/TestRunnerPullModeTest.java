// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.catchThrowable;

import java.io.BufferedReader;
import java.io.StringReader;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The pull worker's exit code says whether its session ran to completion. Test outcomes travel
 * as events; a worker that exited non-zero is one the driver counts as dead with work owed.
 */
class TestRunnerPullModeTest {

    private final AtomicInteger nudges = new AtomicInteger();

    @Test
    void done_ends_the_session_with_exit_zero(@TempDir Path dir) throws Exception {
        List<EventType> events = new ArrayList<>();
        int exit = TestRunner.runPullMode(args(dir), recording(events), reader("DONE\n"), nudges::incrementAndGet);
        assertThat(exit).isZero();
        assertThat(events).containsExactly(EventType.READY);
        assertThat(nudges).as("the parent is told to read what it is asked").hasValue(1);
    }

    @Test
    void input_that_ends_without_done_is_a_vanished_driver(@TempDir Path dir) throws Exception {
        int exit = TestRunner.runPullMode(args(dir), recording(new ArrayList<>()), reader(""), nudges::incrementAndGet);
        assertThat(exit).isEqualTo(1);
    }

    @Test
    void unknown_commands_are_skipped_not_fatal(@TempDir Path dir) throws Exception {
        List<EventType> events = new ArrayList<>();
        int exit =
                TestRunner.runPullMode(args(dir), recording(events), reader("PING\nDONE\n"), nudges::incrementAndGet);
        assertThat(exit).isZero();
        assertThat(events).containsExactly(EventType.READY);
    }

    /**
     * A JVM out of heap throws the one OutOfMemoryError instance it keeps for the purpose, from the
     * session and again from the channel's close: the worker dies of that error, whose words the
     * driver reads as a heap death, not of "Self-suppression not permitted".
     */
    @Test
    void the_heap_error_comes_out_when_the_channel_close_throws_it_too(@TempDir Path dir) {
        OutOfMemoryError heap = new OutOfMemoryError("Java heap space");
        BufferedReader channel = new BufferedReader(new StringReader("")) {
            @Override
            public String readLine() {
                throw heap;
            }

            @Override
            public void close() {
                throw heap;
            }
        };
        Throwable thrown = catchThrowable(() ->
                TestRunner.runPullMode(args(dir), recording(new ArrayList<>()), channel, nudges::incrementAndGet));
        assertThat(thrown).isSameAs(heap);
    }

    /** The channel's token comes from the environment; the command line names only the address. */
    @Test
    void the_command_line_names_the_channel_but_never_its_token(@TempDir Path dir) {
        assertThat(args(dir).commands()).isEqualTo("127.0.0.1:1");
        assertThatThrownBy(() -> TestRunner.Args.parse(new String[] {
                    "--pull", "--scan-classpath=" + dir, "--results=r", "--commands=127.0.0.1:1", "--token=secret"
                }))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("unknown arg: --token=");
    }

    private static TestRunner.Args args(Path dir) {
        return TestRunner.Args.parse(
                new String[] {"--pull", "--worker=7", "--scan-classpath=" + dir, "--results=r", "--commands=127.0.0.1:1"
                });
    }

    private static BufferedReader reader(String stdin) {
        return new BufferedReader(new StringReader(stdin));
    }

    private static EventWriter recording(List<EventType> into) {
        return new EventWriter() {
            @Override
            public void write(EventType type, Map<String, Object> payload) {
                into.add(type);
            }

            @Override
            public void close() {}
        };
    }
}
