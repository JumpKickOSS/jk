// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import com.sun.source.util.JavacTask;
import com.sun.source.util.TaskListener;

/** A measurement aid (TestLazyFactsSpike): the compile worker's reference listener, as ProvenanceJavac adds it. */
public final class BenchRefs {
    private BenchRefs() {}

    public static TaskListener listener(JavacTask task, References.Names names) {
        return new References(task, names);
    }
}
