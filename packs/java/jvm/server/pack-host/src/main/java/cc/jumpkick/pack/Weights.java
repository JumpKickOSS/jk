// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.Set;

/**
 * What a compile or a suite is expected to run for, before jkd remembers a run of it ({@code
 * cost.weight}): milliseconds on a 7-core machine, from the member's own sources. jkd orders a job's
 * ready actions by the longest remaining chain of these (its remembered walls once it has them) and
 * keeps cores free for a chain far longer than the rest; the figures steer order alone. assertj-core
 * (3,754 test sources) set the rates: its test compile 12.7 s alone, its 3,496 classes 14 s in one
 * JVM.
 */
final class Weights {
    /** A javac compile's milliseconds per source file. */
    static final int COMPILE_MS_PER_SOURCE = 4;

    /** A suite's milliseconds per test source, in one JVM. */
    static final int TEST_MS_PER_SOURCE = 4;

    private Weights() {}

    /** The main compile's weight: its Java sources under the member's main roots. */
    static long compileMain(Members.Member m) {
        Set<Path> roots = new LinkedHashSet<>();
        for (String r : Langs.roots(m, Part.MAIN)) roots.add(m.dir().resolve(r).normalize());
        long n = 0;
        for (Path root : roots) n += CaseLaunches.countFiles(root, ".", ".java");
        return Math.max(1, n * COMPILE_MS_PER_SOURCE);
    }

    /** The test compile's weight, for {@code sources} test sources ({@link CaseLaunches#testSources}). */
    static long compileTest(int sources) {
        return Math.max(1, (long) sources * COMPILE_MS_PER_SOURCE);
    }

    /** A suite's weight, for {@code sources} test sources. */
    static long test(int sources) {
        return Math.max(1, (long) sources * TEST_MS_PER_SOURCE);
    }
}
