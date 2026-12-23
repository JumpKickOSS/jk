// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Settled;
import cc.jumpkick.run.TaskNames;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ActionKeyTest {

    @AfterEach
    void realClock() {
        Settled.aheadForTests(null);
    }

    /** The incremental compiler state, whose analysis holds absolute paths, stays per checkout. */
    @Test
    void the_state_dir_names_the_checkout_and_the_task_pointer_does_not(@TempDir Path tempDir) throws IOException {
        Path a = module(tempDir.resolve("checkout-a/app"));
        Path b = module(tempDir.resolve("checkout-b/app"));
        Path root = tempDir.resolve("incremental-java");
        assertThat(ActionKey.stateDir(root, TaskNames.COMPILE_MAIN, a.resolve("target/classes")))
                .isNotEqualTo(ActionKey.stateDir(root, TaskNames.COMPILE_MAIN, b.resolve("target/classes")));
        assertThat(ActionKey.stateDir(root, TaskNames.COMPILE_MAIN, a.resolve("target/classes")))
                .isEqualTo(ActionKey.stateDir(root, TaskNames.COMPILE_MAIN, a.resolve("target/classes")));
        assertThat(ActionKey.checkoutTag(a.resolve("target/classes")))
                .isNotEqualTo(ActionKey.taskTag(a.resolve("target/classes")));
    }

    /** A project with a lock: every checkout of it carries the same {@code project-id}. */
    private static Path module(Path root) throws IOException {
        Files.createDirectories(root.resolve("src/main/java"));
        Files.writeString(root.resolve("jk.toml"), "name = \"app\"\n");
        Files.writeString(
                root.resolve("jk-lock.toml"), "version = 1\nproject-id = \"0123456789abcdef0123456789abcdef\"\n");
        Files.writeString(root.resolve("src/main/java/Hello.java"), "class Hello {}");
        return root;
    }

    /**
     * The tag tells modules and projects apart without naming a location: two members of one
     * workspace differ by their workspace-relative output path, two projects by their id, and a
     * directory under no project falls back to the checkout tag.
     */
    @Test
    void qualified_task_id_differs_per_module_and_project_and_is_stable(@TempDir Path tempDir) throws IOException {
        Path ws = tempDir.resolve("ws");
        Files.createDirectories(ws.resolve("lib"));
        Files.createDirectories(ws.resolve("app"));
        Files.writeString(ws.resolve("jk.toml"), "name = \"ws\"\n[workspace]\nmembers = [\"lib\", \"app\"]\n");
        Files.writeString(
                ws.resolve("jk-lock.toml"), "version = 1\nproject-id = \"0123456789abcdef0123456789abcdef\"\n");
        Files.writeString(ws.resolve("lib/jk.toml"), "name = \"lib\"\n");
        Files.writeString(ws.resolve("app/jk.toml"), "name = \"app\"\n");
        Path lib = ws.resolve("target/lib/classes/main");
        Path app = ws.resolve("target/app/classes/main");

        String ql = ActionKey.qualifiedTaskId("compile-main", lib);
        assertThat(ql).startsWith("compile-main@");
        assertThat(ql).isNotEqualTo(ActionKey.qualifiedTaskId("compile-main", app));
        assertThat(ql).isEqualTo(ActionKey.qualifiedTaskId("compile-main", lib));
        assertThat(ql).isNotEqualTo(ActionKey.qualifiedTaskId("compile-test", lib));
        // The module dir itself (a guard lane's tag) resolves to the same workspace root.
        assertThat(ActionKey.qualifiedTaskId("guard", ws.resolve("lib")))
                .isNotEqualTo(ActionKey.qualifiedTaskId("guard", ws.resolve("app")));

        Path other = module(tempDir.resolve("other"));
        Files.writeString(
                other.resolve("jk-lock.toml"), "version = 1\nproject-id = \"fedcba9876543210fedcba9876543210\"\n");
        assertThat(ActionKey.qualifiedTaskId("compile-main", other.resolve("target/classes/main")))
                .as("another project's identical relative output is another pointer")
                .isNotEqualTo(ActionKey.qualifiedTaskId("compile-main", tempDir.resolve("ws/target/classes/main")));

        Path bare = tempDir.resolve("nowhere/target/classes/main");
        assertThat(ActionKey.taskTag(bare)).isEqualTo(ActionKey.checkoutTag(bare));
    }
}
