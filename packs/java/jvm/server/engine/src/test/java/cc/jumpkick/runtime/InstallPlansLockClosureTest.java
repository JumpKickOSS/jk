// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * The installed POM manages the lock's whole runtime closure, so the classpath a worker launch
 * rebuilds from it is the closure the build tested — not what each transitive POM asks for.
 */
class InstallPlansLockClosureTest {

    private static final String CENTRAL = "central+https://repo.maven.apache.org/maven2/";

    private static JkBuild declaringLib() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("com.acme:lib", VersionSelector.parse("=1.0"))));
        byScope.put(Scope.TEST, List.of(new Dependency("org.junit:junit", VersionSelector.parse("=5.0"))));
        return JkBuild.builder(Project.builder("cc.jumpkick", "jk-foo", "1.0")
                        .jdkMajor(25)
                        .java(25)
                        .build())
                .dependencies(new JkBuild.Dependencies(byScope))
                .build();
    }

    /** lib 1.0 asks for leaf 1.0; the lock resolved leaf to 3.0 (another root raised it). */
    private static Lockfile lock() {
        return new Lockfile(
                1,
                "jk test",
                "pubgrub-v1",
                List.of(
                        new Lockfile.Artifact(
                                "com.acme:lib:jar:",
                                "1.0",
                                CENTRAL,
                                null,
                                null,
                                List.of(Scope.MAIN),
                                List.of("com.acme:leaf:jar:@3.0")),
                        new Lockfile.Artifact(
                                "com.acme:leaf:jar:", "3.0", CENTRAL, null, null, List.of(Scope.MAIN), List.of()),
                        new Lockfile.Artifact(
                                "org.junit:junit:jar:", "5.0", CENTRAL, null, null, List.of(Scope.TEST), List.of()),
                        new Lockfile.Artifact(
                                "com.acme:unrelated:jar:",
                                "9.0",
                                CENTRAL,
                                null,
                                null,
                                List.of(Scope.MAIN),
                                List.of())));
    }

    @Test
    void the_closure_follows_lock_edges_from_the_runtime_roots_only() {
        List<Coordinate> closure = InstallPlans.lockClosure(declaringLib(), lock());

        assertThat(closure)
                .containsExactly(Coordinate.of("com.acme", "lib", "1.0"), Coordinate.of("com.acme", "leaf", "3.0"));
        assertThat(InstallPlans.lockClosure(declaringLib(), null)).isEmpty();
    }
}
