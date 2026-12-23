// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.BuildBlock;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The output directories a Gradle build registers on a source set ({@code
 * sourceSets.main.output.dir(...)}): what its tasks write there is on the source set's classpath,
 * which jk's layout has no place for. A {@code Copy} of the main classes' own files, renamed by
 * regex, is a generation step jk runs ({@code [java.resources] from-classes}: Mockito's dispatcher
 * class carried as {@code inject-MockMethodDispatcher.raw}); anything else (a task whose code
 * writes the files, a copy of other files, a spec the import cannot follow) is named, with the
 * directory and the source set, as not in jk's build.
 */
final class GradleOutputDirs {

    private GradleOutputDirs() {}

    /** What {@code p}'s output dirs carry into a build, and the tasks that did it. */
    record Carried(List<BuildBlock.ClassResource> fromClasses, Set<String> tasks) {
        /** {@code build} with the carried class resources. */
        BuildBlock into(BuildBlock build) {
            return fromClasses.isEmpty()
                    ? build
                    : build.withResources(build.resources().withFromClasses(fromClasses));
        }
    }

    /** The {@code from-classes} entries {@code p}'s copies carry, and the tasks carried; rows in {@code local}. */
    static Carried carry(GradleModel.Project p, ImportReport.Builder local) {
        List<BuildBlock.ClassResource> copies = new ArrayList<>();
        Set<String> carried = new LinkedHashSet<>();
        for (GradleModel.SourceSet s : p.sourceSets()) {
            for (GradleModel.OutputDir out : s.outputs()) {
                for (GradleModel.Copy c : out.copies()) {
                    int before = copies.size();
                    String why = "main".equals(s.name())
                            ? fromMainClasses(p, c, copies)
                            : "it is the " + s.name() + " classpath's, where jk carries no generated resource";
                    if (why == null) {
                        carried.add(c.task());
                        local.warning("task " + c.task() + " (Copy) carried as [java.resources] from-classes: "
                                + String.join(
                                        ", ",
                                        copies.subList(before, copies.size()).stream()
                                                .map(e -> e.from() + " -> " + e.to())
                                                .toList()));
                    } else {
                        local.warning(s.name() + "'s output " + out.dir() + " is filled by task " + c.task()
                                + " (Copy), not carried: " + why + "; what it copies is not on jk's " + s.name()
                                + " classpath");
                    }
                }
                for (GradleModel.Task t : out.tasks()) {
                    String type = t.type().substring(t.type().lastIndexOf('.') + 1);
                    local.warning(s.name() + "'s output " + out.dir() + " is filled by task " + t.name() + " ("
                            + type + "), whose code jk does not run: what it writes is not on jk's " + s.name()
                            + " classpath");
                }
            }
        }
        return new Carried(copies, carried);
    }

    /** A row per task of {@code p} the import does not translate, those in {@code carried} excepted. */
    static void reportTasks(GradleModel.Project p, ImportReport.Builder local, Set<String> carried) {
        for (GradleModel.Task t : p.tasks()) {
            if (carried.contains(t.name())) continue;
            String type = t.type().substring(t.type().lastIndexOf('.') + 1);
            local.warning("task " + t.name() + " (" + type + (t.group().isBlank() ? "" : ", group " + t.group())
                    + ") not translated; port it to a .jk/ build script if needed");
        }
    }

    /**
     * Adds {@code c}'s entries to {@code copies} when it copies the main classes' own files into
     * main's output; else why not.
     */
    private static @Nullable String fromMainClasses(
            GradleModel.Project p, GradleModel.Copy c, List<BuildBlock.ClassResource> copies) {
        if (c.unreadable() != null) return "its spec has " + c.unreadable();
        if (c.from().isEmpty()) return "it copies nothing the import can see";
        String into = outputRelative(p, c.into());
        if (into == null) return "it copies to " + c.into() + ", outside the source set's output";
        List<BuildBlock.ClassResource> found = new ArrayList<>();
        for (String from : c.from()) {
            String cls = relClass(p, from);
            if (cls == null) return "it copies " + from + ", not a file of the main classes";
            String name = cls.substring(cls.lastIndexOf('/') + 1);
            for (GradleModel.Rename r : c.renames()) name = r.apply(name);
            found.add(new BuildBlock.ClassResource(cls, into.isEmpty() ? name : into + "/" + name));
        }
        copies.addAll(found);
        return null;
    }

    /** {@code path} below one of main's classes directories, or null. */
    private static @Nullable String relClass(GradleModel.Project p, String path) {
        for (String dir : classesDirs(p)) {
            if (path.startsWith(dir + "/") && path.length() > dir.length() + 1) return path.substring(dir.length() + 1);
        }
        return null;
    }

    /** {@code into} below one of main's output directories ("" for one itself), or null. */
    private static @Nullable String outputRelative(GradleModel.Project p, String into) {
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (!"main".equals(s.name())) continue;
            for (GradleModel.OutputDir o : s.outputs()) {
                if (into.equals(o.dir())) return "";
                if (into.startsWith(o.dir() + "/"))
                    return into.substring(o.dir().length() + 1);
            }
        }
        return null;
    }

    private static Set<String> classesDirs(GradleModel.Project p) {
        Set<String> out = new LinkedHashSet<>();
        for (GradleModel.SourceSet s : p.sourceSets()) if ("main".equals(s.name())) out.addAll(s.classes());
        return out;
    }
}
