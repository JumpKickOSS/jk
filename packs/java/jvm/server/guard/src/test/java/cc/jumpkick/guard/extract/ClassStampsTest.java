// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A classes tree's stamps: one walk per request. */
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
    void a_tree_is_walked_once_per_request() throws Exception {
        IoLedger ledger = new IoLedger();
        Request.of(1, ledger).run(() -> {
            try {
                Map<String, String> first = ClassStamps.of(classes);
                assertThat(first).containsOnlyKeys(SAMPLE);
                assertThat(ClassStamps.of(classes)).as("the walk is remembered").isSameAs(first);
            } finally {
                RequestScope.release(ledger);
            }
        });
        rewrite("another length");
        Request.of(2, new IoLedger())
                .run(() -> assertThat(ClassStamps.of(classes)).isEqualTo(ClassStamps.of(classes)));
    }

    @Test
    void off_a_request_every_ask_walks() throws Exception {
        Map<String, String> first = ClassStamps.of(classes);
        rewrite("another length");

        assertThat(ClassStamps.of(classes).get(SAMPLE)).isNotEqualTo(first.get(SAMPLE));
    }
}
