// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Path;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.Function;

/** The manifests of one import as the next verb reads them: what jk refuses is the import's to say. */
final class WrittenManifests {

    private WrittenManifests() {}

    /**
     * Reads {@code texts}, the JVM modules' manifests of the build at {@code root}, as jk will, and
     * says as an error what it refuses: a value it does not take, or a member that is neither one of
     * them nor one of {@code frontEnds}.
     */
    static void check(
            Map<Path, String> texts,
            Set<String> frontEnds,
            Path root,
            Function<Path, String> shown,
            ImportReport.Builder out) {
        Map<Path, JkBuild> read = new LinkedHashMap<>();
        texts.forEach((file, text) -> {
            Path dir = file.getParent();
            try {
                LibraryCatalog catalog = dir == null ? LibraryCatalog.layered() : LibraryCatalog.forProject(dir);
                read.put(file, JkBuildParser.parse(text, catalog));
            } catch (JkBuildParseException refused) {
                out.error(refusal(shown.apply(file), String.valueOf(refused.getMessage())));
            }
        });
        JkBuild top = read.get(root);
        if (top == null || read.size() != texts.size()) return;
        Set<String> known = new HashSet<>(frontEnds);
        if (top.workspace() != null) known.addAll(top.workspace().dependencies().keySet());
        for (JkBuild build : read.values()) {
            known.add(build.project().name());
            known.add(build.project().group() + ":" + build.project().name());
        }
        read.forEach((file, build) -> {
            for (List<Dependency> deps : build.dependencies().byScope().values()) {
                for (Dependency d : deps) {
                    if (!d.isWorkspace() || known.contains(LeftOut.named(d))) continue;
                    out.error(refusal(shown.apply(file), "no member or shared dependency `" + LeftOut.named(d) + "`"));
                }
            }
        });
    }

    /** A row naming the libraries of a front end's POM, for which its manifest, the node pack's, has no table. */
    static void frontEndLibraries(JkBuild build, String file, ImportReport.Builder out) {
        Set<String> libraries = new TreeSet<>();
        for (Scope scope : Scope.values()) {
            if (scope == Scope.PLATFORM || scope == Scope.MANAGED) continue;
            for (Dependency d : build.dependencies().of(scope)) libraries.add(LeftOut.named(d));
        }
        if (libraries.isEmpty()) return;
        out.warning(file + ": a front end, which jk builds with npm: its dependencies " + String.join(", ", libraries)
                + " are not written; declare them in the module that needs them");
    }

    private static String refusal(String file, String why) {
        return file + ": jk does not read what the import wrote: " + why + ". Correct that line";
    }
}
