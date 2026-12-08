// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.process;

import java.io.Closeable;
import java.io.IOException;

/**
 * Use a resource and close it, as try-with-resources does, except that the body's throwable is the
 * one that comes out whatever the close throws. try-with-resources adds the close's throwable to the
 * body's as suppressed, and {@link Throwable#addSuppressed} refuses the throwable itself with an
 * {@code IllegalArgumentException: Self-suppression not permitted} that replaces both. A JVM out of
 * heap throws the one {@link OutOfMemoryError} instance it keeps for when it cannot make another, so
 * a body and a close that both fail of the heap throw the same instance, and a worker that dies of
 * its heap would then die of an {@code IllegalArgumentException}, in words that name no heap.
 */
public final class Closing {

    private Closing() {}

    /** A body that uses a resource. */
    @FunctionalInterface
    public interface Body<R, T, E extends Exception> {
        T apply(R resource) throws E;
    }

    /**
     * {@code body} applied to {@code resource}, which is closed after it whatever the body did. When
     * the body throws, that throwable comes out, with the close's added as suppressed when it is
     * another; when only the close throws, the close's comes out.
     */
    public static <R extends Closeable, T, E extends Exception> T use(R resource, Body<R, T, E> body)
            throws E, IOException {
        T result;
        try {
            result = body.apply(resource);
        } catch (Throwable failed) {
            closeAfter(resource, failed);
            throw failed;
        }
        resource.close();
        return result;
    }

    /** Close {@code resource} after {@code failed}: whatever the close throws joins it, or goes. */
    private static void closeAfter(Closeable resource, Throwable failed) {
        try {
            resource.close();
        } catch (Throwable closing) {
            if (closing == failed) return;
            try {
                failed.addSuppressed(closing);
            } catch (Throwable noRoom) {
                // No heap to record it in: the body's throwable still says what happened.
            }
        }
    }
}
