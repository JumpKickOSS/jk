// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.AccessDeniedException;
import java.nio.file.FileSystemException;
import java.nio.file.NoSuchFileException;
import org.junit.jupiter.api.Test;

/** Which failures of Zinc's store are worth another try on Windows. */
class SharingViolationTest {

    @Test
    void a_denial_is_a_lock_however_deep_it_is() {
        assertThat(ZincWorkdir.isSharingViolation(new FileSystemException("a", null, "in use")))
                .isTrue();
        assertThat(ZincWorkdir.isSharingViolation(
                        new RuntimeException(new IOException(new AccessDeniedException("a")))))
                .isTrue();
    }

    /** A workdir pruned mid-compile: another try would delete the analysis and hide what is wrong. */
    @Test
    void a_file_that_is_not_there_is_no_lock() {
        assertThat(ZincWorkdir.isSharingViolation(new RuntimeException(new NoSuchFileException("a"))))
                .isFalse();
        assertThat(ZincWorkdir.isSharingViolation(new IOException("other"))).isFalse();
    }
}
