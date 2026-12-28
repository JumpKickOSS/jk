// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The patterns one run of Surefire or Failsafe selects its classes by, read as the plugins read them:
 * {@code <test>} in place of all else, or {@code <includes>} and {@code <excludes>} with the lines of
 * {@code <includesFile>} and {@code <excludesFile>} after them, each from the plugin's property where
 * the configuration does not say. A {@code !} pattern among the includes is an exclude. An empty
 * element selects nothing, but its list is declared and takes the place of the plugin's default
 * ({@code <excludes><exclude/></excludes>} runs the nested classes), which an empty list does not.
 *
 * @param includesDeclared the plugin's default includes are off; no pattern then means every class
 * @param excludesDeclared the default exclude of the nested classes is off
 */
record TestRunLists(List<String> includes, List<String> excludes, boolean includesDeclared, boolean excludesDeclared) {

    /** The names a plugin's parameters have as properties: {@code surefire.includes}, {@code it.test}. */
    enum Of {
        SUREFIRE("surefire.", "test"),
        FAILSAFE("failsafe.", "it.test");

        private final String prefix;
        private final String test;

        Of(String prefix, String test) {
            this.prefix = prefix;
            this.test = test;
        }
    }

    /** One run: the execution's id and its configuration merged over the plugin's, null when there is none. */
    record Run(String id, @Nullable Xpp3Dom config) {}

    TestRunLists {
        includes = List.copyOf(includes);
        excludes = List.copyOf(excludes);
    }

    /**
     * The runs of {@code goal} Maven makes, in its order. {@code lifecycle} is the execution the
     * lifecycle binds whether the POM lists it or not, null for a plugin it does not bind; such a
     * plugin with no execution of the goal is read as one run of its own configuration.
     */
    static List<Run> runs(Plugin plugin, String goal, @Nullable String lifecycle) {
        Xpp3Dom shared = plugin.getConfiguration() instanceof Xpp3Dom dom ? dom : null;
        List<Run> runs = new ArrayList<>();
        boolean listed = false;
        for (PluginExecution execution : plugin.getExecutions()) {
            boolean own = execution.getId().equals(lifecycle);
            listed |= own;
            if (!own && !execution.getGoals().contains(goal) || !CompilerRuns.runs(execution)) continue;
            Xpp3Dom config = shared;
            if (execution.getConfiguration() instanceof Xpp3Dom dom)
                config = shared == null ? dom : Xpp3Dom.mergeXpp3Dom(new Xpp3Dom(dom), new Xpp3Dom(shared));
            Run run = new Run(execution.getId(), config);
            if (own) runs.addFirst(run);
            else runs.add(run);
        }
        if (lifecycle != null && !listed) runs.addFirst(new Run(lifecycle, shared));
        if (lifecycle == null && runs.isEmpty()) runs.add(new Run("", shared));
        return runs;
    }

    static TestRunLists of(@Nullable Xpp3Dom config, Of plugin, Model model, ImportReport.Builder report) {
        String test = parameter(config, "test", plugin.test, model);
        List<String> includes = new ArrayList<>();
        List<String> excludes = new ArrayList<>();
        if (test != null) {
            includes.addAll(List.of(test.split(",")));
            split(includes, excludes);
            return new TestRunLists(includes, excludes, true, true);
        }
        elements(config, "includes", plugin, model, includes);
        elements(config, "excludes", plugin, model, excludes);
        lines(config, "includesFile", plugin, model, includes, report);
        lines(config, "excludesFile", plugin, model, excludes, report);
        boolean includesDeclared = !includes.isEmpty();
        boolean excludesDeclared = !excludes.isEmpty();
        split(excludes, null);
        split(includes, excludes);
        return new TestRunLists(includes, excludes, includesDeclared, excludesDeclared);
    }

    /** What this run selects, for a row that names it. */
    String shown() {
        if (!includes.isEmpty()) return String.join(", ", includes);
        return excludes.isEmpty() ? "its classes" : "all but " + String.join(", ", excludes);
    }

    private static @Nullable String parameter(@Nullable Xpp3Dom config, String element, String property, Model model) {
        String own = PluginFacts.child(config, element);
        return own != null ? own : PluginFacts.usable(model.getProperties().getProperty(property));
    }

    /** Every element's text, the empty ones too; a value written without elements is a comma list. */
    private static void elements(@Nullable Xpp3Dom config, String element, Of plugin, Model model, List<String> out) {
        Xpp3Dom list = config == null ? null : config.getChild(element);
        if (list != null && list.getChildCount() > 0) {
            for (Xpp3Dom child : list.getChildren()) {
                String value = PluginFacts.text(child);
                out.add(value == null ? "" : value);
            }
            return;
        }
        String inline = parameter(config, element, plugin.prefix + element, model);
        if (inline != null) out.addAll(List.of(inline.split(",")));
    }

    private static void lines(
            @Nullable Xpp3Dom config,
            String element,
            Of plugin,
            Model model,
            List<String> out,
            ImportReport.Builder report) {
        String name = parameter(config, element, plugin.prefix + element, model);
        File base = model.getProjectDirectory();
        if (name == null) return;
        String shown = SourceTreePlugins.moduleRelative(name, base == null ? null : base.toPath());
        String why = "the POM has no directory to read it from";
        if (base != null) {
            Path file = base.toPath().resolve(shown);
            try {
                for (String line : Files.readAllLines(file)) {
                    if (!line.isBlank() && !line.strip().startsWith("#")) out.add(line);
                }
                return;
            } catch (NoSuchFileException e) {
                why = "no such file";
            } catch (IOException e) {
                why = e.toString();
            }
        }
        report.warning("maven-" + plugin.name().toLowerCase(Locale.ROOT) + "-plugin <" + element + "> " + shown + ": "
                + why + ", so its patterns are not imported");
    }

    /** {@code patterns} one to an entry without the blank ones, those that open with {@code !} moved to {@code negated}. */
    private static void split(List<String> patterns, @Nullable List<String> negated) {
        List<String> declared = List.copyOf(patterns);
        patterns.clear();
        for (String entry : declared) {
            for (String part : entry.split(",")) {
                String pattern = part.strip();
                if (pattern.isEmpty() || pattern.equals("!")) continue;
                List<String> to = patterns;
                if (negated != null && pattern.startsWith("!")) {
                    to = negated;
                    pattern = pattern.substring(1).strip();
                }
                if (!to.contains(pattern)) to.add(pattern);
            }
        }
    }
}
