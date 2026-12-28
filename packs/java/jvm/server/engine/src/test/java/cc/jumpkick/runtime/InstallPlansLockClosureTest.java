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
import java.nio.charset.StandardCharsets;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
        return new Lockfile(List.of(
                new Lockfile.Artifact(
                        "com.acme:lib:jar:",
                        "1.0",
                        CENTRAL,
                        null,
                        null,
                        List.of(Scope.MAIN),
                        List.of("com.acme:leaf:jar:@3.0")),
                new Lockfile.Artifact("com.acme:leaf:jar:", "3.0", CENTRAL, null, null, List.of(Scope.MAIN), List.of()),
                new Lockfile.Artifact(
                        "org.junit:junit:jar:", "5.0", CENTRAL, null, null, List.of(Scope.TEST), List.of()),
                new Lockfile.Artifact(
                        "com.acme:unrelated:jar:", "9.0", CENTRAL, null, null, List.of(Scope.MAIN), List.of())));
    }

    @Test
    void the_closure_follows_lock_edges_from_the_runtime_roots_only() {
        List<Coordinate> closure = InstallPlans.lockClosure(declaringLib(), lock());

        assertThat(closure)
                .containsExactly(Coordinate.of("com.acme", "lib", "1.0"), Coordinate.of("com.acme", "leaf", "3.0"));
        assertThat(InstallPlans.lockClosure(declaringLib(), null)).isEmpty();
    }

    private static final String GUAVA = "com.google.guava:guava";

    private static Lockfile.Artifact row(String ga, String version, List<Scope> scopes, String... deps) {
        return new Lockfile.Artifact(ga + ":jar:", version, CENTRAL, null, null, scopes, List.of(deps));
    }

    private static JkBuild declaring(Map<Scope, List<Dependency>> byScope) {
        return JkBuild.builder(Project.builder("cc.jumpkick", "jk-foo", "1.0")
                        .jdkMajor(25)
                        .java(25)
                        .build())
                .dependencies(new JkBuild.Dependencies(byScope))
                .build();
    }

    /** A processor's libraries have rows of their own: none of them is a version of the POM's, whichever comes last. */
    @Test
    void the_pom_names_the_main_class_paths_versions_beside_a_processors() {
        Lockfile.Artifact main =
                row(GUAVA, "32.1.3-jre", List.of(Scope.MAIN), "com.google.guava:failureaccess:jar:@1.0.1");
        Lockfile.Artifact access = row("com.google.guava:failureaccess", "1.0.1", List.of(Scope.MAIN));
        Lockfile.Artifact processor =
                row("org.p:proc", "9.0", List.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR), GUAVA + ":jar:@33.4.0-jre");
        Lockfile.Artifact its = row(GUAVA, "33.4.0-jre", List.of(Scope.PROCESSOR), "org.jspecify:jspecify:jar:@1.0.0");
        Lockfile.Artifact annotations = row("org.jspecify:jspecify", "1.0.0", List.of(Scope.PROCESSOR));
        Lockfile.Artifact tests = row(GUAVA, "30.0-jre", List.of(Scope.TEST));
        Lockfile.Artifact testOnly = row("com.google.truth:truth", "1.4.0", List.of(Scope.TEST));
        Lockfile.Artifact testProcessors = row("com.google.truth:truth", "1.9.0", List.of(Scope.TEST_PROCESSOR));
        for (Scope declared : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)) {
            JkBuild project = declaring(Map.of(
                    declared,
                    List.of(new Dependency(GUAVA, VersionSelector.parse("32.1.3-jre"))),
                    Scope.PROVIDED,
                    List.of(new Dependency(GUAVA, VersionSelector.parse("32.1.3-jre"))),
                    Scope.TEST,
                    List.of(new Dependency("com.google.truth:truth", VersionSelector.parse("1.4.0"))),
                    Scope.PROCESSOR,
                    List.of(new Dependency("org.p:proc", VersionSelector.parse("9.0"))),
                    Scope.TEST_PROCESSOR,
                    List.of(new Dependency("org.p:proc", VersionSelector.parse("9.0")))));
            List<Lockfile.Artifact> rows = List.of(
                    main.withScopes(List.of(declared)),
                    access.withScopes(List.of(declared)),
                    processor,
                    its,
                    annotations,
                    tests,
                    testOnly,
                    testProcessors);
            for (List<Lockfile.Artifact> order : List.of(rows, rows.reversed())) {
                String pom = new String(
                        InstallPlans.renderedPomBytes(project, new Lockfile(order), Set.of()), StandardCharsets.UTF_8);
                assertThat(pom)
                        .as(declared + " " + order)
                        .contains("<artifactId>guava</artifactId>\n        <version>32.1.3-jre</version>")
                        .contains("<artifactId>guava</artifactId>\n      <version>32.1.3-jre</version>")
                        .contains("<artifactId>failureaccess</artifactId>")
                        .contains("<artifactId>truth</artifactId>\n      <version>1.4.0</version>")
                        .doesNotContain("33.4.0", "30.0-jre", "1.9.0", "jspecify", "org.p");
            }
        }
    }
}
