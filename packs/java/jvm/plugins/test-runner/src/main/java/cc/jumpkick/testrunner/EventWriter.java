// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.io.IOException;
import java.util.Map;

/**
 * Where the runner's events go: to the parent ({@link JsonEventWriter}), or a list in a test. Called
 * from any thread a test runs on.
 */
public interface EventWriter extends AutoCloseable {

    /** Emit one event. */
    void write(EventType type, Map<String, Object> payload) throws IOException;

    @Override
    void close() throws IOException;
}
