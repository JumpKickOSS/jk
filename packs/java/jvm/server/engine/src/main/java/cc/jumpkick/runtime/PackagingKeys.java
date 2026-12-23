// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.SourcesMode;
import cc.jumpkick.runtime.base.CompileSupport;
import java.nio.file.Path;
import java.util.Map;
import java.util.Set;

/** What a packaged artifact is made from, derived once for every packager. */
public final class PackagingKeys {

    private PackagingKeys() {}

    // ---- package-assembly ------------------------------------------------------------------

    /** The application assembly's package relocations. */
    public static Map<String, String> relocate(JkBuild project) {
        return project.relocate();
    }

    // ---- library artefacts: package-sources + package-javadoc -----------------------------------

    /** Plugin {@code exec-mode}s whose artifact is run, not depended on. */
    private static final Set<String> RUNNABLE = Set.of("jar", "binary", "device");

    /**
     * Whether {@code jk package} writes the sources and javadoc jars beside the module jar. A
     * library is a module with main sources, no {@code [java.application]} table and no plugin packaging
     * that produces something runnable (an APK, a Boot or Quarkus jar); {@code sources = "always"}
     * forces the pair for any module, application included. A coordinator root packages nothing.
     */
    public static boolean libraryArtifacts(JkBuild project, Path moduleDir) {
        if (project.project().sourcesMode() == SourcesMode.ALWAYS) return true;
        if (project.isApplication()) return false;
        if (PluginBuild.shape(project, moduleDir)
                .map(p -> RUNNABLE.contains(p.execMode()))
                .orElse(false)) {
            return false;
        }
        return !CompileSupport.coordinatorOnly(project, moduleDir) && CompileSupport.hasSources(moduleDir);
    }
}
