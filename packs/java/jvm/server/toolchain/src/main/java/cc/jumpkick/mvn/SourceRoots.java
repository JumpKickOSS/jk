// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.model.ReleaseSources;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.apache.maven.model.Model;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * Which directories the module's main and test compiles read beside the layout's own, each written
 * once: Maven's {@code <sourceDirectory>}, the roots build-helper adds and those a compiler execution
 * names for itself ({@code <compileSourceRoots>}, which take the place of all the others). A root of a
 * {@code [java.multi-release]} entry is that entry's alone; what jk cannot say is a row.
 */
final class SourceRoots {

    private static final String MAIN = "src/main/java";
    private static final String TESTS = "src/test/java";

    /** Main source directories jk's layouts read by themselves. */
    private static final Set<String> LAYOUT =
            Set.of(MAIN, "src", "src/main/kotlin", "src/main/groovy", "src/main/scala");

    private SourceRoots() {}

    /** Replaces the roots build-helper adds to the main compile, {@code extra}, by those the main compile reads. */
    static void main(
            Model model,
            @Nullable Path baseDir,
            Map<String, String> generatorOutputs,
            List<String> extra,
            ImportReport.Builder report) {
        Set<String> added = new LinkedHashSet<>();
        for (String root : extra) added.add(normal(root));
        String main = normal(SourceTreePlugins.moduleRelative(PluginFacts.mainSourceDirectory(model), baseDir));
        Set<String> taken = new LinkedHashSet<>();
        for (CompilerRuns.Run run : CompilerRuns.of(model, false)) {
            Set<String> own = named(run, baseDir, generatorOutputs, report);
            if (own.isEmpty()) {
                taken.add(main);
                taken.addAll(added);
            } else {
                taken.addAll(own);
            }
        }
        Map<String, Integer> versioned = new LinkedHashMap<>();
        for (ReleaseSources entry : MultiReleasePlugins.map(model, ImportReport.builder())) {
            if (entry.include().isEmpty()) entry.src().forEach(src -> versioned.put(normal(src), entry.release()));
        }
        extra.clear();
        for (String root : taken) {
            Integer release = versioned.get(root);
            if (release != null) {
                report.warning("build-helper-maven-plugin adds " + root + " to the main compile too: written under"
                        + " [java.multi-release] " + release
                        + " alone, so the classes of the module's own level compile"
                        + " without it");
            } else if (!root.equals(MAIN) && !(root.equals(main) && (LAYOUT.contains(main) || !holds(baseDir, main)))) {
                extra.add(root);
            }
        }
        for (String root : added) {
            if (!taken.contains(root) && !versioned.containsKey(root))
                report.warning("build-helper-maven-plugin adds " + root
                        + ", which no compile takes (<compileSourceRoots> name others): not imported");
        }
        if (extra.contains(main) && !taken.contains(MAIN))
            reportLayout("<sourceDirectory>", main, MAIN, baseDir, report);
    }

    /** As {@link #main} for the tests; their {@code <testSourceDirectory>} is written by the caller. */
    static void tests(
            Model model,
            @Nullable Path baseDir,
            Map<String, String> generatorOutputs,
            List<String> extra,
            ImportReport.Builder report) {
        Set<String> roots = new LinkedHashSet<>();
        for (String root : extra) roots.add(normal(root));
        // A list on the plugin reaches both compiles: one the main compile has too is that one's.
        Set<String> mains = new LinkedHashSet<>();
        for (CompilerRuns.Run run : CompilerRuns.of(model, false))
            mains.addAll(named(run, baseDir, generatorOutputs, ImportReport.builder()));
        for (CompilerRuns.Run run : CompilerRuns.of(model, true)) {
            Set<String> own = named(run, baseDir, generatorOutputs, report);
            own.removeAll(mains);
            roots.addAll(own);
        }
        boolean layout = roots.remove(TESTS);
        extra.clear();
        extra.addAll(roots);
        String declared = PluginFacts.testSourceDirectory(model);
        if (declared != null && !layout) reportLayout("<testSourceDirectory>", declared, TESTS, baseDir, report);
    }

    private static void reportLayout(
            String element, String declared, String layout, @Nullable Path baseDir, ImportReport.Builder report) {
        if (!holds(baseDir, layout)) return;
        report.warning(element + " " + declared + ": Maven leaves " + layout
                + " out, and JumpKick compiles it as well; move or remove its sources");
    }

    private static boolean holds(@Nullable Path baseDir, String root) {
        return baseDir != null && Languages.anySourceUnder(baseDir.resolve(root), ".java");
    }

    /** The {@code <compileSourceRoots>} of {@code run}, less what a generator writes; one below {@code target} is a row. */
    private static Set<String> named(
            CompilerRuns.Run run,
            @Nullable Path baseDir,
            Map<String, String> generatorOutputs,
            ImportReport.Builder report) {
        Set<String> out = new LinkedHashSet<>();
        Xpp3Dom list = run.config() == null ? null : run.config().getChild("compileSourceRoots");
        if (list == null) return out;
        for (Xpp3Dom child : list.getChildren()) {
            String value = PluginFacts.usable(PluginFacts.text(child));
            if (value == null) continue;
            String root = normal(SourceTreePlugins.moduleRelative(value, baseDir));
            if (generatorOutputs.keySet().stream().anyMatch(g -> root.equals(g) || root.startsWith(g + "/"))) continue;
            if (root.startsWith("target/")) {
                report.warning("maven-compiler-plugin execution " + run.id() + " <compileSourceRoots> " + root
                        + ": not imported; what writes it is no step of the JumpKick build");
                continue;
            }
            out.add(root);
        }
        return out;
    }

    /** {@code root} without {@code .} segments and a closing slash. */
    private static String normal(String root) {
        try {
            String path = Path.of(root).normalize().toString().replace('\\', '/');
            return path.isEmpty() ? "." : path;
        } catch (InvalidPathException e) {
            return root;
        }
    }
}
