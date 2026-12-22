// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.testing.ShortTempDirs;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.TestPlan;

/**
 * Pins this suite's working directory to an empty temp directory for the test JVM's life.
 *
 * <p>The JVM's own is the module inside the checkout, and a session no test gave a directory works
 * there: its build history is then the checkout's, whose identity is read from {@code git}, which a
 * suite may not touch ({@code HermeticReads}).
 *
 * <p>Registered in {@code META-INF/services}, so it runs before the first test and before any
 * session is made.
 */
public final class OutsideTheCheckout implements TestExecutionListener {

    @Override
    public void testPlanExecutionStarted(TestPlan testPlan) {
        try {
            WorkingDirectory.pin(Files.createTempDirectory(ShortTempDirs.root(), "cwd-"));
        } catch (IOException e) {
            throw new UncheckedIOException("creating the suite's working directory", e);
        }
    }
}
