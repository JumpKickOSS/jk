// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.UnmappedGenerators;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * The tasks of one Gradle project that generate the sources a source set compiles and that no
 * import rule maps: one error for each plugin's, or each jk table's, however many tasks it has.
 */
final class GradleGenerators {

    private final GradleModel.Project project;
    private final Predicate<String> imported;
    private final Set<String> said = new HashSet<>();

    /** @param imported whether an import rule maps what writes the directory given */
    GradleGenerators(GradleModel.Project project, Predicate<String> imported) {
        this.project = project;
        this.imported = imported;
    }

    /** Reports what generates {@code s}'s sources; the source roots of it that this accounts for are returned. */
    Set<String> report(GradleModel.SourceSet s, ImportReport.Builder report) {
        Set<String> accounted = new HashSet<>();
        Map<List<String>, Set<String>> tasks = new LinkedHashMap<>();
        List<String> dirs = new ArrayList<>(s.java());
        dirs.addAll(s.generated());
        for (String dir : dirs) {
            List<GradleModel.Producer> writers = project.producers().getOrDefault(dir, List.of());
            if (writers.isEmpty() || imported.test(dir)) continue;
            accounted.add(dir);
            for (GradleModel.Producer w : writers) {
                String table = UnmappedGenerators.tableFor(w.type());
                String plugin = w.plugin() == null ? "" : w.plugin();
                // The tests compile with what the main classes' row names already.
                if (said.add(w.task()))
                    tasks.computeIfAbsent(List.of(plugin, table == null ? "" : table), k -> new LinkedHashSet<>())
                            .add(w.task());
            }
        }
        tasks.forEach((by, names) -> report.error(UnmappedGenerators.row(
                who(by.getFirst(), names), names.size() > 1, s.name().equals("test"), blank(by.getLast()))));
        return accounted;
    }

    /** {@code Gradle's tasks compileJjtree, compileJavacc (plugin org.javacc.javacc)}. */
    private static String who(String plugin, Set<String> tasks) {
        return "Gradle's task" + (tasks.size() > 1 ? "s " : " ") + String.join(", ", tasks)
                + (plugin.isEmpty() ? "" : " (plugin " + plugin + ")");
    }

    private static @Nullable String blank(String table) {
        return table.isEmpty() ? null : table;
    }
}
