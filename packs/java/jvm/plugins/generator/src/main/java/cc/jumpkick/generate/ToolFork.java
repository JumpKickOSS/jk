// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import cc.jumpkick.plugin.build.TaskExec;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Function;
import java.util.function.UnaryOperator;
import java.util.jar.JarFile;
import java.util.jar.Manifest;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * One run of a command-line tool a table of the manifest names: {@code java <jvm args> -cp
 * <classpath> <main> <args>} on the build's JDK. Every located line it prints is a diagnostic of the
 * step, and a non-zero exit fails the step with the reason and the end of what it printed.
 */
public final class ToolFork {

    /** How many trailing output lines a failure message carries. */
    private static final int TAIL = 40;

    private final String main;
    private final List<Path> classpath;
    private List<String> jvmArgs = List.of();
    private List<String> args = List.of();
    private Map<String, String> env = Map.of();
    private UnaryOperator<String> file = UnaryOperator.identity();
    private Function<List<String>, ToolDiagnostics.@Nullable Located> failureAt = output -> null;

    public ToolFork(String main, List<Path> classpath) {
        this.main = main;
        this.classpath = List.copyOf(classpath);
    }

    public ToolFork jvmArgs(List<String> jvmArgs) {
        this.jvmArgs = jvmArgs;
        return this;
    }

    public ToolFork args(List<String> args) {
        this.args = args;
        return this;
    }

    public ToolFork env(Map<String, String> env) {
        this.env = env;
        return this;
    }

    /** The file of the module a file the tool names stands for, when the tool was given copies. */
    public ToolFork files(UnaryOperator<String> file) {
        this.file = file;
        return this;
    }

    /** Where a failed run failed, asked of its output when no line of it is located. */
    public ToolFork failureAt(Function<List<String>, ToolDiagnostics.@Nullable Located> failureAt) {
        this.failureAt = failureAt;
        return this;
    }

    /** Runs the tool in {@code cwd}. */
    public void run(TaskExec exec, Path cwd) throws Exception {
        List<String> output = new ArrayList<>();
        int exit = exec.java().args(jvmArgs).classpath(classpath).mainClass(main).args(args).env(env).cwd(cwd).stream(
                output::add);
        boolean located = false;
        for (String line : output) {
            ToolDiagnostics.Located d = ToolDiagnostics.parse(line).orElse(null);
            if (d == null) continue;
            located = true;
            exec.diagnostic(
                    d.severity() != null ? d.severity() : exit == 0 ? "warning" : "error",
                    file.apply(d.file()),
                    d.line(),
                    d.col(),
                    d.message());
        }
        if (exit == 0) return;
        ToolDiagnostics.Located at = located ? null : failureAt.apply(output);
        if (at != null) exec.diagnostic("error", at.file(), at.line(), at.col(), at.message());
        List<String> tail = output.subList(Math.max(0, output.size() - TAIL), output.size());
        String cause = failureCause(output);
        throw new IllegalStateException(main + " failed (exit " + exit + ")" + (cause == null ? "" : ": " + cause)
                + (tail.isEmpty() ? "" : "\n" + String.join("\n", tail)));
    }

    /** {@code env}, and each variable of {@code secretEnv} (to a secret key of the plugin) the module sets. */
    public static Map<String, String> environment(
            TaskExec exec, Map<String, String> env, Map<String, String> secretEnv) {
        Map<String, String> out = new LinkedHashMap<>(env);
        for (Map.Entry<String, String> variable : secretEnv.entrySet()) {
            exec.secret(variable.getValue()).ifPresent(value -> out.put(variable.getKey(), value));
        }
        return out;
    }

    private static final Pattern UNCAUGHT = Pattern.compile("^Exception in thread \"[^\"]*\" (.+)$");
    private static final Pattern LOGGED_ERROR =
            Pattern.compile("^(?:\\[[^\\]]*\\]\\s*)?(?:ERROR|FATAL|SEVERE)\\b\\s*(.+)$");

    /**
     * The line that says why the tool failed, for the head of the failure message, which is what a
     * terminal shows when it shows one line: the uncaught exception (its last {@code Caused by:}
     * when there is one), else the last error-level log line; null when the output has neither.
     */
    public static @Nullable String failureCause(List<String> output) {
        String uncaught = null;
        String causedBy = null;
        String logged = null;
        for (String raw : output) {
            String line = raw.strip();
            Matcher m = UNCAUGHT.matcher(line);
            if (m.matches()) {
                uncaught = m.group(1);
                causedBy = null;
            } else if (line.startsWith("Caused by: ") && uncaught != null) {
                causedBy = line.substring("Caused by: ".length());
            } else {
                Matcher e = LOGGED_ERROR.matcher(line);
                if (e.matches()) logged = e.group(1);
            }
        }
        if (causedBy != null) return causedBy;
        if (uncaught != null) return uncaught;
        return logged;
    }

    /**
     * The {@code Main-Class} of the tool's own jar (the one named after {@code coordinate}'s
     * artifact) for the table {@code where} that names no {@code main}.
     */
    public static String mainClass(List<Path> classpath, String coordinate, String where) throws IOException {
        String[] parts = coordinate.split(":");
        String artifact = parts.length >= 2 ? parts[1] : coordinate;
        Path own = classpath.size() == 1
                ? classpath.getFirst()
                : classpath.stream()
                        .filter(jar -> jar.getFileName().toString().startsWith(artifact + "-"))
                        .findFirst()
                        .orElseThrow(() -> new IllegalStateException(where + " no " + artifact
                                + "-*.jar among the jars of " + coordinate + "; set main = \"<class>\""));
        @Nullable String main;
        try (JarFile jar = new JarFile(own.toFile())) {
            Manifest manifest = jar.getManifest();
            main = manifest == null ? null : manifest.getMainAttributes().getValue("Main-Class");
        }
        if (main == null || main.isBlank()) {
            throw new IllegalStateException(
                    where + " " + own.getFileName() + " declares no Main-Class; set main = \"<class>\"");
        }
        return main;
    }
}
