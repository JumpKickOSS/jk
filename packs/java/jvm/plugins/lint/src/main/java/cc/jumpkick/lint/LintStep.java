// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lint;

import static java.nio.file.StandardCopyOption.REPLACE_EXISTING;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.DeterministicProperties;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.build.TaskExec;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.function.Consumer;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.ZipFile;
import org.jspecify.annotations.Nullable;

/**
 * The lint step's body: fork {@code java -cp <tool closure> <main> <args>} on the build JDK with
 * the tool's XML report as its output, read the report back as {@link Finding}s, report each as a
 * diagnostic with its rule id, and fail the step when a finding reaches the tool's threshold —
 * its own {@code <tool>-fail-on}, else the table's {@code fail-on}. A tool that wrote no report
 * failed on its own terms: the step fails with the tool's last lines. Checkstyle's classpath is
 * its closure plus the {@code checkstyle-classpath} jars, so a rule set, header or suppressions
 * file may be a resource inside one of them, named as Checkstyle resolves it.
 */
final class LintStep {

    /** How many trailing output lines a failure message carries. */
    private static final int TAIL = 40;

    /** PMD's exit for violations found ({@code --no-fail-on-violation} keeps it at zero) and for recoverable errors. */
    private static final Set<Integer> PMD_RAN = Set.of(0, 4, 5);

    /**
     * The ruleset {@code maven-pmd-plugin} runs when a POM names none, by the name Maven gives it.
     * PMD ships no such ruleset, so the step hands PMD the copy jk carries.
     */
    static final String MAVEN_PMD_DEFAULT = "rulesets/java/maven-pmd-plugin-default.xml";

    private LintStep() {}

    /**
     * The lint tool's JVM collects with the serial collector and gives back what a collection
     * leaves over 30 % free, under the JVM's own ceiling. The tools allocate on one thread for a
     * few seconds; G1's regions, remembered sets and parallel workers cost them memory and CPU and
     * buy no wall: alone on 7 cores, Checkstyle, PMD and SpotBugs over commons-io peaked at 288,
     * 247 and 401 MiB against 439, 312 and 422 under G1 at the same walls and no more CPU, and
     * the three run at once beside the build. With no ceiling of jk's at all, Checkstyle over
     * commons-collections held 1.2 GiB (a quarter of RAM is the JVM's own), where Maven runs it
     * inside its own JVM. The JIT stays tiered: C1 alone took half the CPU but 40-60 % more wall
     * on commons-lang's Checkstyle.
     */
    static final List<String> TOOL_JVM_FLAGS =
            List.of("-XX:+UseSerialGC", "-XX:MinHeapFreeRatio=10", "-XX:MaxHeapFreeRatio=30");

    static void run(TaskExec exec, LintTool tool) throws Exception {
        run(exec, tool, null);
    }

    /**
     * {@link #run(TaskExec, LintTool)} for the table's own tool ({@code run} null) or for one {@code
     * [java.lint.<run>]} Checkstyle run, whose configuration is the entry's ({@link LintPlugin#scoped})
     * and whose tool, rule set, classpath, suppressions and header extras carry the run's name.
     */
    static void run(TaskExec exec, LintTool tool, @Nullable String run) throws Exception {
        PluginConfig config = run == null ? exec.config() : LintPlugin.scoped(exec.config(), run);
        String label = tool.id() + (run == null ? "" : ":" + run);
        if (tool == LintTool.SPOTBUGS) {
            config.stringOpt("spotbugs-version").ifPresent(v -> SpotBugsFloor.check(v, exec.javaHome()));
        }
        List<Path> roots = existingRoots(exec.moduleDir(), LintPlugin.sourceRoots(tool, config));
        Path out = exec.outputDir(tool.out(run));
        Path report = out.resolve(tool.report());
        Files.deleteIfExists(report);
        if (tool == LintTool.SPOTBUGS
                ? !hasClasses(exec.classesDir())
                : !hasFiles(tool, exec.moduleDir(), roots, config)) {
            exec.label(label + (tool == LintTool.SPOTBUGS ? " (no classes)" : " (no sources)"));
            Files.writeString(report, "");
            return;
        }
        List<Path> classpath = new ArrayList<>(ToolJars.classpath(exec.requireExtra(extra(tool.id(), run))));
        if (tool == LintTool.CHECKSTYLE) {
            Optional<Path> jars = exec.extra(extra("checkstyle-classpath", run));
            if (jars.isPresent()) classpath.addAll(ToolJars.classpath(jars.get()));
        }
        String missing = missingConfiguration(tool, exec.moduleDir(), config, classpath);
        if (missing != null) {
            exec.diagnostic(
                    Finding.WARNING,
                    null,
                    0,
                    0,
                    label + ": `" + missing + "` is not a file in the module; nothing linted"
                            + "\n  copy the rule set there or point [java.lint] " + tool.id() + " at it"
                            + (tool == LintTool.CHECKSTYLE
                                    ? "\n  a jar resource works when checkstyle-classpath names the jar"
                                    : ""));
            exec.label(label + " (no configuration)");
            Files.writeString(report, "");
            return;
        }
        List<String> args = arguments(tool, exec, config, roots, report, run);
        exec.label(label + " (" + roots.size() + (roots.size() == 1 ? " root" : " roots") + ")");
        List<String> output = new ArrayList<>();
        int exit = exec
                .java()
                .args(TOOL_JVM_FLAGS)
                .classpath(classpath)
                .mainClass(tool.main())
                .args(args)
                .cwd(exec.moduleDir())
                .stream(output::add);
        // Checkstyle opens its -o file before it reads the configuration, so a rule set it cannot
        // load leaves an empty report behind it: that is a failed run, not a clean one.
        List<String> tail = output.subList(Math.max(0, output.size() - TAIL), output.size());
        String said = tail.isEmpty() ? "" : ":\n" + String.join("\n", tail);
        if (!Files.isRegularFile(report) || Files.size(report) == 0 || !ran(tool, exit)) {
            throw new IllegalStateException(label + " failed (exit " + exit + ") before writing its report" + said);
        }
        List<Finding> findings = Reports.parse(tool, report, roots, exclusions(tool, exec));
        if (tool == LintTool.CHECKSTYLE && !checkstyleFinished(exit, findings)) {
            throw new IllegalStateException(label + " failed (exit " + exit + ") part way through its files" + said);
        }
        String failOnKey = config.stringOpt(tool.id() + "-fail-on").isPresent() ? tool.id() + "-fail-on" : "fail-on";
        String failOn = config.stringOpt(failOnKey).orElse(Finding.ERROR);
        if (tool == LintTool.SPOTBUGS) {
            // What SpotBugs could not follow it does not judge; it is no finding, so no threshold counts it.
            List<String> absent = Reports.missingClasses(report);
            if (!absent.isEmpty())
                exec.diagnostic(
                        Finding.WARNING,
                        null,
                        0,
                        0,
                        label + ": " + absent.size() + (absent.size() == 1 ? " class" : " classes")
                                + " the analysis needs are not on the compile classpath: " + String.join(", ", absent));
        }
        int errors = 0;
        for (Finding finding : findings) {
            exec.diagnostic(finding.severity(), finding.file(), finding.line(), finding.col(), finding.text());
            if (fails(finding, failOn)) errors++;
        }
        if (errors > 0) {
            throw new IllegalStateException(label + ": " + errors + (errors == 1 ? " finding" : " findings")
                    + " at or above `" + failOnKey + " = \"" + failOn + "\"` (" + findings.size() + " in all)");
        }
    }

    /** The name an extra is handed to the step under: the table's own, or the run's with the run's name after it. */
    static String extra(String artifact, @Nullable String run) {
        return run == null ? artifact : artifact + "-" + run;
    }

    /** Whether {@code finding} fails the step under {@code failOn}: error, warning or never. */
    static boolean fails(Finding finding, String failOn) {
        return switch (failOn) {
            case "never" -> false;
            case Finding.WARNING -> true;
            case Finding.ERROR -> finding.isError();
            default ->
                throw new IllegalArgumentException("fail-on = \"" + failOn + "\" is not one of error, warning, never");
        };
    }

    /** Whether {@code exit} is one the tool uses after a completed analysis — findings included. */
    static boolean ran(LintTool tool, int exit) {
        return switch (tool) {
            case CHECKSTYLE -> true; // the exit is the error count
            case PMD -> PMD_RAN.contains(exit);
            case SPOTBUGS -> exit == 0; // its findings and errors are in the report: no -exitcode is asked for
            case DETEKT -> exit == 0 || exit == 2; // 2: the configured issue budget is spent
        };
    }

    /**
     * Whether Checkstyle's {@code exit} is a finished run's: it exits with its error count, as the
     * system keeps it (the low eight bits), and with -1 or -2 (255 or 254) when it stops on a bad
     * command line or on an exception part way through the files, after closing a well-formed
     * report of the files it got to. Either of those two is a stop unless {@code findings} holds
     * that many errors.
     */
    static boolean checkstyleFinished(int exit, List<Finding> findings) {
        int status = exit & 0xFF;
        if (status < 254) return true;
        long errors = findings.stream().filter(Finding::isError).count();
        return (errors & 0xFF) == status;
    }

    /** The tool's command line for the table's own run, its report at {@code report}. */
    static List<String> arguments(LintTool tool, TaskExec exec, List<Path> roots, Path report) {
        return arguments(tool, exec, exec.config(), roots, report, null);
    }

    /** The tool's command line under {@code config}, its report at {@code report}; {@code run} names a Checkstyle run's extras. */
    static List<String> arguments(
            LintTool tool, TaskExec exec, PluginConfig config, List<Path> roots, Path report, @Nullable String run) {
        Path module = exec.moduleDir();
        List<String> args = new ArrayList<>();
        switch (tool) {
            case CHECKSTYLE -> {
                String ruleSet = checkstyleLocation(exec, config, "checkstyle", extra("checkstyle-config", run));
                Map<String, String> properties = new LinkedHashMap<>(config.stringMap("checkstyle-properties"));
                if (config.stringOpt("checkstyle-suppressions").isPresent()) {
                    String suppressions = checkstyleLocation(
                            exec, config, "checkstyle-suppressions", extra("checkstyle-suppressions", run));
                    properties.put("checkstyle.suppressions.file", suppressions);
                    ruleSet = withSuppressionFilter(ruleSet, suppressions, report);
                }
                args.addAll(List.of("-c", ruleSet));
                if (config.stringOpt("checkstyle-header").isPresent()) {
                    properties.put(
                            "checkstyle.header.file",
                            checkstyleLocation(exec, config, "checkstyle-header", extra("checkstyle-header", run)));
                }
                if (!properties.isEmpty()) {
                    args.addAll(List.of(
                            "-p", checkstyleProperties(report, properties).toString()));
                }
                args.addAll(List.of("-f", "xml", "-o", report.toString()));
                for (String glob : config.stringList("exclude")) args.addAll(List.of("-x", excludeRegex(glob)));
                args.addAll(checkstyleFiles(config, module, roots, report));
            }
            case PMD -> {
                args.addAll(List.of("check", "--no-cache", "--no-progress", "--no-fail-on-violation"));
                args.addAll(List.of("--format", "xml", "--report-file", report.toString()));
                for (Path root : roots) args.addAll(List.of("--dir", root.toString()));
                List<String> rulesets = new ArrayList<>();
                for (String ruleset : config.stringList("pmd")) {
                    if (ruleset.equals(MAVEN_PMD_DEFAULT)) {
                        Path out =
                                Objects.requireNonNull(report.toAbsolutePath().getParent(), "report dir");
                        rulesets.add(bundledMavenDefault(out).toString());
                    } else {
                        rulesets.add(
                                LintPlugin.isFile(ruleset)
                                        ? module.resolve(ruleset).toString()
                                        : ruleset);
                    }
                }
                args.addAll(List.of("--rulesets", String.join(",", rulesets)));
                // The rules that resolve types read the module's own classes and what it compiles against.
                List<Path> aux = new ArrayList<>(List.of(exec.classesDir()));
                aux.addAll(exec.compileClasspath());
                args.addAll(List.of("--aux-classpath", Classpaths.join(aux)));
            }
            case SPOTBUGS -> {
                args.addAll(List.of("-xml:withMessages", "-output", report.toString()));
                // The confidence floor, as SpotBugs spells it (-low, -medium, -high); medium is
                // SpotBugs's own default and the Maven plugin's.
                args.add("-" + config.stringOpt("spotbugs-threshold").orElse("medium"));
                args.add("-effort:" + config.stringOpt("spotbugs-effort").orElse("default"));
                if (!roots.isEmpty()) args.addAll(List.of("-sourcepath", Classpaths.join(roots)));
                List<Path> aux = exec.compileClasspath();
                if (!aux.isEmpty()) args.addAll(List.of("-auxclasspath", Classpaths.join(aux)));
                for (String exclude : config.stringList("spotbugs-exclude")) {
                    args.addAll(List.of("-exclude", module.resolve(exclude).toString()));
                }
                long maxRank = config.intValue("spotbugs-max-rank", 0);
                if (maxRank > 0) args.addAll(List.of("-maxRank", Long.toString(maxRank)));
                List<String> omit = config.stringList("spotbugs-omit-visitors");
                if (!omit.isEmpty()) args.addAll(List.of("-omitVisitors", String.join(",", omit)));
                List<String> visitors = config.stringList("spotbugs-visitors");
                if (!visitors.isEmpty()) args.addAll(List.of("-visitors", String.join(",", visitors)));
                // Detector plugins ride -pluginList as SpotBugs spells it: a path list, one jar each.
                exec.extra(extra("spotbugs-plugins", run))
                        .ifPresent(plugins -> args.addAll(List.of("-pluginList", pluginList(plugins))));
                args.add(exec.classesDir().toString());
            }
            case DETEKT -> {
                args.addAll(List.of("--input", commaJoined(roots), "--report", "xml:" + report));
                List<String> excludes = config.stringList("exclude");
                if (!excludes.isEmpty()) args.addAll(List.of("--excludes", String.join(",", excludes)));
                config.stringOpt("detekt-config")
                        .ifPresent(cfg -> args.addAll(
                                List.of("--config", module.resolve(cfg).toString(), "--build-upon-default-config")));
            }
        }
        return args;
    }

    /**
     * The location {@code config} names under {@code key}, as Checkstyle is handed it: the
     * engine-fetched {@code extra} for a URL, the module's file when the module holds it, else the
     * value as written — a resource Checkstyle finds on its classpath.
     */
    private static String checkstyleLocation(TaskExec exec, PluginConfig config, String key, String extra) {
        String configured = config.string(key);
        if (LintPlugin.isUrl(configured)) return exec.requireExtra(extra).toString();
        Path file = exec.moduleDir().resolve(configured);
        return Files.isRegularFile(file) ? file.toString() : configured;
    }

    /** The opening tag of a rule set's root module, {@code <module name="Checker">}, however spelled. */
    private static final Pattern CHECKER = Pattern.compile("<module\\s+name\\s*=\\s*[\"']Checker[\"']\\s*>");

    /**
     * The rule set at {@code ruleSet} with a suppression filter over {@code suppressions} under its
     * root module, written beside {@code report}: maven-checkstyle-plugin adds the {@code
     * <suppressionsLocation>} file to the checker itself, so its suppressions hold whether or not
     * the rule set names a {@code SuppressionFilter} (commons-text's names none). A rule set that
     * is not a file here (a resource on Checkstyle's classpath) or has no {@code Checker} module
     * is handed over as it is, with the property alone.
     */
    static String withSuppressionFilter(String ruleSet, String suppressions, Path report) {
        Path file = Path.of(ruleSet);
        if (!Files.isRegularFile(file)) return ruleSet;
        try {
            String text = Files.readString(file, StandardCharsets.UTF_8);
            Matcher m = CHECKER.matcher(text);
            if (!m.find()) return ruleSet;
            String filter = "\n  <module name=\"SuppressionFilter\">\n    <property name=\"file\" value=\""
                    + xmlAttribute(suppressions) + "\"/>\n  </module>";
            Path out = Objects.requireNonNull(report.toAbsolutePath().getParent(), "report dir")
                    .resolve("checkstyle-rules.xml");
            Files.createDirectories(out.getParent());
            Files.writeString(
                    out, text.substring(0, m.end()) + filter + text.substring(m.end()), StandardCharsets.UTF_8);
            return out.toString();
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private static String xmlAttribute(String value) {
        return value.replace("&", "&amp;")
                .replace("<", "&lt;")
                .replace(">", "&gt;")
                .replace("\"", "&quot;");
    }

    /**
     * Checkstyle's {@code -p} file beside {@code report}, defining {@code properties}: {@code
     * checkstyle.suppressions.file} and {@code checkstyle.header.file} — the properties {@code
     * maven-checkstyle-plugin} binds {@code <suppressionsLocation>} and {@code <headerLocation>} to,
     * which a rule set's {@code SuppressionFilter} and {@code Header} read — and every {@code
     * checkstyle-properties} entry, as {@code <propertyExpansion>} hands them over.
     */
    static Path checkstyleProperties(Path report, Map<String, String> properties) {
        Path out = Objects.requireNonNull(report.toAbsolutePath().getParent(), "report dir");
        Path file = out.resolve("checkstyle.properties");
        try {
            Files.createDirectories(out);
            Files.writeString(file, DeterministicProperties.render(properties), StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return file;
    }

    /** jk's copy of Maven's default ruleset, written under {@code out} for PMD to read as a file. */
    static Path bundledMavenDefault(Path out) {
        Path file = out.resolve("maven-pmd-plugin-default.xml");
        try (InputStream in = LintStep.class.getResourceAsStream("maven-pmd-plugin-default.xml")) {
            Files.createDirectories(out);
            Files.copy(Objects.requireNonNull(in, "bundled maven-pmd-plugin-default.xml"), file, REPLACE_EXISTING);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return file;
    }

    /** The module's {@code pmd-exclude} file read, or nothing left out; other tools have no such file. */
    static PmdExclusions exclusions(LintTool tool, TaskExec exec) throws IOException {
        if (tool != LintTool.PMD) return PmdExclusions.NONE;
        Optional<String> file = exec.config().stringOpt("pmd-exclude");
        if (file.isEmpty()) return PmdExclusions.NONE;
        Path path = exec.moduleDir().resolve(file.get());
        if (!Files.isRegularFile(path)) {
            exec.diagnostic(
                    Finding.WARNING,
                    null,
                    0,
                    0,
                    "pmd: [java.lint] pmd-exclude `" + file.get() + "` is not a file in the module; nothing excluded");
            return PmdExclusions.NONE;
        }
        return PmdExclusions.read(path);
    }

    /**
     * A module-relative Ant-style path glob ({@code **}{@code /generated/**}) as the regular
     * expression Checkstyle's {@code -x} finds in a file's absolute path: {@code **} spans
     * directories, {@code *} and {@code ?} stay within one name, and the match starts at a name
     * boundary and, unless the glob ends open, ends with the path.
     */
    static String excludeRegex(String glob) {
        String g = glob.replace('\\', '/');
        if (g.startsWith("**/")) g = g.substring(3);
        StringBuilder re = new StringBuilder("(?:^|/)");
        for (int i = 0; i < g.length(); i++) {
            char c = g.charAt(i);
            if (c == '*' && i + 1 < g.length() && g.charAt(i + 1) == '*') {
                if (i + 2 < g.length() && g.charAt(i + 2) == '/') {
                    re.append("(?:.*/)?"); // `**/` inside the glob spans no directory as well as many
                    i += 2;
                } else {
                    re.append(".*");
                    i++;
                }
            } else if (c == '*') {
                re.append("[^/]*");
            } else if (c == '?') {
                re.append("[^/]");
            } else if ("\\.[]{}()<>+-=!^$|".indexOf(c) >= 0) {
                re.append('\\').append(c);
            } else {
                re.append(c);
            }
        }
        if (!g.endsWith("**")) re.append('$');
        return re.toString();
    }

    /** detekt's list form: paths separated by commas. */
    private static String commaJoined(List<Path> roots) {
        List<String> names = new ArrayList<>();
        for (Path root : roots) names.add(root.toString());
        return String.join(",", names);
    }

    /**
     * Whether {@code roots} hold a file for {@code tool} to read: Checkstyle refuses an empty file
     * set ({@link #forEachChecked} is what it reads), so its {@code exclude} globs are applied here
     * the way its {@code -x} applies them, and a module whose every source they cover has nothing to
     * lint.
     */
    static boolean hasFiles(LintTool tool, Path module, List<Path> roots, PluginConfig config) throws IOException {
        if (roots.isEmpty()) return false;
        if (tool != LintTool.CHECKSTYLE) return true;
        List<Pattern> excludes = new ArrayList<>();
        for (String glob : config.stringList("exclude")) excludes.add(Pattern.compile(excludeRegex(glob)));
        boolean[] found = {false};
        forEachChecked(config, module, roots, path -> {
            if (excludes.stream().noneMatch(p -> p.matcher(path).find())) found[0] = true;
        });
        return found[0];
    }

    /** Whether {@code classes} holds a class file: SpotBugs exits in error over a tree of none. */
    private static boolean hasClasses(Path classes) throws IOException {
        boolean[] found = {false};
        PathUtil.forEachRegularFile(classes, (file, attrs) -> {
            if (file.toString().endsWith(".class")) found[0] = true;
        });
        return found[0];
    }

    /**
     * Each file Checkstyle checks, absolute and spelled with slashes: those under {@code roots} that
     * {@code checkstyle-includes} covers, the Java sources when it is not written, as
     * maven-checkstyle-plugin's {@code <includes>} are. Version control's and jk's own directories
     * and a member's build output are nobody's sources.
     */
    private static void forEachChecked(PluginConfig config, Path module, List<Path> roots, Consumer<String> visit)
            throws IOException {
        List<String> includes = config.stringList("checkstyle-includes");
        List<Pattern> read = (includes.isEmpty() ? List.of("**/*.java") : includes)
                .stream().map(g -> Pattern.compile(excludeRegex(g))).toList();
        Path base = module.toAbsolutePath().normalize();
        for (Path root : roots) {
            PathUtil.forEachRegularFile(root, LintStep::notSources, (file, attrs) -> {
                Path f = file.toAbsolutePath();
                String rel =
                        (f.startsWith(base) ? base.relativize(f) : f).toString().replace('\\', '/');
                if (read.stream().anyMatch(p -> p.matcher(rel).find()))
                    visit.accept(f.toString().replace('\\', '/'));
            });
        }
    }

    private static boolean notSources(Path dir) {
        String name = String.valueOf(dir.getFileName());
        return name.equals(".git")
                || name.equals(".jk")
                || name.equals(OutputDirs.TARGET) && Files.isRegularFile(dir.resolveSibling(ManifestNames.MANIFEST));
    }

    /**
     * What Checkstyle reads ({@link #forEachChecked}), as arguments. Handed a root, Checkstyle reads
     * every file in it (a {@code doc-files} image, a properties file), and a rule such as {@code
     * NewlineAtEndOfFile} fails the build on them. Checkstyle 9 and later get the list in an
     * argument file beside the report (its command line reads {@code @}files), so a large module's
     * list stays off the command line; an older one gets the files themselves.
     */
    static List<String> checkstyleFiles(PluginConfig config, Path module, List<Path> roots, Path report) {
        List<String> files = new ArrayList<>();
        try {
            forEachChecked(config, module, roots, files::add);
            files.sort(null);
            if (majorOf(config.stringOpt("checkstyle-version").orElse("")) < 9) return files;
            StringBuilder lines = new StringBuilder();
            for (String f : files) {
                lines.append('"')
                        .append(f.replace("\\", "\\\\").replace("\"", "\\\""))
                        .append("\"\n");
            }
            Path list = report.resolveSibling("checkstyle-files.txt");
            Files.writeString(list, lines, StandardCharsets.UTF_8);
            return List.of("@" + list);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** The major release of a version such as {@code 10.12.4}; one with none (jk's default) reads as the newest. */
    static int majorOf(String version) {
        int dot = version.indexOf('.');
        String major = dot < 0 ? version : version.substring(0, dot);
        try {
            return major.isEmpty() ? Integer.MAX_VALUE : Integer.parseInt(major.trim());
        } catch (NumberFormatException e) {
            return Integer.MAX_VALUE;
        }
    }

    /**
     * The configured file {@code tool} cannot run without when the module does not hold it — the
     * path {@code jk import} writes for a rule set it could not carry — or null when it is there,
     * the tool needs none, the engine fetched it from a URL, or a jar on {@code classpath} holds it
     * as a resource.
     */
    static @Nullable String missingConfiguration(LintTool tool, Path module, PluginConfig config, List<Path> classpath)
            throws IOException {
        Optional<String> configured =
                switch (tool) {
                    case CHECKSTYLE -> config.stringOpt("checkstyle").filter(c -> !LintPlugin.isUrl(c));
                    case DETEKT -> config.stringOpt("detekt-config");
                    case PMD, SPOTBUGS -> Optional.empty();
                };
        if (configured.isEmpty() || Files.isRegularFile(module.resolve(configured.get()))) return null;
        if (tool == LintTool.CHECKSTYLE && onClasspath(configured.get(), classpath)) return null;
        return configured.get();
    }

    /** Whether a jar of {@code classpath} holds {@code resource} — a rule set a build ships in a jar. */
    static boolean onClasspath(String resource, List<Path> classpath) throws IOException {
        String name = resource.startsWith("/") ? resource.substring(1) : resource;
        for (Path jar : classpath) {
            if (!Files.isRegularFile(jar) || !jar.getFileName().toString().endsWith(".jar")) continue;
            try (ZipFile zip = new ZipFile(jar.toFile())) {
                if (zip.getEntry(name) != null) return true;
            }
        }
        return false;
    }

    /** The declared source roots that exist under the module, absolute. */
    static List<Path> existingRoots(Path module, List<String> roots) {
        List<Path> existing = new ArrayList<>();
        for (String root : roots) {
            Path dir = module.resolve(root).toAbsolutePath().normalize();
            if (Files.isDirectory(dir)) existing.add(dir);
        }
        return existing;
    }

    /** The fetched tool as a classpath: the jar itself, or every jar of a materialized closure dir. */
    /** The detector jars under {@code plugins} as SpotBugs's {@code -pluginList} spells them: a path list. */
    private static String pluginList(Path plugins) {
        try {
            return Classpaths.join(ToolJars.classpath(plugins));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }
}
