// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.TaskDecl;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Which action's classes each reader of a member with transforms gets, and which transforms a plan holds. */
class ClassesTransformTest {

    @TempDir
    Path dir;

    private Members.Member app;

    private static final TaskDecl ADDS = step("adds", false, true);
    private static final TaskDecl THEN = step("then", false, true);
    private static final TaskDecl TESTS = step("tests", true, false);

    @BeforeEach
    void member() throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "name = \"app\"\n[java]\nversion = 25\ngroup = \"g\"\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "app", "dir", dir.toString(), "version", "1.0"));
        app = members.require("app", dir);
    }

    @Test
    void withoutATransformEveryReaderReadsTheCompiles() {
        assertThat(ClassesTransform.View.of(app))
                .isEqualTo(new ClassesTransform.View("app:java:compile", "app:java:compile", "app:java:compile-test"));
    }

    @Test
    void transformsChainInTheirOrderAndTheLastIsRead() {
        var chain = chain(true, ADDS, THEN, TESTS);
        assertThat(chain.before(ADDS, false)).isEqualTo("app:java:compile");
        assertThat(chain.before(THEN, false)).isEqualTo("app:java:plugin:adds");
        assertThat(chain.before(TESTS, true)).isEqualTo("app:java:compile-test");
        assertThat(chain.before(TESTS, false)).isEqualTo("app:java:plugin:then");
        assertThat(chain.view())
                .isEqualTo(new ClassesTransform.View(
                        "app:java:plugin:then", "app:java:plugin:then", "app:java:plugin:tests"));
    }

    /** Hibernate's enhancer runs where the jar is, and no compile reads it; jk compile runs what a compile reads. */
    @Test
    void aCompileReadsOnlyATransformThatChangesTheApi() {
        TaskDecl enhance = PluginsTest.ENHANCE;
        assertThat(chain(true, ADDS, enhance).view())
                .isEqualTo(new ClassesTransform.View(
                        "app:java:plugin:adds", "app:java:plugin:hibernate-enhance", "app:java:compile-test"));
        assertThat(chain(false, ADDS, enhance).planned(ADDS)).isTrue();
        assertThat(chain(false, ADDS, enhance).planned(enhance)).isFalse();
        assertThat(chain(false, ADDS, enhance).view().classes()).isEqualTo("app:java:plugin:adds");
        assertThat(chain(false, enhance).view().classes()).isEqualTo("app:java:compile");
        // What a step a compile reads is made from is planned with it.
        assertThat(chain(false, enhance, ADDS).planned(enhance)).isTrue();
        assertThat(chain(false, enhance, ADDS).before(ADDS, false)).isEqualTo("app:java:plugin:hibernate-enhance");
    }

    @Test
    void aTransformOfTheTestsIsRunAndOneThatClaimsAnApiIsNot() {
        assertThat(ClassesTransform.unsupported(TESTS)).isNull();
        assertThat(ClassesTransform.tests(TESTS)).isTrue();
        assertThat(ClassesTransform.tests(ADDS)).isFalse();
        assertThat(ClassesTransform.unsupported(step("t", true, true))).contains("nothing compiles against");
    }

    private ClassesTransform.Chain chain(boolean jar, TaskDecl... steps) {
        return new ClassesTransform.Chain(app, List.of(steps), jar);
    }

    private static TaskDecl step(String name, boolean tests, boolean changesApi) {
        String out = tests ? "test-classes" : "classes";
        return new TaskDecl(
                name,
                List.of(),
                tests ? List.of("classes", "test-classes", "config") : List.of("classes", "config"),
                List.of(out),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                out,
                changesApi,
                "compile",
                false,
                null);
    }
}
