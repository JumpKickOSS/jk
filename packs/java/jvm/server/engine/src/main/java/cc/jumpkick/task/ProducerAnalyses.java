// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

/**
 * The Zinc analyses of the compiles that produced a compile classpath's jk-built entries — a
 * sibling's jar or classes directory, the module's own main classes under its test compile — as
 * the consumer's worker wants them: entry to the producer's analysis file. The worker answers
 * Zinc's per-entry lookup from these, so a real API change in a producer invalidates the
 * consumer's classes one producer class at a time rather than every class that touched the jar.
 *
 * <p>A compile's incremental state is keyed by its output directory ({@link ActionKey#stateDir}),
 * and that directory is named from the entry alone, so a producer contributes the same analysis
 * whether the classpath carries its jar or its classes directory, and no workspace index is
 * consulted.
 *
 * <p>This is a hint to the worker and never part of the compile's identity: the compile is keyed on
 * the entries' ABI, a hit stays a hit whatever analyses exist, and the worker itself checks that an
 * analysis still describes the classes on disk before trusting it.
 */
public final class ProducerAnalyses {

    /** The analysis file inside a compile's incremental state dir. */
    public static final String ANALYSIS_FILE = "zinc";

    private ProducerAnalyses() {}
}
