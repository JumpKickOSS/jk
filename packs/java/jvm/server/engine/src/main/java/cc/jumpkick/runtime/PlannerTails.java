// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.layout.ModuleLayout;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Declared packaging tails (assembly / minified / sources / javadoc) and terminal re-root.
 */
public final class PlannerTails {

    private PlannerTails() {}

    // ---- tail steps ----------------------------------------------------

    /**
     * The manifest attributes the fat jar is written with, and therefore the {@code manifest:} token
     * in its key: the {@code [java.manifest]} table. A fresh mutable map.
     */
    public static Map<String, String> assemblyAttributes(JkBuild project) {
        Map<String, String> attrs = new LinkedHashMap<>(project.manifest());
        if (PlannerVersions.declared(project)) attrs.putIfAbsent(PlannerVersions.MULTI_RELEASE, "true");
        return attrs;
    }

    /**
     * The roots the sources jar holds: every language's main root, then the {@code [java.build]
     * extra-src} and plugin-contributed roots the compile reads, less any nested in an earlier one.
     */
    public static List<Path> sourceJarRoots(JkBuild project, Path moduleRoot, boolean compact) {
        List<Path> roots = new ArrayList<>(ModuleLayout.mainSourceRoots(moduleRoot, compact));
        for (Path extra : PlannerCompile.extraSourceDirs(project, moduleRoot)) {
            Path abs = extra.toAbsolutePath().normalize();
            if (roots.stream().noneMatch(r -> abs.startsWith(r.toAbsolutePath().normalize()))) roots.add(extra);
        }
        return roots;
    }
}
