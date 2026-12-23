// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * The JVM arguments a member's plugin steps hand every test JVM ({@code contributesTestJvmArgs}:
 * Quarkus's test model writes {@code -Dquarkus-internal-test.serialized-app-model.path=…}): the
 * lines of each file an input of role {@link Plugins#ROLE_TEST_JVM_ARGS} names, below the step
 * output that input resolved to, in the order the plan gave them. They come after the module's
 * own {@code [java.test] jvm-args}, as jk's engine adds them. A file the plan names and the step did
 * not write fails the run: a test JVM without its model would bootstrap a different application.
 */
final class StepJvmArgs {

    private StepJvmArgs() {}

    /**
     * The spec's {@code jvmArgs} (the plan's), then what the member's plugin steps hand every test
     * JVM, then the module path its carried plugins ask for on the classpath {@code cp} ({@link
     * JvmModules#testArgs}).
     */
    static List<String> after(Map<String, Object> spec, PackWorkerMain.Exec x, Collection<String> cp) {
        List<String> out = after(J.strs(spec, "jvmArgs"), x);
        out.addAll(JvmModules.testArgs(spec, cp));
        return out;
    }

    /**
     * A test JVM's classpath after its tests' classes: what jkd hands as the classpath, then the
     * jars the member's plugins provide ({@link PluginProvided}), then each jar a plugin step lists
     * for every test JVM ({@code contributesTestClasspath}, one path per line of a file an input of
     * role {@link Plugins#ROLE_TEST_CLASSPATH} names: the bundled IntelliJ plugins the named ones
     * need), once each, in that order. A file the plan names and the step did not write fails.
     */
    static List<String> classpath(PackWorkerMain.Exec x, Map<String, Object> spec) {
        Set<String> out = new LinkedHashSet<>();
        for (Path p : x.inputs("classpath")) out.add(p.toString());
        for (Path p : PluginProvided.paths(spec)) out.add(p.toString());
        out.addAll(lines(x, Plugins.ROLE_TEST_CLASSPATH, "classpath"));
        return new ArrayList<>(out);
    }

    /** The non-blank lines of each file the inputs of {@code role} name below their step outputs, in order. */
    private static List<String> lines(PackWorkerMain.Exec x, String role, String what) {
        List<String> out = new ArrayList<>();
        for (Map.Entry<String, Path> e : x.named(role).entrySet()) {
            Path file = e.getValue().resolve(e.getKey());
            try {
                for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                    if (!line.isBlank()) out.add(line.strip());
                }
            } catch (IOException ex) {
                throw new UncheckedIOException("a plugin step's test JVM " + what + " is missing at " + file, ex);
            }
        }
        return out;
    }

    /** {@code jvmArgs} (the plan's), then what the member's plugin steps hand every test JVM. */
    static List<String> after(List<String> jvmArgs, PackWorkerMain.Exec x) {
        List<String> out = new ArrayList<>(jvmArgs);
        out.addAll(lines(x, Plugins.ROLE_TEST_JVM_ARGS, "arguments"));
        return out;
    }

    /**
     * The plan's side: each of {@code files} (below one of {@code step}'s outputs) as an input of
     * {@code role} of the test JVMs, named by its path below that output.
     */
    static void planned(TaskDecl step, String stepId, List<String> files, String role, List<Object> ins) {
        for (String rel : files) {
            String root = Plugins.outputOf(step, rel);
            if (root == null) continue; // unsupported() refused it
            ins.add(J.obj(
                    "role",
                    role,
                    "name",
                    Path.of(root).relativize(Path.of(rel)).toString().replace('\\', '/'),
                    "action",
                    stepId,
                    "output",
                    Plugins.outputName(root)));
        }
    }
}
