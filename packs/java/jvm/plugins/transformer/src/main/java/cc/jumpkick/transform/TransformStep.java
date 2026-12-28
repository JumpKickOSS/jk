// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.transform;

import cc.jumpkick.generate.Inputs;
import cc.jumpkick.generate.ToolDiagnostics;
import cc.jumpkick.generate.ToolFork;
import cc.jumpkick.generate.Variables;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.plugin.RuntimeEntry;
import cc.jumpkick.plugin.build.TaskExec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The transform step's body. The tool gets a folder of its own laid out as the module is: the
 * declared inputs at their own paths, and a copy of the classes where Maven's build has them ({@code
 * target/classes}, {@code target/test-classes}), which it changes in place. That copy is then the
 * step's output. The compiler's own classes are never written, and a file the tool reads that no
 * input names is not there: it fails, rather than run on what the step's key does not hold.
 */
final class TransformStep {

    static final String MAIN_CLASSES = "target/classes";
    static final String TEST_CLASSES = "target/test-classes";

    private TransformStep() {}

    static void run(TaskExec exec, TransformEntry entry) throws Exception {
        String where = TransformEntry.where(entry.name());
        Path work = exec.privateDir("work").toAbsolutePath().normalize();
        PathUtil.deleteRecursivelyOrThrow(work);
        Files.createDirectories(work);
        try {
            List<Path> inputs = layInputs(exec.moduleDir(), work, entry.inputs(), where);
            Path mainClasses = layClasses(exec.classesDir(), work.resolve(MAIN_CLASSES));
            Path classes = entry.tests() ? layClasses(exec.testClassesDir(), work.resolve(TEST_CLASSES)) : mainClasses;
            List<Path> modulePath = modulePath(exec, entry, mainClasses, classes);
            List<Path> tool = entry.tool() == null ? List.of() : ToolJars.classpath(exec.requireExtra(entry.name()));
            String main = main(entry, tool, where);
            exec.label(entry.name() + " (" + main + ")");
            List<Path> classpath = new ArrayList<>(tool);
            classpath.addAll(modulePath);
            new ToolFork(main, classpath)
                    .jvmArgs(expand(entry.jvmArgs(), entry, work, classes, modulePath, inputs))
                    .args(expand(entry.args(), entry, work, classes, modulePath, inputs))
                    .env(ToolFork.environment(exec, entry.env(), entry.secretEnv()))
                    .files(file -> inModule(file, work))
                    .failureAt(output -> thrownIn(exec.moduleDir(), output))
                    .run(exec, work);
            if (!Files.isDirectory(classes)) {
                throw new IllegalStateException(where + " " + main + " removed the classes directory it was given");
            }
            Path out = exec.outputDir(entry.out());
            PathUtil.deleteRecursivelyOrThrow(out);
            Files.move(classes, out);
        } finally {
            PathUtil.deleteRecursively(work);
        }
    }

    /** The class that runs: the entry's, else the tool jar's own. */
    private static String main(TransformEntry entry, List<Path> tool, String where) throws IOException {
        String main = entry.main();
        if (main != null) return main;
        String coordinate = entry.tool();
        if (coordinate == null) throw new IllegalStateException(where + " names nothing to run");
        return ToolFork.mainClass(tool, coordinate, where);
    }

    /** The declared inputs copied to their own paths below {@code work}; one that matches nothing is refused. */
    private static List<Path> layInputs(Path moduleDir, Path work, List<String> patterns, String where)
            throws IOException {
        Path module = moduleDir.toAbsolutePath().normalize();
        Set<Path> laid = new LinkedHashSet<>();
        for (String pattern : patterns) {
            List<Path> files = Inputs.expand(module, List.of(pattern));
            if (files.isEmpty()) {
                throw new IllegalStateException(where + " inputs \"" + pattern + "\" matches no file under " + module);
            }
            for (Path file : files) {
                Path to = work.resolve(module.relativize(file).toString());
                if (!laid.add(to)) continue;
                Files.createDirectories(to.getParent());
                PathUtil.copyFile(file, to);
            }
        }
        return List.copyOf(laid);
    }

    /** A copy of {@code classes} the tool may write to. */
    private static Path layClasses(Path classes, Path to) throws IOException {
        Files.createDirectories(to);
        PathUtil.copyTree(classes, to);
        PathUtil.forEachRegularFile(to, (file, attrs) -> {
            if (!Files.isWritable(file) && !file.toFile().setWritable(true)) {
                throw new IOException(file + " cannot be made writable");
            }
        });
        return to;
    }

    /** The module's class path the entry asks for, the classes it changes first; empty when it asks for none. */
    private static List<Path> modulePath(TaskExec exec, TransformEntry entry, Path mainClasses, Path classes) {
        List<Path> out = new ArrayList<>();
        switch (entry.classpath()) {
            case NONE -> {
                return out;
            }
            case COMPILE -> {
                out.add(classes);
                out.addAll(exec.compileClasspath());
            }
            case RUNTIME -> {
                out.add(classes);
                out.addAll(exec.runtimeClasspath());
            }
            case TEST -> {
                out.add(classes);
                out.add(mainClasses);
                for (RuntimeEntry e : exec.runtimeEntries()) {
                    Path jar = e.jar();
                    if (jar != null) out.add(jar);
                }
            }
        }
        return out;
    }

    private static List<String> expand(
            List<String> args,
            TransformEntry entry,
            Path work,
            Path classes,
            List<Path> modulePath,
            List<Path> inputs) {
        return Variables.expand(args, inputs, name -> switch (name) {
            case "classes" -> classes.toString();
            case "classpath" -> {
                if (entry.classpath() == TransformEntry.ModulePath.NONE) {
                    throw new IllegalArgumentException(TransformEntry.where(entry.name())
                            + " ${classpath} names the module's class path; set classpath = \""
                            + (entry.tests() ? "test" : "compile") + "\"");
                }
                yield Classpaths.join(modulePath);
            }
            case "in" -> {
                if (inputs.isEmpty()) {
                    throw new IllegalArgumentException(TransformEntry.where(entry.name())
                            + " ${in} names the first input, and the step declares none");
                }
                yield inputs.getFirst().toString();
            }
            case Variables.INPUTS -> Classpaths.join(inputs);
            case "module.dir" -> work.toString();
            default -> null;
        });
    }

    /** A file the tool names in its folder, as the module's own file it is a copy of. */
    private static String inModule(String file, Path work) {
        Path path = Path.of(file);
        return path.isAbsolute() && path.normalize().startsWith(work)
                ? work.relativize(path.normalize()).toString().replace('\\', '/')
                : file;
    }

    /** One frame of a stack trace: the class that threw and the file and line it threw at. */
    private static final Pattern FRAME =
            Pattern.compile("^\\s*at (?:\\S+/)?((?:[\\w$]+\\.)*)[\\w$]+\\.[\\w$<>]+\\(([\\w$]+\\.\\w+):(\\d+)\\)$");

    /** Where a module's own main and test classes are written, by layout and language. */
    private static final List<String> SOURCE_ROOTS = List.of(
            "src/main/java",
            "src/main/kotlin",
            "src/main/groovy",
            "src/main/scala",
            "src/test/java",
            "src/test/kotlin",
            "src/test/groovy",
            "src/test/scala",
            "src",
            "test");

    /** The line of the module's own source a tool of the module threw at, or null when none is in its trace. */
    static ToolDiagnostics.@Nullable Located thrownIn(Path moduleDir, List<String> output) {
        for (String line : output) {
            Matcher frame = FRAME.matcher(line);
            if (!frame.matches()) continue;
            String source = frame.group(1).replace('.', '/') + frame.group(2);
            for (String root : SOURCE_ROOTS) {
                if (!Files.isRegularFile(moduleDir.resolve(root).resolve(source))) continue;
                String cause = ToolFork.failureCause(output);
                return new ToolDiagnostics.Located(
                        root + "/" + source,
                        Integer.parseInt(frame.group(3)),
                        0,
                        "error",
                        cause == null ? line.strip() : cause);
            }
        }
        return null;
    }
}
