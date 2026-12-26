// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a type move is analysed against: each compile's last classpath, whatever is still on disk. */
class CompileClasspathsTest {

    private static final String MAIN = "app:java:compile";
    private static final String TEST = "app:java:compile-test";

    @TempDir
    Path root;

    private Path app;
    private Path lib1;
    private Path lib2;
    private Path junit;

    @BeforeEach
    void layDown() throws Exception {
        app = Files.createDirectories(root.resolve("app"));
        lib1 = Files.writeString(root.resolve("lib-1.jar"), "1");
        lib2 = Files.writeString(root.resolve("lib-2.jar"), "2");
        junit = Files.writeString(root.resolve("junit.jar"), "j");
    }

    private void compiled(String action, Path... libraries) {
        CompileClasspaths.record(app, action, CompileClasspaths.begin(), List.of(libraries));
    }

    @Test
    void aLaterCompileReplacesWhatTheSameCompileRead() {
        compiled(MAIN, lib1);
        compiled(TEST, lib1, junit);
        assertThat(CompileClasspaths.under(root)).containsExactly(lib1, junit);
        compiled(MAIN, lib2);
        compiled(TEST, lib2, junit);
        assertThat(CompileClasspaths.under(root)).as("lib-1 is still on disk").containsExactly(lib2, junit);
        compiled(MAIN);
        assertThat(CompileClasspaths.under(root)).as("the tests' are their own").containsExactly(lib2, junit);
        compiled(TEST);
        assertThat(CompileClasspaths.under(root)).isEmpty();
    }

    @Test
    void anOlderCompileThatEndsLaterChangesNothing() {
        long older = CompileClasspaths.begin();
        compiled(MAIN, lib2);
        CompileClasspaths.record(app, MAIN, older, List.of(lib1));
        assertThat(CompileClasspaths.under(root)).containsExactly(lib2);
    }

    @Test
    void aMemberOrAWorkspaceThatIsGoneIsForgotten() throws Exception {
        Path other = Files.createDirectories(root.resolve("other"));
        compiled(MAIN, lib1);
        CompileClasspaths.record(other, "other:java:compile", CompileClasspaths.begin(), List.of(lib2));
        CompileClasspaths.forget(app);
        assertThat(CompileClasspaths.under(root)).containsExactly(lib2);
        CompileClasspaths.forgetUnder(root);
        assertThat(CompileClasspaths.under(root)).isEmpty();
    }
}
