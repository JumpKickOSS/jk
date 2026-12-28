// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.compat.TestClassPatterns;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.TestFailureMode;
import cc.jumpkick.model.TestJvm;
import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.regex.Pattern;
import java.util.regex.PatternSyntaxException;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The plugins that run tests. Each tag in Surefire's {@code <excludedGroups>} becomes a suite that
 * claims it ({@code [test.suites.<tag>] tags = ["<tag>"]}; {@code integration} is jk's built-in
 * suite already), so plain {@code jk test} leaves those tests out as {@code mvn test} does and
 * {@code jk test -s <tag>} runs them; {@code <groups>} has no equivalent (jk runs whatever no suite
 * claims) and is a row. Its {@code <includes>} and {@code <excludes>} are {@code [test]
 * include-classes} and {@code exclude-classes} (a {@code %regex[…]} as a {@code regex:} pattern over
 * the class name), with Surefire's defaults where the POM declares one and not the other, and
 * {@code [java.test] nested-classes} where its own excludes replace the default {@code **}{@code /*$*};
 * its {@code <classpathDependencyExcludes>} are {@code [java.test] exclude-dependencies},
 * its {@code <argLine>} is {@code [java.test] jvm-args} and its system properties are {@code [test]
 * system-properties}; a skip flag has no {@code [test]} key and is a row. Failsafe's {@code <includes>} (or its defaults) are the
 * class patterns of jk's {@code integration} suite, {@code [java.test.suites.integration] classes}, so
 * plain {@code jk test} leaves those classes out as {@code mvn test} does, and its {@code
 * <excludes>} are that suite's {@code exclude-classes}; its JVM settings land in the same keys when
 * Surefire set none. JaCoCo is {@code jk test -T}, a run flag.
 */
final class TestPlugins {

    /**
     * Surefire's tag lists, the {@code [test]} excluded classes and dependencies, the {@code
     * integration} suite (null without Failsafe), and test JVM settings a POM's test plugins declare.
     */
    record TestSettings(
            List<String> includeTags,
            List<String> excludeTags,
            List<String> excludeClasses,
            List<String> excludeDependencies,
            @Nullable DeclaredSuite integration,
            TestJvm jvm,
            TestFailureMode failures,
            List<EnvDecl> env,
            BuildBlock.TestScan scan) {
        static final TestSettings NONE = new TestSettings(
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                null,
                TestJvm.EMPTY,
                TestFailureMode.FAIL,
                List.of(),
                BuildBlock.TestScan.DEFAULT);
    }

    private static final String SUREFIRE = "maven-surefire-plugin";
    private static final String FAILSAFE = "maven-failsafe-plugin";
    private static final List<String> FAILSAFE_DEFAULT_INCLUDES =
            List.of("**/IT*.java", "**/*IT.java", "**/*ITCase.java");
    /** jk's class pattern that is a regex over the binary class name ({@code JUnitClassFilter.REGEX}). */
    static final String REGEX = "regex:";
    /** Surefire's {@code <includes>} when the POM declares none. */
    static final List<String> SUREFIRE_DEFAULT_INCLUDES =
            List.of("**/Test*.java", "**/*Test.java", "**/*Tests.java", "**/*TestCase.java");
    /** JUnit tag-expression operators; a value carrying one is not a plain tag list. */
    private static final String TAG_EXPRESSION_OPERATORS = "&!()";

    private TestPlugins() {}

    /** {@code reactorRoot} is the checkout's top, null when it is not known: then a module's directory is. */
    static TestSettings map(Model model, @Nullable Path reactorRoot, ImportReport.Builder report) {
        File dir = model.getProjectDirectory();
        Jvm jvm = new Jvm(
                dir == null ? null : new PortablePaths(dir.toPath(), reactorRoot == null ? dir.toPath() : reactorRoot));
        TestSettings tags = PluginFacts.lifecycleBoundPlugin(model, SUREFIRE)
                .map(surefire -> mapSurefire(surefire, model, report, jvm))
                .orElse(TestSettings.NONE);
        // No lifecycle binds Failsafe: one that <pluginManagement> alone names runs nothing.
        DeclaredSuite integration = PluginFacts.plugin(model, FAILSAFE)
                .map(failsafe -> mapFailsafe(failsafe, model, report, jvm))
                .orElseGet(() -> unboundIntegration(model, report));
        if (PluginFacts.plugin(model, "jacoco-maven-plugin").isPresent()) {
            report.warning("jacoco-maven-plugin: not imported; run jk test -T for coverage");
        }
        BuildBlock.TestScan scan = tags.scan();
        // The module's runnable classes are Surefire's and Failsafe's: a class the integration
        // suite claims stays runnable beside Surefire's includes.
        if (!scan.includeClasses().isEmpty()
                && integration != null
                && !integration.classes().isEmpty()) {
            List<String> include = new ArrayList<>(scan.includeClasses());
            for (String c : integration.classes()) if (!include.contains(c)) include.add(c);
            scan = new BuildBlock.TestScan(include, scan.nestedClasses(), scan.onJar());
        }
        return new TestSettings(
                tags.includeTags(),
                tags.excludeTags(),
                tags.excludeClasses(),
                tags.excludeDependencies(),
                integration,
                jvm.toTestJvm(),
                failures(model, report),
                tags.env(),
                scan);
    }

    /**
     * {@code report} when Maven would keep going past a failing test: {@code maven.test.failure.ignore}
     * set to true, or Surefire's or Failsafe's {@code <testFailureIgnore>}. jk's mode covers every
     * suite of the module, so a Failsafe-only setting is noted as widening to the unit tests.
     */
    static TestFailureMode failures(Model model, ImportReport.Builder report) {
        boolean property = Boolean.parseBoolean(model.getProperties().getProperty("maven.test.failure.ignore"));
        boolean surefire = ignoresFailures(model, SUREFIRE);
        boolean failsafe = ignoresFailures(model, FAILSAFE);
        if (!property && !surefire && !failsafe) return TestFailureMode.FAIL;
        if (failsafe && !property && !surefire) {
            report.warning("maven-failsafe-plugin <testFailureIgnore>: became [test] failures = \"report\","
                    + " which covers unit tests too");
        }
        return TestFailureMode.REPORT;
    }

    /**
     * The suites the settings declare: Failsafe's {@code integration} suite, then one per Surefire
     * {@code <excludedGroups>} tag, claiming it. Surefire's {@code <groups>} (run only these tags) has
     * no suite to land in and is a row, as is an excluded tag that is no suite name. The tests of a module
     * Surefire skips are the {@value #SKIPPED} suite, which runs when it is asked for.
     */
    static Map<String, DeclaredSuite> suites(TestSettings tests, Model model, ImportReport.Builder report) {
        Map<String, DeclaredSuite> out = new LinkedHashMap<>();
        if (tests.integration() != null) out.put(TestSuites.INTEGRATION, tests.integration());
        for (String tag : tests.excludeTags()) {
            if (tag.equals(TestSuites.INTEGRATION)) {
                // jk's own suite of that name, beside Failsafe's classes: written, for a table without
                // the tag is taken for a build that runs such tests with the others (IntegrationTag).
                DeclaredSuite integration = out.getOrDefault(tag, DeclaredSuite.ofTags(List.of(tag)));
                out.put(tag, integration.withTags(List.of(tag)));
                continue;
            }
            if (out.containsKey(tag)) continue;
            if (!TestSuites.isSuiteName(tag)) {
                report.warning(SUREFIRE + " <excludedGroups> " + tag + ": not a suite name, so no suite claims it"
                        + " and its tests run in plain jk test; declare [test.suites.<name>] tags = [\"" + tag
                        + "\"]");
                continue;
            }
            out.put(tag, DeclaredSuite.ofTags(List.of(tag)));
        }
        if (!tests.includeTags().isEmpty()) {
            report.warning(SUREFIRE + " <groups> " + String.join(", ", tests.includeTags())
                    + ": not imported; plain jk test runs every test no suite claims, so give the other tags"
                    + " suites ([test.suites.<name>] tags = [...])");
        }
        String skips = skipsTests(model);
        if (skips != null) {
            DeclaredSuite integration = out.get(TestSuites.INTEGRATION);
            out.putIfAbsent(
                    SKIPPED,
                    DeclaredSuite.ofClasses(List.of("*"), integration == null ? List.of() : integration.classes()));
            report.warning(
                    SUREFIRE + " " + skips + ": Maven runs none of this module's tests here; written as the suite "
                            + SKIPPED + ", which plain jk test leaves out and jk test -s " + SKIPPED + " runs");
        }
        return out;
    }

    /**
     * The Java line Surefire's {@code <jdkToolchain><version>} asks the tests to run on, as the
     * effective model interpolates it ({@code ${java.specification.version}} is the JDK the build
     * is read as running on, {@link ImportJdk}); a range's lower bound. Empty when it names none.
     */
    static Optional<Integer> jdkToolchain(Model model) {
        Optional<Plugin> surefire = PluginFacts.lifecycleBoundPlugin(model, SUREFIRE);
        if (surefire.isEmpty()) return Optional.empty();
        for (Xpp3Dom config : PluginFacts.configurations(surefire.get())) {
            Xpp3Dom toolchain = config.getChild("jdkToolchain");
            String version = PluginFacts.usable(PluginFacts.child(toolchain, "version"));
            if (version == null || version.contains("${")) continue;
            int line = ImportJdk.feature(version);
            if (line > 0) return Optional.of(line);
        }
        return Optional.empty();
    }

    private static boolean ignoresFailures(Model model, String plugin) {
        Optional<Plugin> runs = plugin.equals(FAILSAFE)
                ? PluginFacts.plugin(model, plugin)
                : PluginFacts.lifecycleBoundPlugin(model, plugin);
        return runs.map(p -> PluginFacts.configurations(p).stream()
                        .anyMatch(config -> Boolean.parseBoolean(PluginFacts.child(config, "testFailureIgnore"))))
                .orElse(false);
    }

    private static TestSettings mapSurefire(Plugin surefire, Model model, ImportReport.Builder report, Jvm jvm) {
        Set<String> include = new LinkedHashSet<>();
        Set<String> exclude = new LinkedHashSet<>();
        Set<String> declaredIncludes = new LinkedHashSet<>();
        Set<String> declaredExcludes = new LinkedHashSet<>();
        Set<String> excludeDependencies = new LinkedHashSet<>();
        Map<String, String> env = new LinkedHashMap<>();
        List<Xpp3Dom> configs = runConfigurations(surefire, report);
        for (Xpp3Dom config : configs) {
            env.putAll(environmentVariables(config, jvm.paths, report));
            tags(config, "groups", SUREFIRE, report).ifPresent(include::addAll);
            tags(config, "excludedGroups", SUREFIRE, report).ifPresent(exclude::addAll);
            declaredIncludes.addAll(patterns(config.getChild("includes")));
            declaredExcludes.addAll(patterns(config.getChild("excludes")));
            reportExcludesFile(config, report);
            excludeDependencies.addAll(classpathDependencyExcludes(config, report));
        }
        Selection selection = selection(List.copyOf(declaredIncludes), List.copyOf(declaredExcludes), report);
        jvm.take(configs, SUREFIRE, model, report);
        return new TestSettings(
                List.copyOf(include),
                List.copyOf(exclude),
                selection.excludeClasses(),
                List.copyOf(excludeDependencies),
                null,
                TestJvm.EMPTY,
                TestFailureMode.FAIL,
                envDecls(env),
                selection.scan());
    }

    /** What Surefire's includes and excludes come to: {@code [java.test] exclude-classes}, and the scan keys. */
    record Selection(List<String> excludeClasses, BuildBlock.TestScan scan) {}

    /**
     * Surefire's selection as jk's keys. Surefire runs the classes its {@code <includes>} match
     * (by default {@code Test*}, {@code *Test}, {@code *Tests}, {@code *TestCase}) less those its
     * {@code <excludes>} match (by default every nested class, {@code **}{@code /*$*}); jk by default
     * runs every top-level class. A POM that declares neither keeps jk's default. One that declares
     * either gets both halves written: the includes it declares or Surefire's defaults ({@code [test]
     * include-classes}, nothing when they match every class), the excludes it declares ({@code
     * [java.test] exclude-classes}), and, since its own excludes replace the default, {@code [test]
     * nested-classes}. An include jk cannot spell leaves every class runnable, with a row; an
     * exclude it cannot spell is a row.
     */
    static Selection selection(List<String> includes, List<String> excludes, ImportReport.Builder report) {
        if (includes.isEmpty() && excludes.isEmpty()) return new Selection(List.of(), BuildBlock.TestScan.DEFAULT);
        List<String> excludeClasses = new ArrayList<>();
        List<String> unmapped = new ArrayList<>();
        for (String pattern : excludes) {
            String mapped = selectionPattern(pattern);
            if (mapped == null) unmapped.add(pattern);
            else if (!excludeClasses.contains(mapped)) excludeClasses.add(mapped);
        }
        if (!unmapped.isEmpty()) {
            report.warning(SUREFIRE + " <excludes> " + String.join(", ", unmapped)
                    + ": not imported; add the classes to [java.test] exclude-classes");
        }
        List<String> includeClasses = new ArrayList<>();
        boolean everyClass = false;
        List<String> unmappedIncludes = new ArrayList<>();
        for (String pattern : includes.isEmpty() ? SUREFIRE_DEFAULT_INCLUDES : includes) {
            String mapped = selectionPattern(pattern);
            if (mapped == null) unmappedIncludes.add(pattern);
            else if (everyClass(mapped)) everyClass = true;
            else if (!includeClasses.contains(mapped)) includeClasses.add(mapped);
        }
        if (!unmappedIncludes.isEmpty()) {
            report.warning(SUREFIRE + " <includes> " + String.join(", ", unmappedIncludes)
                    + ": not imported; JumpKick runs every test class. Filter with [java.test] include-classes");
        }
        if (everyClass || !unmappedIncludes.isEmpty()) includeClasses.clear();
        return new Selection(
                List.copyOf(excludeClasses),
                new BuildBlock.TestScan(List.copyOf(includeClasses), !excludes.isEmpty(), false));
    }

    /** The patterns of an {@code <includes>} or {@code <excludes>} list; a comma list split, a regex whole. */
    private static List<String> patterns(@Nullable Xpp3Dom list) {
        List<String> out = new ArrayList<>();
        for (String declared : children(list)) {
            if (declared.startsWith("%regex[")) {
                out.add(declared);
                continue;
            }
            for (String pattern : declared.split(",")) {
                if (!pattern.isBlank()) out.add(pattern.trim());
            }
        }
        return out;
    }

    /** A Surefire pattern as a class pattern: Ant-style ({@link #classPattern}) or a {@code %regex[…]}. */
    static @Nullable String selectionPattern(String pattern) {
        return pattern.startsWith("%regex[") ? regexPattern(pattern) : classPattern(pattern);
    }

    /** Whether a class pattern matches every class name. */
    static boolean everyClass(String pattern) {
        return pattern.equals("*") || pattern.equals(REGEX + ".*");
    }

    /**
     * A Surefire {@code %regex[…]} as a {@code regex:} class pattern. Surefire matches the regex
     * against a class file's path ({@code com/acme/Foo$1.class}); jk's pattern is matched against the
     * binary name ({@code com.acme.Foo$1}). So a trailing {@code .class} (or {@code .java}) is dropped
     * and a {@code /} becomes a dot; a regex with neither that suffix nor a trailing {@code .*}, or
     * one Java cannot compile, is null.
     */
    static @Nullable String regexPattern(String pattern) {
        if (!pattern.startsWith("%regex[") || !pattern.endsWith("]")) return null;
        String r = pattern.substring("%regex[".length(), pattern.length() - 1).trim();
        boolean suffixed = false;
        for (String suffix : List.of("\\.class", ".class", "\\.java", ".java")) {
            if (r.endsWith(suffix)) {
                r = r.substring(0, r.length() - suffix.length());
                suffixed = true;
                break;
            }
        }
        if (r.isEmpty() || (!suffixed && !r.endsWith(".*"))) return null;
        r = r.replace("\\/", "[.]").replace("/", "[.]");
        try {
            Pattern.compile(r);
        } catch (PatternSyntaxException notARegex) {
            return null;
        }
        return REGEX + r;
    }

    /**
     * The Surefire configurations the module's one test run reads: the plugin's own and those of
     * executions that run the whole suite. An execution other than {@code default-test} that names
     * its own {@code <includes>} is a separate run of those classes with settings of its own
     * (Helidon's metrics module runs one class twice with different system properties and
     * environment); jk's {@code [test]} has no per-run settings, so merging them would hand every
     * test what only that run should see. It is left out, with a row naming it.
     */
    private static List<Xpp3Dom> runConfigurations(Plugin surefire, ImportReport.Builder report) {
        List<Xpp3Dom> out = new ArrayList<>();
        List<String> pluginIncludes = List.of();
        if (surefire.getConfiguration() instanceof Xpp3Dom dom) {
            out.add(dom);
            pluginIncludes = children(dom.getChild("includes"));
        }
        for (PluginExecution execution : surefire.getExecutions()) {
            if (!(execution.getConfiguration() instanceof Xpp3Dom dom)) continue;
            List<String> includes = children(dom.getChild("includes"));
            // The effective model merges the plugin's configuration into each execution's, so
            // includes it shares with the plugin are the plugin's, not the execution's own.
            boolean dedicated = !"default-test".equals(execution.getId())
                    && !includes.isEmpty()
                    && !includes.equals(pluginIncludes);
            if (dedicated) {
                report.warning(SUREFIRE + " execution " + execution.getId() + " runs "
                        + String.join(", ", includes)
                        + " with settings of its own: not imported; run those classes with jk test -S");
                continue;
            }
            out.add(dom);
        }
        return out;
    }

    /**
     * Surefire's {@code <environmentVariables>} as {@code [test] env} values. A value left
     * uninterpolated is a row, as for system properties; a path under the module is written
     * relative to it. A value that is the importing JVM's own {@code java.home} — Helidon's
     * {@code <JAVA_HOME>${java.home}</JAVA_HOME>} — names the JDK running Maven on this machine,
     * which is jk's test JDK's job to supply, so it is left out with a row.
     */
    private static Map<String, String> environmentVariables(
            Xpp3Dom config, @Nullable PortablePaths paths, ImportReport.Builder report) {
        Map<String, String> out = new LinkedHashMap<>();
        Xpp3Dom variables = config.getChild("environmentVariables");
        if (variables == null) return out;
        String javaHome = System.getProperty("java.home");
        for (Xpp3Dom variable : variables.getChildren()) {
            String name = variable.getName();
            String raw = PluginFacts.text(variable);
            String value = raw == null ? "" : raw.trim();
            if (value.contains("${") || value.contains("@{")) {
                report.warning(SUREFIRE + " environment variable " + name + "=" + value
                        + ": Maven placeholder; set it in [test] env");
                continue;
            }
            if (javaHome != null && isPath(value, javaHome)) {
                report.warning(SUREFIRE + " environment variable " + name
                        + ": the JDK running the import; not imported, set it in [test] env if a test needs it");
                continue;
            }
            String portable = portablePath("environment variable " + name, value, paths, SUREFIRE, report);
            if (portable != null) out.put(name, portable);
        }
        return out;
    }

    private static boolean isPath(String value, String path) {
        if (value.isEmpty()) return false;
        try {
            return Path.of(value).normalize().equals(Path.of(path).normalize());
        } catch (InvalidPathException notAPath) {
            return false;
        }
    }

    private static List<EnvDecl> envDecls(Map<String, String> env) {
        List<EnvDecl> out = new ArrayList<>();
        env.forEach((k, v) -> out.add(new EnvDecl.Set(k, v)));
        return List.copyOf(out);
    }

    /**
     * A plain comma- or pipe-separated tag list, as {@code [test]} writes it; empty when the element
     * is absent, and a row instead when the value is a tag expression jk's list cannot spell.
     */
    private static Optional<List<String>> tags(
            Xpp3Dom config, String element, String plugin, ImportReport.Builder report) {
        String value = PluginFacts.child(config, element);
        if (value == null) return Optional.empty();
        if (value.chars().anyMatch(c -> TAG_EXPRESSION_OPERATORS.indexOf(c) >= 0)) {
            report.warning(plugin + " <" + element + "> " + value
                    + ": tag expression not imported; give each tag a suite, [test.suites.<name>] tags = [...]");
            return Optional.empty();
        }
        List<String> tags = new ArrayList<>();
        for (String tag : value.split("[,|]")) {
            if (!tag.isBlank()) tags.add(tag.trim());
        }
        return Optional.of(tags);
    }

    /** {@code <excludesFile>} is a row: its classes are not read. */
    private static void reportExcludesFile(Xpp3Dom config, ImportReport.Builder report) {
        String file = PluginFacts.child(config, "excludesFile");
        if (file != null) {
            report.warning(SUREFIRE + " <excludesFile> " + file
                    + ": not imported; list its classes in [java.test] exclude-classes");
        }
    }

    /**
     * {@code <classpathDependencyExcludes>} as {@code [java.test] exclude-dependencies} coordinates, from
     * child elements or a comma-separated value; an entry that is not {@code group:artifact} is a row.
     */
    private static List<String> classpathDependencyExcludes(Xpp3Dom config, ImportReport.Builder report) {
        Xpp3Dom element = config.getChild("classpathDependencyExcludes");
        if (element == null) return List.of();
        List<String> declared = children(element);
        String inline = PluginFacts.text(element);
        if (element.getChildCount() == 0 && inline != null) declared.add(inline);
        List<String> out = new ArrayList<>();
        List<String> unmapped = new ArrayList<>();
        for (String value : declared) {
            for (String coordinate : value.split(",")) {
                String c = coordinate.trim();
                if (c.isEmpty()) continue;
                String[] parts = c.split(":", -1);
                if (parts.length != 2 || parts[0].isBlank() || parts[1].isBlank() || c.contains("${")) {
                    unmapped.add(c);
                } else if (!out.contains(c)) {
                    out.add(c);
                }
            }
        }
        if (!unmapped.isEmpty()) {
            report.warning(SUREFIRE + " <classpathDependencyExcludes> " + String.join(", ", unmapped)
                    + ": not imported; add group:artifact entries to [java.test] exclude-dependencies");
        }
        return out;
    }

    /**
     * A Surefire file pattern as a class pattern: {@code **}{@code /*PerformanceTest.java} is
     * {@code *PerformanceTest} (that simple name in any package), {@code org/acme/**}{@code /*IT}
     * is {@code org.acme.*IT}. Null when the pattern is a regex or uses a wildcard jk has not.
     */
    static @Nullable String classPattern(String pattern) {
        return TestClassPatterns.ant(pattern);
    }

    /**
     * The one {@code [java.test] jvm-args} / {@code system-properties} pair a module has. Surefire fills
     * it; Failsafe fills whichever half Surefire left empty, and what it cannot land is a row, since
     * jk runs every suite with the same test JVM settings.
     */
    private static final class Jvm {
        private final List<String> jvmArgs = new ArrayList<>();
        private final Map<String, String> properties = new LinkedHashMap<>();
        /** {@code <reuseForks>false</reuseForks>}: a fresh test JVM per class ({@code [java.test] classes-per-jvm = 1}). */
        private boolean jvmPerClass;

        private final @Nullable PortablePaths paths;

        Jvm(@Nullable PortablePaths paths) {
            this.paths = paths;
        }

        TestJvm toTestJvm() {
            return new TestJvm(jvmArgs, properties).withClassesPerJvm(jvmPerClass ? 1 : 0);
        }

        /**
         * {@code <argLine>} tokens minus {@code ${argLine}} / {@code @{argLine}} and the JaCoCo
         * agent (coverage is {@code jk test -T}); the {@code argLine} property counts when
         * the plugin declares none. Failsafe's values behind Surefire's are a row.
         */
        void take(List<Xpp3Dom> configs, String label, Model model, ImportReport.Builder report) {
            List<String> args = new ArrayList<>();
            Map<String, String> props = new LinkedHashMap<>();
            boolean configured = false;
            for (Xpp3Dom config : configs) {
                // reuseForks = false with forked JVMs (forkCount above 0): each class in a JVM of
                // its own, which the argLine's heap (commons-io's -Xmx25M) is sized for.
                boolean reuse = EnvValues.parseBool(PluginFacts.usable(PluginFacts.text(config.getChild("reuseForks"))))
                        .orElse(true);
                String forks = PluginFacts.usable(PluginFacts.text(config.getChild("forkCount")));
                if (!reuse && !inProcess(forks)) jvmPerClass = true;
                String argLine = PluginFacts.text(config.getChild("argLine"));
                if (argLine != null) {
                    configured = true;
                    args.addAll(jvmArgs(argLine, paths, label, report));
                }
                props.putAll(systemProperties(config, paths, label, report));
            }
            if (!configured) {
                String argLine = model.getProperties().getProperty("argLine");
                if (argLine != null) args.addAll(jvmArgs(argLine, paths, label, report));
            }
            if (!args.isEmpty()) {
                if (jvmArgs.isEmpty()) {
                    jvmArgs.addAll(args);
                } else if (!jvmArgs.equals(args)) {
                    report.warning(label + " <argLine> " + String.join(" ", args)
                            + ": not imported; merge it into [java.test] jvm-args by hand");
                }
            }
            if (!props.isEmpty()) {
                if (properties.isEmpty()) {
                    properties.putAll(props);
                } else if (!properties.equals(props)) {
                    report.warning(label + " system properties " + render(props)
                            + ": not imported; merge them into [java.test] system-properties by hand");
                }
            }
        }

        /** Surefire's {@code forkCount} 0 (or {@code 0C}): the tests run in Maven's JVM, no fork to renew. */
        private static boolean inProcess(@Nullable String forkCount) {
            if (forkCount == null) return false;
            String n = forkCount.strip();
            if (n.endsWith("C") || n.endsWith("c")) n = n.substring(0, n.length() - 1);
            try {
                return Double.parseDouble(n) == 0;
            } catch (NumberFormatException notANumber) {
                return false;
            }
        }

        private static String render(Map<String, String> props) {
            List<String> out = new ArrayList<>();
            props.forEach((k, v) -> out.add("-D" + k + "=" + v));
            return String.join(" ", out);
        }
    }

    /** The argLine's tokens minus placeholders left uninterpolated and the JaCoCo agent. */
    private static List<String> jvmArgs(
            String argLine, @Nullable PortablePaths paths, String label, ImportReport.Builder report) {
        List<String> out = new ArrayList<>();
        for (String token : argLine.trim().split("\\s+")) {
            if (token.isEmpty() || token.contains("${") || token.contains("@{")) continue;
            if (token.startsWith("-javaagent:") && token.contains("jacoco")) continue;
            String portable = portablePath("<argLine> " + token, token, paths, label, report);
            if (portable != null) out.add(portable);
        }
        return out;
    }

    /**
     * {@code <systemPropertyVariables><k>v</k>} and {@code <systemProperties><property>} as {@code
     * k -> v}. A value the effective model left uninterpolated ({@code ${…}} / {@code @{…}}) names a
     * build-time path or a plugin placeholder jk has no value for; it is a row, not a property.
     */
    private static Map<String, String> systemProperties(
            Xpp3Dom config, @Nullable PortablePaths paths, String label, ImportReport.Builder report) {
        Map<String, String> out = new LinkedHashMap<>();
        Xpp3Dom variables = config.getChild("systemPropertyVariables");
        if (variables != null) {
            for (Xpp3Dom variable : variables.getChildren()) {
                put(out, variable.getName(), PluginFacts.text(variable), paths, label, report);
            }
        }
        Xpp3Dom properties = config.getChild("systemProperties");
        if (properties != null) {
            for (Xpp3Dom property : properties.getChildren()) {
                String name = PluginFacts.child(property, "name");
                if (name != null) {
                    put(out, name, PluginFacts.text(property.getChild("value")), paths, label, report);
                }
            }
        }
        return out;
    }

    private static void put(
            Map<String, String> out,
            String name,
            @Nullable String raw,
            @Nullable PortablePaths paths,
            String label,
            ImportReport.Builder report) {
        String value = raw == null ? "" : raw.trim();
        if (value.contains("${") || value.contains("@{")) {
            report.warning(label + " system property " + name + "=" + value
                    + ": Maven placeholder; set it in [java.test] system-properties");
            return;
        }
        String portable = portablePath("system property " + name, value, paths, label, report);
        if (portable != null) out.put(name, portable);
    }

    /**
     * The effective model interpolates {@code ${project.basedir}}, {@code ${project.build.directory}}
     * and the like into this checkout's absolute paths. A path in the reactor is written from the
     * module's directory, since jk forks the test JVM there as Surefire does. A value with any other
     * path of this machine is null, and an absolute path the POM itself writes ({@code /dev/urandom})
     * stays; each is a row.
     */
    private static @Nullable String portablePath(
            String what, String value, @Nullable PortablePaths paths, String label, ImportReport.Builder report) {
        if (paths == null) return value;
        String portable = paths.portable(value);
        if (portable == null) {
            report.warning(label + " " + what + " names a path on this machine and is not imported; set it in"
                    + " [java.test] if the tests need it");
        } else if (PortablePaths.isAbsolute(portable)) {
            report.warning(label + " " + what + " is the absolute path " + portable
                    + ", written as is; a machine without it needs another");
        }
        return portable;
    }

    /** The suite of the tests a module has and Surefire is told not to run. */
    static final String SKIPPED = "skipped";

    /** How the POM tells Surefire to run no test, as it writes it; null when it runs them. */
    private static @Nullable String skipsTests(Model model) {
        Plugin surefire = PluginFacts.lifecycleBoundPlugin(model, SUREFIRE).orElse(null);
        if (surefire != null) {
            for (Xpp3Dom config : PluginFacts.configurations(surefire)) {
                for (String key : List.of("skipTests", "skip")) {
                    if (isTrue(PluginFacts.child(config, key))) return "<" + key + ">";
                }
            }
        }
        for (String property : List.of("skipTests", "maven.test.skip")) {
            if (isTrue(model.getProperties().getProperty(property))) return property;
        }
        return null;
    }

    private static boolean isTrue(@Nullable String value) {
        return value != null && EnvValues.parseBool(value).orElse(false);
    }

    /**
     * Failsafe's second test pass is jk's {@code integration} suite: its {@code <includes>}, or
     * Failsafe's defaults, as class patterns over the test sources, less its {@code <excludes>}. A
     * pattern the class syntax cannot spell and the tag filters are rows. Its JVM settings land in
     * the same keys as Surefire's; null when no include maps.
     */
    private static @Nullable DeclaredSuite mapFailsafe(
            Plugin failsafe, Model model, ImportReport.Builder report, Jvm jvm) {
        Set<String> includes = new LinkedHashSet<>();
        Set<String> excludes = new LinkedHashSet<>();
        for (Xpp3Dom config : PluginFacts.configurations(failsafe)) {
            includes.addAll(children(config.getChild("includes")));
            excludes.addAll(children(config.getChild("excludes")));
            for (String element : new String[] {"groups", "excludedGroups"}) {
                String value = PluginFacts.child(config, element);
                if (value != null) {
                    report.warning("maven-failsafe-plugin <" + element + "> " + value
                            + ": not imported; select with jk test -s integration -I");
                }
            }
        }
        List<String> declared = includes.isEmpty() ? FAILSAFE_DEFAULT_INCLUDES : List.copyOf(includes);
        List<String> patterns = classPatterns(declared, "<includes>", "classes", report);
        List<String> excluded = classPatterns(excludes, "<excludes>", "exclude-classes", report);
        jvm.take(PluginFacts.configurations(failsafe), FAILSAFE, model, report);
        return patterns.isEmpty() ? null : DeclaredSuite.ofClasses(patterns, excluded);
    }

    /**
     * Without a Failsafe in the build, a test class named the way Failsafe's defaults match
     * ({@code IT*}, {@code *IT}, {@code *ITCase}) never runs under {@code mvn test} or {@code mvn
     * verify}: Surefire's defaults leave it out, and only a profile's Failsafe would run it. Those
     * names are the {@code integration} suite, so plain {@code jk test} leaves them out too; null
     * when the test sources hold no such class.
     */
    private static @Nullable DeclaredSuite unboundIntegration(Model model, ImportReport.Builder report) {
        Path tests = testSourceDirectory(model);
        if (tests == null) return null;
        boolean found;
        try {
            found = PathUtil.anyRegularFile(
                    tests, d -> false, f -> integrationName(f.getFileName().toString()));
        } catch (IOException e) {
            return null;
        }
        if (!found) return null;
        report.warning("IT*, *IT and *ITCase classes: integration suite; run with jk test -s integration");
        return DeclaredSuite.ofClasses(classPatterns(FAILSAFE_DEFAULT_INCLUDES, "<includes>", "classes", report));
    }

    /** Whether {@code fileName} is a source file Failsafe's default includes would select. */
    static boolean integrationName(String fileName) {
        int dot = fileName.lastIndexOf('.');
        if (dot <= 0) return false;
        String ext = fileName.substring(dot + 1);
        if (!ext.equals("java") && !ext.equals("kt") && !ext.equals("groovy")) return false;
        String simple = fileName.substring(0, dot);
        return simple.startsWith("IT") || simple.endsWith("IT") || simple.endsWith("ITCase");
    }

    private static @Nullable Path testSourceDirectory(Model model) {
        String declared = model.getBuild() == null ? null : model.getBuild().getTestSourceDirectory();
        File base = model.getProjectDirectory();
        if (declared != null && !declared.isBlank()) {
            Path p = Path.of(declared);
            if (!p.isAbsolute() && base != null) p = base.toPath().resolve(p);
            return Files.isDirectory(p) ? p : null;
        }
        if (base == null) return null;
        Path conventional = base.toPath().resolve("src/test/java");
        return Files.isDirectory(conventional) ? conventional : null;
    }

    /**
     * Failsafe's Ant-style {@code values} (comma lists allowed) as distinct class patterns; one the
     * class syntax cannot spell is a row naming the {@code [test.suites.integration]} key.
     */
    private static List<String> classPatterns(
            Collection<String> values, String element, String key, ImportReport.Builder report) {
        List<String> patterns = new ArrayList<>();
        List<String> unmapped = new ArrayList<>();
        for (String value : values) {
            for (String pattern : value.split(",")) {
                if (pattern.isBlank()) continue;
                String mapped = classPattern(pattern.trim());
                if (mapped == null) unmapped.add(pattern.trim());
                else if (!patterns.contains(mapped)) patterns.add(mapped);
            }
        }
        if (!unmapped.isEmpty()) {
            report.warning("maven-failsafe-plugin " + element + " " + String.join(", ", unmapped)
                    + ": not imported; add the classes to [test.suites.integration] " + key);
        }
        return List.copyOf(patterns);
    }

    private static List<String> children(@Nullable Xpp3Dom list) {
        List<String> values = new ArrayList<>();
        if (list == null) return values;
        for (Xpp3Dom child : list.getChildren()) {
            String value = PluginFacts.text(child);
            if (value != null && !value.isBlank()) values.add(value.trim());
        }
        return values;
    }
}
