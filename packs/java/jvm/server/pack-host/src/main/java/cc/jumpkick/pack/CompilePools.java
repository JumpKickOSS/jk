// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.ReleaseSources;
import java.nio.file.Path;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * Which worker pool compiles a level. A javac knows the levels up to its own JDK's, so {@code
 * --release 27} needs JDK 27, and the pack's host and workers run on the oldest JDK they are built
 * for ({@link PackHostMain#RUNTIME_LEVEL}) unless only a newer one is installed. A level this JVM's
 * JDK knows compiles where it always did, in the host ({@link PackWorkerMain#POOL_JAVAC}) or the
 * languages' worker ({@link Langs#POOL}). A newer one compiles in the same worker program launched
 * on the member's own JDK, which jkd bound at or above that level: the pools {@link #JAVAC_MEMBER}
 * and {@link #LANGS_MEMBER}, whose launch names no level of its own, so jkd starts one on the JDK
 * the action names. No worker of theirs exists until such a member compiles.
 */
final class CompilePools {

    private CompilePools() {}

    /** The role of the request for a JDK newer than the member's own ({@code ToolchainRequest.role}). */
    static final String ROLE = "compile";

    /** The compiler's worker on the member's own JDK. */
    static final String JAVAC_MEMBER = PackWorkerMain.POOL_JAVAC + "-member";

    /** The Kotlin, Groovy and Scala compilers' worker on the member's own JDK. */
    static final String LANGS_MEMBER = Langs.POOL + "-member";

    /** The pool whose javac compiles {@code level}. */
    static String javac(int level) {
        return above(level) ? JAVAC_MEMBER : PackWorkerMain.POOL_JAVAC;
    }

    /** The pool whose Kotlin, Groovy or Scala compiler compiles {@code level}. */
    static String langs(int level) {
        return above(level) ? LANGS_MEMBER : Langs.POOL;
    }

    /** Whether {@code level} is newer than the JDK this host and its workers run on. */
    static boolean above(int level) {
        return level > Runtime.version().feature();
    }

    /** The newest level of {@code m}'s main compile, its {@code [java.multi-release]} entries among them. */
    static int newestMain(Members.Member m) {
        int newest = m.release();
        for (ReleaseSources e : m.build().build().multiRelease()) newest = Math.max(newest, e.release());
        return newest;
    }

    /** The newest level {@code m} compiles anything for: its main compile's and its tests'. */
    static int newest(Members.Member m) {
        return Math.max(newestMain(m), TestJdk.testRelease(m));
    }

    /**
     * {@code m}'s request for a JDK that knows its {@link #newest} level, when neither this host's
     * JDK nor the member's own (at {@code [java] version} or above) must: a {@code
     * [java.multi-release]} entry or a {@code [java.javac.test] release} above both. Null for every
     * other member.
     */
    static @Nullable Map<String, Object> request(Members.Member m) {
        int newest = newest(m);
        if (!above(newest) || newest <= m.release()) return null;
        String level = Integer.toString(newest);
        return J.obj("kind", JdkToolchain.KIND, "role", ROLE, "request", level, "level", level);
    }

    /** What {@code m} compiles for that {@code jdk} does not know, and what to do; null when it knows it all. */
    static @Nullable String unknownLevel(Members.Member m, Planner.Jdk jdk) {
        int newest = newest(m);
        if (!above(newest) || Planner.feature(Path.of(jdk.home())) >= newest) return null;
        return m.name() + ": not built: it compiles for Java " + newest + ", and no JDK " + newest
                + " or later is installed or could be downloaded (offline, toolchain-download refused, or none in"
                + " the catalog): install one with `jk toolchain install jdk " + newest + "`, or lower "
                + (newest == m.release()
                        ? "[java] version"
                        : newest == newestMain(m) ? "the [java.multi-release] entry" : "[java.javac.test] release");
    }
}
