// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * What a member's siblings say of a version against what the member's own table says: a consumer's
 * managed version comes before what a library it uses declares, imports or manages, as Maven's
 * dependencyManagement does. Each member is solved on its own, as a workspace's lock is.
 */
class LockSiblingWordsTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void publish() {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        upstream.metadata("com.foo", "leaf", "1.0", "1.5", "2.0", "3.0");
        for (String v : List.of("1.0", "1.5", "2.0", "3.0")) {
            upstream.pom("com.foo", "leaf", v, MavenStub.emptyPom("com.foo", "leaf", v));
            upstream.jar("com.foo", "leaf", v);
        }
        for (String v : List.of("1.0", "2.0")) {
            String bom = "bom" + v.charAt(0);
            upstream.pom(
                    "org.example", bom, "1.0", MavenStub.bom("org.example", bom, "1.0", List.of("com.foo:leaf:" + v)));
        }
    }

    private static final Dependency LIB = Dependency.workspace("lib");
    private static final Dependency VERSIONLESS = Dependency.platformManaged("leaf", "com.foo:leaf");
    private static final Map<Scope, List<Dependency>> NONE = Map.of();

    static Stream<Arguments> tables() {
        return Stream.of(
                Arguments.of("an older version of a sibling", main(leaf("1.0")), with(LIB, bom("2")), NONE, "2.0"),
                Arguments.of("a newer version of a sibling", main(leaf("3.0")), with(LIB, bom("2")), NONE, "2.0"),
                Arguments.of("the root's BOM", main(leaf("1.0")), main(LIB), platform(bom("2")), "2.0"),
                Arguments.of("a sibling with a BOM", with(VERSIONLESS, bom("2")), with(LIB, bom("1")), NONE, "1.0"),
                Arguments.of("a sibling's BOM alone", with(VERSIONLESS, bom("2")), main(LIB), NONE, "2.0"),
                Arguments.of("a version beside a sibling's BOM", with(leaf("1.0"), bom("2")), main(LIB), NONE, "2.0"),
                Arguments.of(
                        "the consumer's own managed entry over its BOM",
                        main(leaf("1.0")),
                        Map.of(
                                Scope.MAIN, List.of(LIB),
                                Scope.PLATFORM, List.of(bom("2")),
                                Scope.MANAGED, List.of(leaf("3.0"))),
                        NONE,
                        "3.0"),
                Arguments.of(
                        "a sibling's managed entry",
                        Map.of(Scope.MAIN, List.of(VERSIONLESS), Scope.MANAGED, List.of(leaf("3.0"))),
                        with(LIB, bom("1")),
                        NONE,
                        "1.0"),
                Arguments.of("no BOM", main(leaf("1.0")), main(LIB), NONE, "1.0"),
                Arguments.of(
                        "the consumer's own version",
                        main(leaf("1.0")),
                        Map.of(Scope.MAIN, List.of(LIB, leaf("1.5")), Scope.PLATFORM, List.of(bom("2"))),
                        NONE,
                        "1.5"),
                Arguments.of(
                        "the version of the consumer's tests",
                        main(leaf("1.0")),
                        Map.of(
                                Scope.MAIN, List.of(LIB),
                                Scope.TEST, List.of(leaf("1.5")),
                                Scope.PLATFORM, List.of(bom("2"))),
                        NONE,
                        "1.5"));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("tables")
    void a_members_own_table_comes_before_its_siblings(
            String what,
            Map<Scope, List<Dependency>> lib,
            Map<Scope, List<Dependency>> app,
            Map<Scope, List<Dependency>> root,
            String expected,
            @TempDir Path dir)
            throws Exception {
        assertThat(leafOf(dir, root, app, Map.of("lib", lib), new ArrayList<>()))
                .isEqualTo(expected);
    }

    @Test
    void a_sibling_of_a_sibling_gives_way_as_well(@TempDir Path dir) throws Exception {
        Map<String, Map<Scope, List<Dependency>>> siblings =
                Map.of("lib", main(Dependency.workspace("deep")), "deep", main(leaf("1.0")));

        assertThat(leafOf(dir, NONE, with(LIB, bom("2")), siblings, new ArrayList<>()))
                .isEqualTo("2.0");
    }

    /** The highest of what the members ask for, as of what libraries ask for: no order of theirs decides. */
    @Test
    void of_two_siblings_the_higher_version_is_used(@TempDir Path dir) throws Exception {
        for (List<String> order : List.of(List.of("1.0", "3.0"), List.of("3.0", "1.0"))) {
            Map<String, Map<Scope, List<Dependency>>> siblings =
                    Map.of("lib", main(leaf(order.get(0))), "other", main(leaf(order.get(1))));
            Map<Scope, List<Dependency>> app = Map.of(Scope.MAIN, List.of(LIB, Dependency.workspace("other")));

            assertThat(leafOf(dir, NONE, app, siblings, new ArrayList<>())).isEqualTo("3.0");
        }
    }

    @Test
    void the_lock_says_which_bom_of_a_sibling_gave_way(@TempDir Path dir) throws Exception {
        List<String> said = new ArrayList<>();

        leafOf(dir, NONE, with(LIB, bom("1")), Map.of("lib", with(VERSIONLESS, bom("2"))), said);

        assertThat(said)
                .containsExactly("com.foo:leaf 1.0 from org.example:bom1:1.0 wins over 2.0 from org.example:bom2:1.0"
                        + "; a module's own BOMs come before those of the workspace members it uses");
    }

    private String leafOf(
            Path dir,
            Map<Scope, List<Dependency>> root,
            Map<Scope, List<Dependency>> app,
            Map<String, Map<Scope, List<Dependency>>> siblings,
            List<String> said)
            throws Exception {
        List<JkBuild> modules = new ArrayList<>();
        siblings.forEach((name, tables) -> modules.add(manifest(name, tables)));
        List<String> names = new ArrayList<>(siblings.keySet());
        names.add("app");
        JkBuild top = JkBuild.builder(new Project("com.example", "root", "0.1.0", 25))
                .dependencies(new JkBuild.Dependencies(tables(root)))
                .workspace(new Workspace(names))
                .build();
        WorkspaceMerge.Applied applied = WorkspaceMerge.applyToModuleCarrying(top, manifest("app", app), modules);
        Lockfile lock = new LockOrchestrator(
                        RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(dir.resolve("cache")))))
                .withCarriedFloors(applied.carried())
                .withSiblingWords(applied.lent())
                .lock(applied.manifest(), List.of(), true, new ResolveObserver() {
                    @Override
                    public void onTotal(int total) {}

                    @Override
                    public void onPackage(String module, String version) {}

                    @Override
                    public void onOverride(String line) {
                        said.add(line);
                    }
                });
        return lock.artifacts().stream()
                .filter(row -> row.moduleArtifact().equals("leaf"))
                .map(Lockfile.Artifact::version)
                .reduce((a, b) -> a + " and " + b)
                .orElse("none");
    }

    private static JkBuild manifest(String name, Map<Scope, List<Dependency>> tables) {
        return new JkBuild(new Project("com.example", name, "0.1.0", 25), new JkBuild.Dependencies(tables(tables)));
    }

    private static EnumMap<Scope, List<Dependency>> tables(Map<Scope, List<Dependency>> tables) {
        EnumMap<Scope, List<Dependency>> out = new EnumMap<>(Scope.class);
        out.putAll(tables);
        return out;
    }

    private static Dependency leaf(String version) {
        return new Dependency("com.foo:leaf", VersionSelector.parse("=" + version));
    }

    private static Dependency bom(String major) {
        return new Dependency("org.example:bom" + major, VersionSelector.parse("=1.0"));
    }

    private static Map<Scope, List<Dependency>> main(Dependency d) {
        return Map.of(Scope.MAIN, List.of(d));
    }

    private static Map<Scope, List<Dependency>> platform(Dependency bom) {
        return Map.of(Scope.PLATFORM, List.of(bom));
    }

    private static Map<Scope, List<Dependency>> with(Dependency d, Dependency bom) {
        return Map.of(Scope.MAIN, List.of(d), Scope.PLATFORM, List.of(bom));
    }
}
