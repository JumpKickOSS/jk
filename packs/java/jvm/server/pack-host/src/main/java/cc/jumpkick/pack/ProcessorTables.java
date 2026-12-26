// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.util.EnumSet;
import java.util.Set;

/**
 * Which of a member's two processor tables a compile's processor path is read from. The main sources
 * and the fixtures read {@code [java.processor-dependencies]} alone. The tests read {@code
 * [java.test-processor-dependencies]} beside it, or alone under that table's {@code inherit = false},
 * as Maven's {@code testCompile} reads its own {@code annotationProcessorPaths}.
 */
final class ProcessorTables {

    private ProcessorTables() {}

    /** The tables the main compile's path ({@code tests}: the test compile's) is read from. */
    static Set<Scope> of(JkBuild b, boolean tests) {
        if (!tests) return EnumSet.of(Scope.PROCESSOR);
        return b.dependencies().testProcessorsInherit()
                ? ClasspathResolver.PROCESSOR_PATH
                : EnumSet.of(Scope.TEST_PROCESSOR);
    }

    /** Whether those tables name a processor. */
    static boolean any(JkBuild b, boolean tests) {
        return of(b, tests).stream()
                .anyMatch(scope -> !b.dependencies().of(scope).isEmpty());
    }

    /**
     * Whether the compile's processors are what its tables say, rather than what its class path holds:
     * they name one, or the tests' table says it is all the tests run.
     */
    static boolean declared(JkBuild b, boolean tests) {
        return any(b, tests) || tests && !b.dependencies().testProcessorsInherit();
    }
}
