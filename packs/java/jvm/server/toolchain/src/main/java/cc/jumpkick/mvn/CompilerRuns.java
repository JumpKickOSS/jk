// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.SourceFilter;
import java.io.File;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Collectors;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The compiles maven-compiler-plugin runs into {@code target/classes} (or {@code test-classes}), each
 * of the sources its own {@code <includes>} and {@code <excludes>} take, at its own level and with its
 * own arguments: the default execution, unless the POM binds it to no phase, and every further one.
 * jk has one main and one test compile, which take what the runs take together. The compiles that
 * are not the lifecycle's ({@link PluginFacts#compilesApart}: a multi-release tree's, a module
 * descriptor's) are not among them.
 */
final class CompilerRuns {

    private static final String COMPILER = "maven-compiler-plugin";

    /** One compile: its execution's id and configuration, null when nothing configures it. */
    record Run(String id, @Nullable Xpp3Dom config) {

        /** The non-blank values of the list element {@code name}; empty when it is absent. */
        private List<String> list(String name) {
            Xpp3Dom list = config == null ? null : config.getChild(name);
            List<String> out = new ArrayList<>();
            if (list == null) return out;
            for (Xpp3Dom child : list.getChildren()) {
                String value = PluginFacts.usable(PluginFacts.text(child));
                if (value != null && !out.contains(value)) out.add(value);
            }
            return out;
        }

        private SourceFilter filter(boolean test) {
            return new SourceFilter(list(test ? "testIncludes" : "includes"), list(test ? "testExcludes" : "excludes"));
        }

        /** The javac arguments, less the lints: they change what is said, not what is compiled. */
        private Set<String> args() {
            List<String> args = new ArrayList<>();
            if (config != null) {
                PluginFacts.collectCompilerArgs(config, args);
                PluginFacts.collectCompilerSwitches(config, args);
            }
            Set<String> out = new TreeSet<>(args);
            out.removeIf(a -> a.startsWith("-Xlint") || a.equals("-Werror"));
            return out;
        }
    }

    private CompilerRuns() {}

    /** The main ({@code test} false) or test compiles of {@code model}, in the order Maven runs them. */
    static List<Run> of(Model model, boolean test) {
        String goal = test ? "testCompile" : "compile";
        String lifecycle = test ? "default-testCompile" : "default-compile";
        Optional<Plugin> compiler = PluginFacts.lifecycleBoundPlugin(model, COMPILER);
        if (compiler.isEmpty()) return List.of(new Run(lifecycle, null));
        Xpp3Dom shared = compiler.get().getConfiguration() instanceof Xpp3Dom c ? c : null;
        List<Run> runs = new ArrayList<>();
        boolean bound = false;
        for (PluginExecution execution : compiler.get().getExecutions()) {
            boolean own = lifecycle.equals(execution.getId());
            bound |= own;
            if (!own && !execution.getGoals().contains(goal)) continue;
            if (!runs(execution) || PluginFacts.compilesApart(execution)) continue;
            Xpp3Dom config = shared;
            if (execution.getConfiguration() instanceof Xpp3Dom c)
                config = shared == null ? c : Xpp3Dom.mergeXpp3Dom(new Xpp3Dom(c), new Xpp3Dom(shared));
            String skip = PluginFacts.child(config, test ? "skip" : "skipMain");
            if (skip != null && EnvValues.parseBool(skip).orElse(false)) continue;
            Run run = new Run(execution.getId(), config);
            if (own) runs.addFirst(run);
            else runs.add(run);
        }
        if (!bound) runs.addFirst(new Run(lifecycle, shared));
        return runs;
    }

    /** The phases of Maven's default lifecycle that a build to {@code deploy} passes. */
    private static final Set<String> PHASES = Set.of(
            "validate",
            "initialize",
            "generate-sources",
            "process-sources",
            "generate-resources",
            "process-resources",
            "compile",
            "process-classes",
            "generate-test-sources",
            "process-test-sources",
            "generate-test-resources",
            "process-test-resources",
            "test-compile",
            "process-test-classes",
            "test",
            "prepare-package",
            "package",
            "pre-integration-test",
            "integration-test",
            "post-integration-test",
            "verify",
            "install",
            "deploy");

    /** Whether Maven runs {@code execution} at all: one bound to {@code none}, or any phase no lifecycle has, never does. */
    static boolean runs(PluginExecution execution) {
        String phase = execution.getPhase();
        return phase == null || phase.isBlank() || phase.contains("${") || PHASES.contains(phase.trim());
    }

    /**
     * The sources the runs take together, as the one include and exclude list jk's compile has. One
     * run's lists are its own. Of several, an include list stands only when every run has one, and an
     * exclude only when no other run compiles what it leaves out: jsoup compiles its {@code
     * package-info.java} files in one run and everything else in the next, so jk leaves nothing out.
     * What those lists would still take and no run does is excluded file by file. {@code roots} are the
     * source roots the runs read.
     */
    static SourceFilter sources(Model model, boolean test, List<String> roots, ImportReport.Builder report) {
        List<Run> runs = of(model, test);
        if (runs.isEmpty()) return SourceFilter.ALL;
        List<SourceFilter> filters = runs.stream().map(r -> r.filter(test)).toList();
        if (runs.size() == 1 || filters.stream().anyMatch(SourceFilter::isAll)) {
            return runs.size() == 1 ? filters.getFirst() : SourceFilter.ALL;
        }
        Set<String> include = new LinkedHashSet<>();
        if (filters.stream().noneMatch(f -> f.include().isEmpty())) filters.forEach(f -> include.addAll(f.include()));
        Set<String> files = files(model, roots);
        Set<String> compiled = files.stream()
                .filter(file -> filters.stream().anyMatch(f -> f.takes(file)))
                .collect(Collectors.toCollection(TreeSet::new));
        Set<String> exclude = new LinkedHashSet<>();
        for (SourceFilter filter : filters) {
            for (String glob : filter.exclude()) {
                boolean everyRun = filters.stream().allMatch(f -> f.exclude().contains(glob));
                boolean leavesOut = files.stream().anyMatch(file -> SourceFilter.excludes(glob, file));
                boolean compiledElsewhere = compiled.stream().anyMatch(file -> SourceFilter.excludes(glob, file));
                if (everyRun || (leavesOut && !compiledElsewhere)) exclude.add(glob);
            }
        }
        SourceFilter joined = new SourceFilter(List.copyOf(include), List.copyOf(exclude));
        List<String> none = files.stream()
                .filter(file -> joined.takes(file) && !compiled.contains(file))
                .toList();
        if (none.isEmpty()) return joined;
        exclude.addAll(none);
        report.warning(COMPILER + " executions " + ids(runs) + " compile parts of the sources: the "
                + none.size() + (none.size() == 1 ? " file" : " files") + " none of them takes ("
                + ManagedRows.sample(none) + ") written one by one into " + (test ? "[java.test]" : "[java.build]")
                + " exclude-src; a new file no execution takes belongs there too");
        return new SourceFilter(joined.include(), List.copyOf(exclude));
    }

    /**
     * The runs whose classes the module ships: a source several of them take is the last one's, as
     * each writes over the one before (the common pair that compiles everything at 9 to check
     * {@code module-info.java}, then all but the descriptor at 8, ships 8). The descriptor counts
     * for no run. Every run without a source tree to ask.
     */
    static List<Run> shipping(Model model, boolean test) {
        List<Run> runs = of(model, test);
        if (runs.size() < 2) return runs;
        Path base = model.getProjectDirectory() == null
                ? null
                : model.getProjectDirectory().toPath();
        String declared = test ? PluginFacts.testSourceDirectory(model) : PluginFacts.mainSourceDirectory(model);
        String root = declared == null ? "src/test/java" : SourceTreePlugins.moduleRelative(declared, base);
        Set<Run> last = new LinkedHashSet<>();
        for (String file : files(model, List.of(root))) {
            if (PluginFacts.namesDescriptor(file)) continue;
            for (Run run : runs.reversed()) {
                if (!run.filter(test).takes(file)) continue;
                last.add(run);
                break;
            }
        }
        return last.isEmpty() ? runs : runs.stream().filter(last::contains).toList();
    }

    /** Names what the module's one compile cannot keep of several runs: levels and arguments of their own. */
    static void reportMerged(Model model, boolean test, ImportReport.Builder report) {
        List<Run> runs = shipping(model, test);
        if (runs.size() < 2) return;
        if (runs.stream().map(Run::args).distinct().count() > 1) {
            report.warning(COMPILER + " executions compile parts of the " + (test ? "test " : "")
                    + "sources with arguments of their own ("
                    + runs.stream()
                            .map(r -> r.id() + ": " + (r.args().isEmpty() ? "none" : String.join(" ", r.args())))
                            .collect(Collectors.joining("; "))
                    + "): JumpKick compiles them at once, with " + (test ? "[java.javac.test]" : "[java.javac]")
                    + " args for all");
        }
        Map<String, Integer> levels = new LinkedHashMap<>();
        for (Run run : runs) level(run, model, test).ifPresent(l -> levels.put(run.id(), l));
        if (Set.copyOf(levels.values()).size() > 1) {
            report.warning(COMPILER + " executions compile parts of the " + (test ? "test " : "")
                    + "sources at levels of their own ("
                    + levels.entrySet().stream()
                            .map(e -> e.getKey() + ": " + e.getValue())
                            .collect(Collectors.joining(", "))
                    + "): JumpKick compiles them at once, at the highest"
                    + (test ? "" : "; a [java.multi-release] entry compiles a directory at a level of its own"));
        }
    }

    static final String DESCRIPTOR = "module-info.java";

    /**
     * The level the main tree's {@code module-info.java} compiles at when a run whose classes a later
     * one writes over compiled it (the pair {@link #shipping} tells of); null when there is no such run.
     */
    static @Nullable Integer descriptorLevel(Model model) {
        List<Run> runs = of(model, false);
        File dir = model.getProjectDirectory();
        if (runs.size() < 2 || dir == null) return null;
        String root = SourceTreePlugins.moduleRelative(PluginFacts.mainSourceDirectory(model), dir.toPath());
        if (!Files.isRegularFile(dir.toPath().resolve(root).resolve(DESCRIPTOR))) return null;
        for (Run run : runs.reversed()) {
            if (run.filter(false).takes(DESCRIPTOR))
                return level(run, model, false).orElse(null);
        }
        return null;
    }

    /** Whether the shipped classes compile without {@code module-info.java}: an exclude of theirs names it. */
    static boolean leavesDescriptorOut(Model model) {
        return shipping(model, false).stream()
                .anyMatch(r -> r.list("excludes").stream().anyMatch(PluginFacts::namesDescriptor));
    }

    private static Optional<Integer> level(Run run, Model model, boolean test) {
        return CompilerLevels.of(run.config(), model, test).map(CompilerLevels.Level::release);
    }

    /** Whether {@code run} compiles without annotation processors ({@code -proc:none}). */
    static boolean withoutProcessors(Run run) {
        return run.args().contains(NO_PROCESSORS);
    }

    static final String NO_PROCESSORS = "-proc:none";

    private static String ids(List<Run> runs) {
        return runs.stream().map(Run::id).collect(Collectors.joining(", "));
    }

    /** Every {@code .java} file under the module's {@code roots}, by its path under its root. */
    private static Set<String> files(Model model, List<String> roots) {
        Set<String> out = new TreeSet<>();
        File dir = model.getProjectDirectory();
        if (dir == null) return out;
        for (String root : roots) {
            Path at = dir.toPath().resolve(root);
            try {
                PathUtil.forEachRegularFile(at, (file, attrs) -> {
                    if (file.toString().endsWith(".java"))
                        out.add(at.relativize(file).toString().replace('\\', '/'));
                });
            } catch (IOException e) {
                throw new UncheckedIOException("cannot read the sources in " + at, e);
            }
        }
        return out;
    }
}
