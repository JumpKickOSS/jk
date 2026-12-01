// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;

/**
 * The JVM arguments a member's plugin steps hand every test JVM ({@code contributesTestJvmArgs}:
 * Quarkus's test model writes {@code -Dquarkus-internal-test.serialized-app-model.path=…}): the
 * lines of each file an input of role {@link Plugins#ROLE_TEST_JVM_ARGS} names, below the step
 * output that input resolved to, in the order the plan gave them. They come after the module's
 * own {@code [test] jvm-args}, as jk's engine adds them. A file the plan names and the step did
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

    /** {@code jvmArgs} (the plan's), then what the member's plugin steps hand every test JVM. */
    static List<String> after(List<String> jvmArgs, PackWorkerMain.Exec x) {
        List<String> out = new ArrayList<>(jvmArgs);
        for (Map.Entry<String, Path> e : x.named(Plugins.ROLE_TEST_JVM_ARGS).entrySet()) {
            Path file = e.getValue().resolve(e.getKey());
            try {
                for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                    if (!line.isBlank()) out.add(line.strip());
                }
            } catch (IOException ex) {
                throw new UncheckedIOException("a plugin step's test JVM arguments are missing at " + file, ex);
            }
        }
        return out;
    }
}
