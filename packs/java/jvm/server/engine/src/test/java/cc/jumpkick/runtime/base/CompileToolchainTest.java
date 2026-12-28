// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import java.util.List;
import org.junit.jupiter.api.Test;

class CompileToolchainTest {

    /** The compiler goes with the runtime the member's own class path has, not one a processor brings. */
    @Test
    void the_compiler_follows_the_class_paths_runtime() {
        List<Lockfile.Artifact> rows = List.of(
                row("org.apache.groovy:groovy:jar:", "5.0.7", Scope.PROCESSOR),
                row("org.apache.groovy:groovy:jar:", "5.0.3", Scope.TEST),
                row("org.scala-lang:scala3-library_3:jar:", "3.8.1", Scope.PROCESSOR),
                row("org.scala-lang:scala3-library_3:jar:", "3.7.4", Scope.MAIN));
        JkBuild project = JkBuild.of(new Project("com.example", "demo", "1.0", 25));

        for (List<Lockfile.Artifact> order : List.of(rows, rows.reversed())) {
            Lockfile lock = new Lockfile(order);
            assertThat(CompileToolchain.groovyRuntime(lock)).isEqualTo("5.0.3");
            assertThat(CompileToolchain.scalaVersionFor(lock, project)).isEqualTo("3.7.4");
        }
        Lockfile processors = new Lockfile(List.of(rows.get(0), rows.get(2)));
        assertThat(CompileToolchain.groovyRuntime(processors)).isNull();
        assertThat(CompileToolchain.scalaVersionFor(processors, project)).isNull();
    }

    private static Lockfile.Artifact row(String name, String version, Scope scope) {
        return new Lockfile.Artifact(name, version, "central+", null, null, List.of(scope), List.of());
    }
}
