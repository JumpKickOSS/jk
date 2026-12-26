// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The workspace lane reads the classes this run compiled, from the indexes it was given. */
class WorkspaceFactsTest {

    private static final String SELF = WorkspaceFactsTest.class.getName().replace('.', '/');

    private static void copy(Path classes, Class<?> type) throws IOException {
        String resource = type.getName().replace('.', '/') + ".class";
        Path target = classes.resolve(resource);
        Files.createDirectories(target.getParent());
        try (InputStream in = type.getClassLoader().getResourceAsStream(resource)) {
            Files.copy(in, target);
        }
    }

    /** What an earlier build, or another tool, left under the module is not what this run compiled. */
    @Test
    void a_classes_tree_left_in_the_module_is_not_read(@TempDir Path root) throws Exception {
        Path app = Files.createDirectories(root.resolve("app"));
        copy(app.resolve("target/classes"), ModuleIndexes.class);
        Path compiled = root.resolve("target/app/classes");
        copy(compiled, WorkspaceFactsTest.class);
        FactsIndexing.Ensured main = FactsIndexing.ensure(compiled, root.resolve("state/app.idx"));

        WorkspaceFacts facts = new WorkspaceFacts(Map.of(app, new WorkspaceFacts.Compiled(main, List.of())));

        assertThat(facts.merged(List.of(app)).classes()).containsOnlyKeys(SELF);
        assertThat(facts.classModuleDirs(List.of(app))).containsOnlyKeys(SELF);
        assertThat(facts.packageModuleDirs(List.of(app))).containsOnlyKeys(WorkspaceFactsTest.class.getPackageName());
        assertThat(facts.lookup(List.of(app), SELF)).isPresent();
        assertThat(facts.lookup(List.of(app), ModuleIndexes.class.getName().replace('.', '/')))
                .isEmpty();
        assertThat(app.resolve("target/incremental"))
                .as("nothing is written beside them")
                .doesNotExist();
    }

    /** Each module's lane asks for the map over every class of the workspace: it is made once a run. */
    @Test
    void what_the_lanes_derive_alike_is_computed_once(@TempDir Path root) {
        WorkspaceFacts facts = new WorkspaceFacts(Map.of());
        AtomicInteger computed = new AtomicInteger();
        for (int lane = 0; lane < 3; lane++) {
            assertThat(facts.<String, Integer>derived("map", k -> computed.incrementAndGet()))
                    .isEqualTo(1);
        }
        assertThat(facts.<String, Integer>derived("another", k -> computed.incrementAndGet()))
                .isEqualTo(2);
    }

    @Test
    void a_module_this_run_did_not_compile_contributes_nothing(@TempDir Path root) throws Exception {
        Path web = root.resolve("web");
        copy(web.resolve("target/classes"), WorkspaceFactsTest.class);
        assertThat(WorkspaceFacts.NONE.merged(List.of(web)).classes()).isEmpty();
    }

    /** An index another run replaced is not the one this run made: reading it would judge other classes. */
    @Test
    void an_index_replaced_since_is_refused(@TempDir Path root) throws Exception {
        Path index = root.resolve("app.idx");
        Path mine = root.resolve("mine");
        copy(mine, WorkspaceFactsTest.class);
        FactsIndexing.Ensured main = FactsIndexing.ensure(mine, index);
        assertThat(FactsIndexing.load(main).classes()).containsOnlyKeys(SELF);
        Path other = root.resolve("other");
        copy(other, ModuleIndexes.class);
        FactsIndexing.ensure(other, index);

        assertThatThrownBy(() -> FactsIndexing.load(main)).isInstanceOf(IOException.class);
    }
}
