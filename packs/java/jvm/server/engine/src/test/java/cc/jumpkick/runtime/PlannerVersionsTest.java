// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.ReleaseSources;
import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * The suite's classpath reads the versioned classes the way a JDK reads a multi-release jar, and a
 * release set with a module descriptor patches the module the main classes form.
 */
class PlannerVersionsTest {

    @Test
    void an_entry_compiles_at_its_release_raised_to_the_module_s() {
        assertThat(PlannerVersions.compileRelease(new ReleaseSources(11, List.of("a")), 17))
                .isEqualTo(17);
        assertThat(PlannerVersions.compileRelease(new ReleaseSources(21, List.of("a")), 17))
                .isEqualTo(21);
    }
}
