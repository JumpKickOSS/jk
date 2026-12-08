// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.process;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.catchThrowable;

import java.io.Closeable;
import java.io.IOException;
import org.junit.jupiter.api.Test;

/** A resource used and closed: the body's throwable comes out whatever the close throws. */
class ClosingTest {

    /** A resource whose close throws {@code thrown}; counts its closes. */
    private static final class Failing implements Closeable {
        final Throwable thrown;
        int closes;

        Failing(Throwable thrown) {
            this.thrown = thrown;
        }

        @Override
        public void close() throws IOException {
            closes++;
            if (thrown instanceof IOException e) throw e;
            if (thrown instanceof RuntimeException e) throw e;
            if (thrown instanceof Error e) throw e;
        }
    }

    private static final class Quiet implements Closeable {
        int closes;

        @Override
        public void close() {
            closes++;
        }
    }

    /**
     * A JVM out of heap throws the one instance it keeps for the purpose from the body and from the
     * close: that error comes out, not try-with-resources' "Self-suppression not permitted".
     */
    @Test
    void theSameErrorFromTheBodyAndTheCloseIsTheBodys() {
        OutOfMemoryError heap = new OutOfMemoryError("Java heap space");
        Failing resource = new Failing(heap);
        Throwable thrown = catchThrowable(() -> Closing.use(resource, r -> {
            throw heap;
        }));
        assertThat(thrown).isSameAs(heap);
        assertThat(heap.getSuppressed()).isEmpty();
        assertThat(resource.closes).isEqualTo(1);
    }

    @Test
    void anotherThrowableFromTheCloseIsSuppressedUnderTheBodys() {
        IOException closing = new IOException("socket gone");
        Failing resource = new Failing(closing);
        IllegalStateException body = new IllegalStateException("body");
        Throwable thrown = catchThrowable(() -> Closing.use(resource, r -> {
            throw body;
        }));
        assertThat(thrown).isSameAs(body);
        assertThat(body.getSuppressed()).containsExactly(closing);
    }

    @Test
    void aCloseThatFailsAfterTheBodyDidNotIsTheFailure() {
        IOException closing = new IOException("socket gone");
        assertThatThrownBy(() -> Closing.use(new Failing(closing), r -> "done")).isSameAs(closing);
    }

    @Test
    void theBodysResultComesBackAndTheResourceIsClosedOnce() throws IOException {
        Quiet resource = new Quiet();
        Integer result = Closing.use(resource, r -> 42);
        assertThat(result).isEqualTo(42);
        assertThat(resource.closes).isEqualTo(1);
    }

    @Test
    void aCheckedExceptionOfTheBodyComesOutAsItIs() {
        Quiet resource = new Quiet();
        IOException body = new IOException("read");
        assertThatThrownBy(() -> Closing.use(resource, r -> {
                    throw body;
                }))
                .isSameAs(body);
        assertThat(resource.closes).isEqualTo(1);
    }
}
