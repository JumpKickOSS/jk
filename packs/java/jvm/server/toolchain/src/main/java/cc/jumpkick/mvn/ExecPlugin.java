// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.PluginConfig;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * {@code exec-maven-plugin} run on the classes after a compile: its {@code java} goal, and its
 * {@code exec} goal of {@code java}, become a {@code [java.transform.<name>]} entry each, in the
 * order Maven runs them. An execution is taken only when every word of it is understood: a
 * configuration element, a JVM option or a path this does not know leaves it to {@link
 * UnmappedSteps}' row, and so does one that writes elsewhere below {@code target}, which the step
 * would lose, or names no classes and no module folder, for nothing then says it changes the classes.
 */
final class ExecPlugin {

    static final String ARTIFACT = "exec-maven-plugin";

    /** The phases whose executions find the main classes compiled, and the test ones, in Maven's order. */
    private static final List<String> MAIN_PHASES = List.of("compile", "process-classes");

    private static final List<String> TEST_PHASES = List.of("test-compile", "process-test-classes");

    private static final Set<String> JAVA_KEYS = Set.of(
            "mainClass",
            "arguments",
            "classpathScope",
            "systemProperties",
            "skip",
            "cleanupDaemonThreads",
            "includeProjectDependencies",
            "includePluginDependencies");

    private static final Set<String> EXEC_KEYS =
            Set.of("executable", "arguments", "classpathScope", "skip", "workingDirectory", "environmentVariables");

    /** The JVM options that are one argument whole. */
    private static final Pattern JVM_OPTION = Pattern.compile(
            "-D.+|-X.+|-ea.*|-da.*|-esa|-dsa|--enable-preview|--(add-opens|add-exports|add-reads|enable-native-access)=.+");

    /** A path below the module in a value already in the step's words. */
    private static final Pattern MODULE_PATH = Pattern.compile("\\$\\{module\\.dir}/([^\\s:;,\"'=]*)");

    private static final Pattern PLACEHOLDER = Pattern.compile("\\$\\{(?!(?:classes|classpath|module\\.dir)})");

    private ExecPlugin() {}

    /** The {@code [java.transform]} table the POM's executions make, or null. */
    static @Nullable PluginConfig map(Model model, ImportReport.Builder report) {
        Plugin plugin = PluginFacts.plugin(model, ARTIFACT).orElse(null);
        if (plugin == null) return null;
        Map<String, Object> entries = new LinkedHashMap<>();
        for (Step step : steps(model, plugin)) {
            String name = step.name();
            for (int n = 2; entries.containsKey(name); n++) name = step.name() + "-" + n;
            entries.put(name, step.entry());
            report.warning(ARTIFACT + " (" + step.goal() + ") became [java.transform." + name + "]"
                    + (step.wholeModule()
                            ? "; it runs in a folder of its own that holds the classes: name any other file of the"
                                    + " module it reads in inputs"
                            : ""));
        }
        return entries.isEmpty() ? null : new PluginConfig("transformer", Map.of(PluginConfig.ENTRIES, entries));
    }

    /** {@code plugin} with the executions {@link #map} did not take; {@code plugin} itself when it took none. */
    static Plugin unmapped(Model model, Plugin plugin) {
        if (!ARTIFACT.equals(plugin.getArtifactId())) return plugin;
        List<PluginExecution> taken =
                steps(model, plugin).stream().map(Step::execution).toList();
        if (taken.isEmpty()) return plugin;
        Plugin left = plugin.clone();
        left.setExecutions(plugin.getExecutions().stream()
                .filter(e -> taken.stream().noneMatch(t -> t == e))
                .toList());
        // Nothing is left to read what the plugin says for all of them.
        if (left.getExecutions().isEmpty()) left.setConfiguration(null);
        return left;
    }

    /** Whether nothing the plugin runs is left to say anything of. */
    static boolean consumed(Model model) {
        return PluginFacts.plugin(model, ARTIFACT)
                .filter(p -> !p.getExecutions().isEmpty())
                .map(p -> unmapped(model, p).getExecutions().isEmpty())
                .orElse(false);
    }

    /** One execution as an entry; {@code wholeModule}, that it is handed the module's folder to read what it will. */
    private record Step(
            PluginExecution execution, String goal, String name, Map<String, Object> entry, boolean wholeModule) {}

    private static List<Step> steps(Model model, Plugin plugin) {
        List<Step> out = new ArrayList<>();
        Classes main = Classes.of(model, false);
        Classes test = Classes.of(model, true);
        if (main == null || test == null || "pom".equals(model.getPackaging())) return out;
        for (List<String> phases : List.of(MAIN_PHASES, TEST_PHASES)) {
            for (String phase : phases) {
                for (PluginExecution e : plugin.getExecutions()) {
                    if (!phase.equals(e.getPhase()) || e.getGoals().size() != 1) continue;
                    Step step = step(model, plugin, e, phases == TEST_PHASES ? test : main);
                    if (step != null) out.add(step);
                }
            }
        }
        return out;
    }

    private static @Nullable Step step(Model model, Plugin plugin, PluginExecution execution, Classes classes) {
        Xpp3Dom config = Xpp3Dom.mergeXpp3Dom(
                execution.getConfiguration() instanceof Xpp3Dom own ? new Xpp3Dom(own) : new Xpp3Dom("configuration"),
                plugin.getConfiguration() instanceof Xpp3Dom shared ? shared : null);
        // A user property of the plugin's sets what the configuration does not.
        for (String property : model.getProperties().stringPropertyNames()) {
            if (property.startsWith("exec.") && !property.equals("exec.mainClass")) return null;
        }
        String goal = execution.getGoals().getFirst();
        Run run = switch (goal) {
            case "java" -> javaGoal(model, config, classes);
            case "exec" -> execGoal(config, classes);
            default -> null;
        };
        if (run == null || !named(run, classes)) return null;
        Set<String> inputs = new LinkedHashSet<>();
        for (List<String> values : List.of(run.jvmArgs(), run.args())) {
            for (String value : values) if (!reads(value, classes, inputs)) return null;
        }
        Map<String, Object> entry = new LinkedHashMap<>();
        entry.put("main", run.main());
        if (classes.tests()) entry.put("classes", "test");
        else if (run.scope().equals("compile")) entry.put("classpath", "compile");
        if (!run.jvmArgs().isEmpty()) entry.put("jvm-args", run.jvmArgs());
        if (!run.args().isEmpty()) entry.put("args", run.args());
        if (!inputs.isEmpty()) entry.put("inputs", List.copyOf(inputs));
        if (!run.env().isEmpty()) entry.put("env", run.env());
        boolean wholeModule = run.args().stream().anyMatch(a -> a.endsWith("${module.dir}"));
        return new Step(execution, goal, name(execution, run.main()), entry, wholeModule);
    }

    /** What an execution starts, in the step's words. */
    private record Run(String main, String scope, List<String> jvmArgs, List<String> args, Map<String, String> env) {}

    private static @Nullable Run javaGoal(Model model, Xpp3Dom config, Classes classes) {
        if (!knows(config, JAVA_KEYS)
                || !isOr(config, "skip", "false")
                || !isOr(config, "includeProjectDependencies", "true")
                || !isOr(config, "includePluginDependencies", "false")) return null;
        String main = PluginFacts.child(config, "mainClass");
        if (main == null && config.getChild("mainClass") == null)
            main = PluginFacts.usable(model.getProperties().getProperty("exec.mainClass"));
        String scope = scope(config, classes);
        List<String> args = new ArrayList<>();
        Xpp3Dom arguments = config.getChild("arguments");
        if (arguments != null) {
            for (Xpp3Dom argument : arguments.getChildren()) {
                String value = argument.getName().equals("argument") ? classes.said(argument.getValue()) : null;
                if (value == null) return null;
                args.add(value);
            }
        }
        List<String> jvmArgs = new ArrayList<>();
        Xpp3Dom properties = config.getChild("systemProperties");
        if (properties != null) {
            for (Xpp3Dom property : properties.getChildren()) {
                String key = PluginFacts.child(property, "key");
                String value = classes.said(PluginFacts.text(property.getChild("value")));
                if (key == null || value == null) return null;
                jvmArgs.add("-D" + key + "=" + value);
            }
        }
        return main == null || scope == null || main.contains("/")
                ? null
                : new Run(main, scope, jvmArgs, args, Map.of());
    }

    private static @Nullable Run execGoal(Xpp3Dom config, Classes classes) {
        String executable = PluginFacts.child(config, "executable");
        if (!knows(config, EXEC_KEYS)
                || !isOr(config, "skip", "false")
                || executable == null
                || !(executable.equals("java") || executable.replace('\\', '/').endsWith("/bin/java"))) return null;
        String directory = PluginFacts.text(config.getChild("workingDirectory"));
        if (directory != null && !"${module.dir}".equals(classes.said(directory))) return null;
        Map<String, String> env = new LinkedHashMap<>();
        Xpp3Dom variables = config.getChild("environmentVariables");
        if (variables != null) {
            for (Xpp3Dom variable : variables.getChildren()) {
                String value = classes.said(variable.getValue());
                if (value == null || value.contains("${")) return null;
                env.put(variable.getName(), value);
            }
        }
        Xpp3Dom arguments = config.getChild("arguments");
        if (arguments == null) return null;
        String scope = null;
        String main = null;
        List<String> jvmArgs = new ArrayList<>();
        List<String> args = new ArrayList<>();
        List<Xpp3Dom> all = Arrays.asList(arguments.getChildren());
        for (int i = 0; i < all.size(); i++) {
            String raw = all.get(i).getName().equals("argument") ? all.get(i).getValue() : null;
            if (raw == null) return null;
            raw = raw.trim();
            if (main == null && (raw.equals("-cp") || raw.equals("-classpath") || raw.equals("--class-path"))) {
                if (scope != null || ++i == all.size()) return null;
                scope = all.get(i).getName().equals("classpath") && all.get(i).getChildCount() == 0
                        ? scope(config, classes)
                        : classes.scopeOf(all.get(i).getValue());
                if (scope == null) return null;
                continue;
            }
            String value = classes.said(raw);
            if (value == null) return null;
            if (main != null) args.add(value);
            else if (JVM_OPTION.matcher(value).matches()) jvmArgs.add(value);
            else if (value.startsWith("-") || value.contains("/") || value.contains("${")) return null;
            else main = value;
        }
        return main == null || scope == null ? null : new Run(main, scope, jvmArgs, args, env);
    }

    /** The class path's scope as the step names it, for the lane's classes; null for one it has no word for. */
    private static @Nullable String scope(Xpp3Dom config, Classes classes) {
        String declared = PluginFacts.child(config, "classpathScope");
        if (declared == null && config.getChild("classpathScope") != null) return null;
        String scope = declared == null ? "runtime" : declared;
        return classes.takes(scope) ? scope : null;
    }

    private static boolean knows(Xpp3Dom config, Set<String> keys) {
        for (Xpp3Dom child : config.getChildren()) if (!keys.contains(child.getName())) return false;
        return true;
    }

    /** Whether {@code key} is absent or says {@code value}. */
    private static boolean isOr(Xpp3Dom config, String key, String value) {
        Xpp3Dom child = config.getChild(key);
        return child == null || value.equals(PluginFacts.usable(child.getValue()));
    }

    /** Whether the run is told where the classes are: the directory itself, or the module that holds it. */
    private static boolean named(Run run, Classes classes) {
        return run.args().stream()
                .anyMatch(a -> a.contains("${classes}") || !classes.tests() && a.contains("${module.dir}"));
    }

    /**
     * Whether every file {@code value} names is one the step has or can be given: what it names of
     * the module's own files goes to {@code inputs}, a directory as all below it. False for one that
     * is not there, or is a build's output.
     */
    private static boolean reads(String value, Classes classes, Set<String> inputs) {
        List<String> named = new ArrayList<>();
        Matcher m = MODULE_PATH.matcher(value);
        while (m.find()) named.add(m.group(1));
        boolean asked = !named.isEmpty();
        // A relative path is the module's too, for that is where Maven runs it.
        if (!value.contains("${")) named.add(value.substring(value.indexOf('=') + 1));
        for (String rel : named) {
            while (rel.endsWith("/")) rel = rel.substring(0, rel.length() - 1);
            if (rel.isEmpty()) continue;
            boolean below = !rel.contains("*") && !rel.contains(Classpaths.SEPARATOR) && PathUtil.isStrictlyBelow(rel);
            Path file = below ? classes.module().resolve(rel).normalize() : null;
            if (file != null && file.startsWith(classes.module().resolve(OutputDirs.TARGET))) return false;
            if (file != null && Files.isRegularFile(file)) inputs.add(rel);
            else if (file != null && Files.isDirectory(file)) inputs.add(rel + "/**");
            else if (asked || rel.contains("/") || rel.contains("\\")) return false;
        }
        return true;
    }

    private static final Pattern WORD_START = Pattern.compile("(?<=[a-z0-9])(?=[A-Z])");

    /** The entry's name: the execution's id, or the class that runs when the POM gives it none. */
    private static String name(PluginExecution execution, String main) {
        String id = execution.getId();
        if (id != null && !id.equals("default") && PathUtil.isPlainName(id)) return id;
        String simple = main.substring(Math.max(main.lastIndexOf('.'), main.lastIndexOf('$')) + 1);
        return WORD_START.matcher(simple).replaceAll("-").toLowerCase(Locale.ROOT);
    }

    /** Where the classes of a lane are in the POM's build, and how its words for them read in the step's. */
    private record Classes(boolean tests, Path module, String own, String others) {

        /** Null when the POM keeps its classes anywhere but where Maven does by default. */
        static @Nullable Classes of(Model model, boolean tests) {
            if (model.getProjectDirectory() == null || model.getBuild() == null) return null;
            Path module = model.getProjectDirectory().toPath().toAbsolutePath().normalize();
            String main = module.resolve("target/classes").toString();
            String test = module.resolve("target/test-classes").toString();
            Path declared = path(model.getBuild().getOutputDirectory(), module);
            Path declaredTests = path(model.getBuild().getTestOutputDirectory(), module);
            if (!Path.of(main).equals(declared) || !Path.of(test).equals(declaredTests)) return null;
            return tests ? new Classes(true, module, test, main) : new Classes(false, module, main, test);
        }

        private static @Nullable Path path(@Nullable String dir, Path module) {
            String usable = PluginFacts.usable(dir);
            return usable == null ? null : module.resolve(usable).normalize();
        }

        /** {@code raw} with the POM's directories as the step's variables; null when one is left it has no word for. */
        @Nullable
        String said(@Nullable String raw) {
            if (raw == null || raw.isBlank()) return null;
            String value = raw.trim();
            for (String dir : List.of(others, own, module.toString())) {
                String to = dir.equals(own) ? "${classes}" : dir.equals(others) ? "${other}" : "${module.dir}";
                value = under(under(value, dir, to), dir.replace('\\', '/'), to);
            }
            value = value.replace("${module.dir}\\", "${module.dir}/").replace("${classes}\\", "${classes}/");
            return PLACEHOLDER.matcher(value).find() ? null : value;
        }

        /** {@code dir} in {@code value} as {@code to}, where it is that directory and not one whose name it starts. */
        private static String under(String value, String dir, String to) {
            return value.replaceAll(Pattern.quote(dir) + "(?![\\w.-])", Matcher.quoteReplacement(to));
        }

        boolean takes(String scope) {
            return tests ? scope.equals("test") : scope.equals("compile") || scope.equals("runtime");
        }

        /** The scope of a written class path: this lane's classes, and Maven's own path for a scope. */
        @Nullable
        String scopeOf(@Nullable String classpath) {
            if (classpath == null) return null;
            String scope = null;
            boolean named = false;
            for (String entry : classpath
                    .trim()
                    .replace("${path.separator}", Classpaths.SEPARATOR)
                    .split(Pattern.quote(Classpaths.SEPARATOR))) {
                Matcher maven = MAVEN_PATH.matcher(entry);
                if (maven.matches() && scope == null && takes(maven.group(1))) scope = maven.group(1);
                else if ("${classes}".equals(said(entry))) named = true;
                else return null;
            }
            return scope != null ? scope : named ? (tests ? "test" : "compile") : null;
        }
    }

    private static final Pattern MAVEN_PATH = Pattern.compile("\\$\\{maven\\.(compile|runtime|test)\\.classpath}");
}
