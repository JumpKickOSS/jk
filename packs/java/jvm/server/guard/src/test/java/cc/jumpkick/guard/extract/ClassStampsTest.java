// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.run.StepScope;
import cc.jumpkick.run.TaskContext;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.lang.reflect.Proxy;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A classes tree's stamps: one walk per request until a step ends, and never one a step has outdated. */
class ClassStampsTest {

    private static final String SAMPLE = "p/Sample.class";

    @TempDir
    Path classes;

    @BeforeEach
    void aClassesTree() throws Exception {
        Files.createDirectories(classes.resolve("p"));
        rewrite("one");
        Files.writeString(classes.resolve("p/notes.txt"), "not a class");
    }

    private void rewrite(String content) {
        try {
            Files.writeString(classes.resolve(SAMPLE), content);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    @Test
    void a_tree_is_walked_once_per_request_until_a_step_ends() throws Exception {
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger).run(() -> {
            try {
                Map<String, String> first = ClassStamps.of(classes);
                assertThat(first).containsOnlyKeys(SAMPLE);
                assertThat(ClassStamps.of(classes)).as("the walk is remembered").isSameAs(first);

                // A step rewrites the class while it runs; the next ask after it ends sees the change.
                StepScope.run(step(), () -> rewrite("another length"));

                Map<String, String> after = ClassStamps.of(classes);
                assertThat(after.get(SAMPLE)).isNotEqualTo(first.get(SAMPLE));
                assertThat(ClassStamps.of(classes)).isSameAs(after);
            } finally {
                RequestScope.release(ledger);
            }
        });
    }

    @Test
    void off_a_request_every_ask_walks() throws Exception {
        Map<String, String> first = ClassStamps.of(classes);
        rewrite("another length");

        assertThat(ClassStamps.of(classes).get(SAMPLE)).isNotEqualTo(first.get(SAMPLE));
    }

    /** A step that does nothing; only its scope's close matters here. */
    private static TaskContext step() {
        return (TaskContext) Proxy.newProxyInstance(
                TaskContext.class.getClassLoader(),
                new Class<?>[] {TaskContext.class},
                (proxy, method, args) -> switch (method.getName()) {
                    case "hashCode" -> System.identityHashCode(proxy);
                    case "equals" -> proxy == args[0];
                    case "toString" -> "step";
                    case "cancelled" -> false;
                    default -> null;
                });
    }
}
