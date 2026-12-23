// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.ReleaseSources;
import java.util.jar.Attributes;
import org.jspecify.annotations.Nullable;

/**
 * {@code compile-versions}: each {@code [java.multi-release]} source set compiled against the main
 * classes into its own class directory, which the jar carries under {@code META-INF/versions/<N>/}
 * and the module's own tests see ahead of the main classes when their JDK is at least {@code N}.
 *
 * <p>An entry compiles at {@code --release max(N, java)}: javac cannot read the main classes at a
 * lower level, and a JDK that loads the jar is already at least the module's own level.
 */
public final class PlannerVersions {

    /** The jar attribute a JDK needs before it reads {@code META-INF/versions/}. */
    static final String MULTI_RELEASE = Attributes.Name.MULTI_RELEASE.toString();

    private PlannerVersions() {}

    public static boolean declared(@Nullable JkBuild project) {
        return project != null && project.build().isMultiRelease();
    }

    /** The {@code --release} an entry compiles at: its own, raised to the module's. */
    static int compileRelease(ReleaseSources entry, int moduleRelease) {
        return Math.max(entry.release(), moduleRelease);
    }
}
