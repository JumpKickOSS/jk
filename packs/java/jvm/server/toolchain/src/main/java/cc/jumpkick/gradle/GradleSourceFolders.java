// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ProjectFolders;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.layout.SourceLayout;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * The folders Gradle's main and test source sets read beside jk's layout ({@code srcDirs}): Java as
 * {@code extra-src}, resources as {@code [java.resources] dirs}, wherever in the project they lie that
 * jk.toml can name. What it cannot is a row that says what the build is without.
 */
final class GradleSourceFolders {

    private final GradleModel.Project project;
    private final Path dir;
    private final Predicate<String> mapped;
    private final ImportReport.Builder report;
    private final GradleGenerators generators;

    /** @param mapped whether a table of the import generates the folder named */
    GradleSourceFolders(GradleModel.Project project, Path dir, Predicate<String> mapped, ImportReport.Builder report) {
        this.project = project;
        this.dir = dir;
        this.mapped = mapped;
        this.report = report;
        this.generators = new GradleGenerators(project, mapped);
    }

    /** What one source set reads that jk's layout does not have. */
    private record Folders(List<String> java, List<String> resources) {}

    JkBuild apply(JkBuild build) {
        GradleModel.SourceSet main = set("main");
        GradleModel.SourceSet test = set("test");
        // Folders below src that no layout names (src/java, src/unit) lie in the simple layout's one
        // source folder: it would compile the tests with the program, and each source twice.
        boolean simple = !SourceLayout.looksTraditional(dir)
                && (main == null || main.java().contains("src"));
        Folders mains = main == null ? new Folders(List.of(), List.of()) : read(main, simple);
        Folders tests = test == null ? new Folders(List.of(), List.of()) : read(test, simple);
        BuildBlock block = build.build();
        if (!mains.java().isEmpty()) block = block.withExtraSrc(mains.java());
        if (!tests.java().isEmpty()) block = block.withTestExtraSrc(tests.java());
        BuildBlock.Resources now = block.resources();
        if (!mains.resources().isEmpty() || !tests.resources().isEmpty()) {
            block = block.withResources(new BuildBlock.Resources(
                    mains.resources(),
                    now.filtered(),
                    tests.resources(),
                    now.testFiltered(),
                    now.properties(),
                    now.delimiters(),
                    now.sourceTemplates(),
                    now.fromClasses()));
        }
        return ProjectFolders.layout(build.withBuild(block), dir, main == null ? List.of() : main.java());
    }

    private GradleModel.@Nullable SourceSet set(String name) {
        return project.sourceSets().stream()
                .filter(s -> s.name().equals(name))
                .findFirst()
                .orElse(null);
    }

    private Folders read(GradleModel.SourceSet s, boolean simple) {
        boolean test = s.name().equals("test");
        String traditional = "src/" + s.name() + "/";
        String own = simple ? (test ? "test/src" : "src") : traditional + "java";
        String ownResources = simple ? (test ? "test/resources" : "resources") : traditional + "resources";
        GradleModel.Avro avro = project.avro();
        Set<String> generated = generators.report(s, report);
        List<String> java = new ArrayList<>();
        List<String> resources = new ArrayList<>();
        Set<String> written = new LinkedHashSet<>();
        Set<String> sources = new LinkedHashSet<>(s.java());
        sources.addAll(s.kotlin());
        sources.addAll(s.groovy());
        sources.addAll(s.scala());
        for (String root : sources) {
            // The Avro plugin's own output, which [java.avro] generates in its place.
            if (avro != null
                    && avro.buildDir() != null
                    && root.equals(avro.buildDir() + "/generated-" + s.name() + "-avro-java")) continue;
            if (generated.contains(root) || mapped.test(root)) continue;
            if (writtenByATask(root)) {
                written.add(root);
                continue;
            }
            List<String> left = new ArrayList<>();
            if (s.java().contains(root) && !root.equals(own) && Languages.anySourceUnder(dir.resolve(root), ".java")) {
                if (ProjectFolders.beyond(dir, root)) left.add("Java");
                else if (!java.contains(root)) java.add(root);
            }
            addOthers(s, root, simple ? own : null, left);
            if (!left.isEmpty()) sayLeft(s.name(), root, left);
        }
        for (String root : s.resources()) {
            if (root.equals(ownResources)) continue;
            if (writtenByATask(root)) written.add(root);
            else if (!holds(root)) continue;
            else if (ProjectFolders.leaves(root) || sources.contains(root)) sayResources(s.name(), root, sources);
            else if (!resources.contains(root)) resources.add(root);
        }
        if (!written.isEmpty()) {
            report.warning("source set " + s.name() + " reads "
                    + String.join(
                            ", ", written.stream().map(project::withWriters).toList())
                    + ", which the build writes and JumpKick does not: generate them or keep them in the tree");
        }
        sayRead(s.name(), sources, java, own);
        return new Folders(java, resources);
    }

    /** Whether {@code root} is a task's output: there now or not, no jk build writes it. */
    private boolean writtenByATask(String root) {
        if (!project.producers().getOrDefault(root, List.of()).isEmpty()) return true;
        String out = project.buildDir();
        return out != null && !out.isEmpty() && root.startsWith(out + "/");
    }

    /** The languages of {@code root}, of {@code s}'s, that jk compiles from its layout's folders alone. */
    private void addOthers(GradleModel.SourceSet s, String root, @Nullable String simple, List<String> left) {
        if (root.equals(simple)) return; // every language of it is compiled
        String prefix = "src/" + s.name() + "/";
        if (s.kotlin().contains(root)
                && !root.equals(prefix + "kotlin")
                && !root.equals(prefix + "java")
                && Languages.anySourceUnder(dir.resolve(root), ".kt")) left.add("Kotlin");
        if (s.groovy().contains(root)
                && !root.equals(prefix + "groovy")
                && Languages.anySourceUnder(dir.resolve(root), ".groovy")) left.add("Groovy");
        if (s.scala().contains(root)
                && !root.equals(prefix + "scala")
                && Languages.anySourceUnder(dir.resolve(root), ".scala")) left.add("Scala");
    }

    private void sayLeft(String set, String root, List<String> languages) {
        boolean test = set.equals("test");
        report.error("source set " + set + ": JumpKick does not compile the " + String.join(" and ", languages) + " "
                + (test ? "tests" : "sources") + " in " + root + "; move them to "
                + String.join(
                        " and ",
                        languages.stream()
                                .map(l -> "src/" + set + "/" + l.toLowerCase(Locale.ROOT))
                                .toList()));
    }

    private void sayResources(String set, String root, Set<String> sources) {
        if (sources.contains(root)) {
            try {
                if (!PathUtil.anyRegularFile(dir.resolve(root), d -> false, f -> !TestSuites.isSource(f))) return;
            } catch (IOException e) {
                // It is there and cannot be read: said below.
            }
        }
        report.error("source set " + set + ": the resources in " + root + " are left out of the "
                + (set.equals("test") ? "tests" : "jar") + ": [java.resources] takes "
                + (sources.contains(root) ? "a whole folder, and sources lie in this one" : "folders inside the module")
                + "; move or copy them to src/" + set + "/resources");
    }

    /** Says the layout's own folder, which jk compiles whether or not Gradle reads it. */
    private void sayRead(String set, Set<String> sources, List<String> java, String own) {
        if (java.isEmpty() || sources.contains(own) || !Languages.anySourceUnder(dir.resolve(own), ".java")) return;
        if (java.stream().anyMatch(root -> own.startsWith(root + "/"))) return;
        report.warning("source set " + set + " leaves " + own
                + " out, and JumpKick compiles it as well; move or remove its sources");
    }

    private boolean holds(String root) {
        return ProjectFolders.holdsFiles(dir.resolve(root));
    }
}
