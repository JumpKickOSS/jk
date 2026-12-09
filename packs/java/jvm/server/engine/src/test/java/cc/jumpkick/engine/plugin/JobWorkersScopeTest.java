// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.JkThreads;
import java.io.InputStream;
import java.io.OutputStream;
import org.junit.jupiter.api.Test;

class JobWorkersScopeTest {

    /** A process that is never started: register and unregister only hold it. */
    private static final class Held extends Process {
        @Override
        public OutputStream getOutputStream() {
            return OutputStream.nullOutputStream();
        }

        @Override
        public InputStream getInputStream() {
            return InputStream.nullInputStream();
        }

        @Override
        public InputStream getErrorStream() {
            return InputStream.nullInputStream();
        }

        @Override
        public int waitFor() {
            return 0;
        }

        @Override
        public int exitValue() {
            return 0;
        }

        @Override
        public void destroy() {}
    }

    /** A fork registers to the scope bound where it starts, on whatever pool it runs. */
    @Test
    void aForkOnAPoolRegistersToTheScopeOfTheRequestThatSubmittedIt() throws Exception {
        WorkerScope scope = new WorkerScope(7_331_008L);
        Process held = new Held();
        scope.run(() -> JkThreads.io().submit(() -> JobWorkers.register(held)).get());
        assertThat(scope.trackedCount()).isEqualTo(1);
        scope.run(() -> JobWorkers.unregister(held));
        assertThat(scope.trackedCount()).isZero();
    }
}
