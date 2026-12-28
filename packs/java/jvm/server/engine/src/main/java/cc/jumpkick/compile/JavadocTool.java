// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.JavaArgs;
import cc.jumpkick.host.JavacLevel;
import cc.jumpkick.host.ModuleDescriptors;
import cc.jumpkick.host.ModulePath;
import cc.jumpkick.host.Processes;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.model.JavadocMode;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Forks the JDK's {@code javadoc} launcher over a module's Java sources. Options travel in an
 * {@code @argfile}; output is parsed into located {@code file:line: warning|error: message} lines,
 * deduplicated because javadoc repeats a comment's problems once per index pass.
 */
public final class JavadocTool {

    private static final Pattern LOCATED = Pattern.compile("^(.+?\\.java):(\\d+): (warning|error): (.*)$");
    private static final long TIMEOUT_MINUTES = 30;

    private JavadocTool() {}

    /**
     * Exit status, located warnings and errors in first-seen order, the whole output, and the
     * tool's process id.
     */
    public record Result(int exit, List<String> warnings, List<String> errors, String output, long pid) {
        public boolean success() {
            return exit == 0;
        }
    }

    /**
     * The options a run keys on: lenient turns doclint off, strict keeps javadoc's own checks. No
     * timestamps and no status chatter, so the output tree — and the jar — is a pure function of
     * the inputs. The module graph is the compile's: its {@code --add-modules}, {@code
     * --add-exports} and {@code --add-reads} ride along, and an export of a system module — which
     * javadoc refuses beside {@code --release} as javac does — sets the level with {@code -source}
     * instead, the half of {@link JavacLevel}'s pair javadoc knows.
     */
    public static List<String> options(JavadocMode mode, int release, List<String> javacArgs) {
        List<String> opts = new ArrayList<>(List.of("-quiet", "-notimestamp", "-encoding", "UTF-8"));
        if (mode != JavadocMode.STRICT) opts.add("-Xdoclint:none");
        if (release > 0) {
            boolean source = JavacLevel.exportsSystemModule(javacArgs) || JavacLevel.setsLevel(javacArgs);
            opts.add(source ? "-source" : "--release");
            opts.add(Integer.toString(release));
        }
        opts.addAll(JavacLevel.moduleGraphOptions(javacArgs));
        return List.copyOf(opts);
    }

    /** {@code bin/javadoc} of the project JDK, or of jk's own runtime when that home ships none (a JRE). */
    public static Path executable(Path javaHome) {
        Path tool = JdkFingerprint.tool(javaHome, "javadoc");
        return Files.isRegularFile(tool) ? tool : JdkFingerprint.tool(JavaHomes.runningJavaHome(), "javadoc");
    }

    /** Document {@code sources} into {@code outDir}, which must exist and be empty. */
    public static Result run(
            Path javaHome, Path outDir, List<Path> sources, List<Path> classpath, List<String> options, Path workdir)
            throws IOException, InterruptedException {
        Path argfile = Files.createTempFile(outDir.getParent(), "javadoc-", ".args");
        try {
            String tool = executable(javaHome).toString();
            List<String> command = new ArrayList<>(List.of(tool));
            command.addAll(JavaArgs.write(argfile, tool, arguments(outDir, sources, classpath, options)));
            ProcessBuilder pb = JavaHomes.underJdk(new ProcessBuilder(command), javaHome)
                    .directory(workdir.toFile())
                    .redirectErrorStream(true);
            Process proc = ChildEnv.start(pb);
            Processes.Captured c = Processes.capture(pb, proc, Duration.ofMinutes(TIMEOUT_MINUTES));
            if (c.timedOut()) throw new IOException("javadoc timed out after " + TIMEOUT_MINUTES + " minutes");
            return parse(c.exit(), c.output(), proc.pid());
        } finally {
            Files.deleteIfExists(argfile);
        }
    }

    /** Split {@code output} into deduplicated located warnings and errors. */
    static Result parse(int exit, String output, long pid) {
        Set<String> warnings = new LinkedHashSet<>();
        Set<String> errors = new LinkedHashSet<>();
        for (String line : output.split("\\R")) {
            Matcher m = LOCATED.matcher(line);
            if (!m.matches()) continue;
            if ("error".equals(m.group(3))) errors.add(line);
            else warnings.add(line);
        }
        return new Result(exit, List.copyOf(warnings), List.copyOf(errors), output, pid);
    }

    static List<String> arguments(Path outDir, List<Path> sources, List<Path> classpath, List<String> options) {
        List<String> lines = new ArrayList<>();
        lines.add("-d");
        lines.add(outDir.toAbsolutePath().toString());
        lines.addAll(options);
        if (!classpath.isEmpty()) {
            List<Path> absolute = new ArrayList<>();
            for (Path p : classpath) absolute.add(p.toAbsolutePath());
            String joined = Classpaths.join(absolute);
            lines.add("-classpath");
            lines.add(joined);
            // A module's descriptor reads its requires from the module path, as the compile's does:
            // the entries its requires reach ride there too, chosen as the compile chooses them.
            // Here and not in options(), which the cache keys on and which must not carry this
            // machine's paths.
            if (declaresModule(sources)) {
                List<Path> modulePath = new ArrayList<>();
                for (Path p : ModulePath.forCompile(sources, List.of(), classpath)) modulePath.add(p.toAbsolutePath());
                if (!modulePath.isEmpty()) {
                    lines.add("--module-path");
                    lines.add(Classpaths.join(modulePath));
                }
                lines.addAll(patchOwnClasses(sources, classpath));
            } else {
                // As javac, javadoc reads a source a dependency's jar carries in place of its class
                // unless it has a source path; in a module it takes none it is not to document from.
                lines.add("-sourcepath");
                lines.add("");
            }
        }
        for (Path src : sources) lines.add(src.toAbsolutePath().toString());
        return lines;
    }

    /**
     * javadoc builds the module it documents from source, and a named module does not read the
     * classpath's copy of its own classes, so the types an annotation processor generated into them
     * are not found. Patching the module with its compiled classes resolves them without
     * documenting them, as javac's own output already holds them.
     */
    private static List<String> patchOwnClasses(List<Path> sources, List<Path> classpath) {
        for (Path source : sources) {
            Path name = source.getFileName();
            if (name == null || !name.toString().equals("module-info.java")) continue;
            ModulePath.Declared declared = ModulePath.declared(source);
            if (declared == null) return List.of();
            for (Path entry : classpath) {
                var d = ModuleDescriptors.of(entry);
                if (d.isPresent() && d.get().name().equals(declared.name())) {
                    return List.of("--patch-module", declared.name() + "=" + entry.toAbsolutePath());
                }
            }
            return List.of();
        }
        return List.of();
    }

    private static boolean declaresModule(List<Path> sources) {
        for (Path source : sources) {
            Path name = source.getFileName();
            if (name != null && name.toString().equals("module-info.java")) return true;
        }
        return false;
    }
}
