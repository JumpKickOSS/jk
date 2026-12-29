// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Platform;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePom;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a published POM means to a solve, where Maven 3.9.15's own answer to the same POMs ({@code
 * dependency:tree}) is the reference.
 */
class PomRulesResolveTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @TempDir
    Path tmp;

    @BeforeEach
    void clean() {
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
        EffectivePomBuilder.clearProcessCache();
    }

    /** Maven: g:dflt, g:man:2 and g:q:2 in, the profile's property over the POM's own; the inactive ones' out. */
    @Test
    void the_profiles_active_on_every_machine_bring_their_dependencies() throws Exception {
        for (String leaf : List.of("dflt", "off", "legacy")) publish(leaf, "1", "");
        for (String leaf : List.of("man", "q")) {
            publish(leaf, "1", "");
            publish(leaf, "2", "");
        }
        publish("p", "1", """
                <properties><qv>1</qv></properties>
                <dependencies>%s<dependency><groupId>g</groupId><artifactId>man</artifactId></dependency></dependencies>
                <profiles>
                  <profile><id>d</id><activation><activeByDefault>true</activeByDefault></activation>
                    <properties><qv>2</qv></properties>
                    <dependencyManagement><dependencies>%s</dependencies></dependencyManagement>
                    <dependencies>%s</dependencies></profile>
                  <profile><id>named</id><dependencies>%s</dependencies></profile>
                  <profile><id>old</id><activation><jdk>1.8</jdk></activation>
                    <dependencies>%s</dependencies></profile>
                </profiles>
                """.formatted(
                        dep("q", "${qv}"), dep("man", "2"), dep("dflt", "1"), dep("off", "1"), dep("legacy", "1")));

        assertThat(solve("p").modules()).containsOnlyKeys(keys("p", "dflt", "man", "q"));
        assertThat(version("p", "q")).isEqualTo("2");
        assertThat(version("p", "man")).isEqualTo("2");
    }

    /** Maven: a default profile yields to another of the same POM that its condition activates. */
    @Test
    void a_default_profile_is_off_beside_an_active_one() throws Exception {
        for (String leaf : List.of("dflt", "cond", "jdk")) publish(leaf, "1", "");
        publish("p", "1", """
                <profiles>
                  <profile><id>d</id><activation><activeByDefault>true</activeByDefault></activation>
                    <dependencies>%s</dependencies></profile>
                  <profile><id>c</id><activation><property><name>!skip</name></property></activation>
                    <dependencies>%s</dependencies></profile>
                  <profile><id>j</id><activation><jdk>[11,)</jdk></activation>
                    <dependencies>%s</dependencies></profile>
                </profiles>
                """.formatted(dep("dflt", "1"), dep("cond", "1"), dep("jdk", "1")));

        assertThat(solve("p").modules()).containsOnlyKeys(keys("p", "cond", "jdk"));
    }

    /** Which machine asks decides in Maven; the lock is every machine's, so it says what it leaves out. */
    @Test
    void a_profile_for_one_operating_system_is_named_only_when_its_pom_is_in_the_graph() throws Exception {
        publish("native", "1", "");
        String osProfile = """
                <profiles><profile><id>lin</id><activation><os><name>linux</name></os></activation>
                  <dependencies>%s</dependencies></profile></profiles>
                """.formatted(dep("native", "1"));
        publish("p", "1", osProfile);
        publish("p", "2", osProfile + "<dependencies>" + dep("absent", "1") + "</dependencies>");
        MavenPackageSource source = new MavenPackageSource(repos(), new EffectivePomBuilder(repos()));

        source.dependencies("g:p:jar:", "1");
        assertThat(source.leftOut()).as("read, not decided").isEmpty();

        source.settled(Map.of("g:p:jar:", "1"));
        assertThat(source.leftOut()).singleElement().asString().contains("g:p:1", "lin", "g:native");
        assertThat(solve("p", "=1").modules()).containsOnlyKeys(keys("p"));
    }

    /** vertx-core's Java 21 profile under Quarkus's BOM: one module is in the graph anyway, the other excluded. */
    @Test
    void a_profiles_module_the_graph_holds_or_an_exclusion_drops_is_not_called_missing() throws Exception {
        for (String leaf : List.of("held", "dropped", "bom", "gone")) publish(leaf, "1", "");
        publish("p", "1", """
                <profiles><profile><id>j21</id><activation><jdk>[21,)</jdk></activation>
                  <dependencies>%s%s%s%s</dependencies></profile></profiles>
                """.formatted(dep("held", "1"), dep("dropped", "1"), dep("bom", "1"), dep("gone", "1")));
        publish("app", "1", """
                <dependencies>%s
                  <dependency><groupId>g</groupId><artifactId>p</artifactId><version>1</version>
                    <exclusions><exclusion><groupId>g</groupId><artifactId>dropped</artifactId></exclusion></exclusions>
                  </dependency>
                </dependencies>
                """.formatted(dep("held", "1")));
        MavenPackageSource source = new MavenPackageSource(repos(), new EffectivePomBuilder(repos()));
        source.setBomExclusions(Map.of("g:p", new PlatformConstraints.BomExclusions("g:the-bom:1", List.of("g:bom"))));

        source.dependencies("g:app:jar:", "1");
        source.settled(Map.of("g:app:jar:", "1", "g:p:jar:", "1", "g:held:jar:", "1"));

        assertThat(source.leftOut())
                .containsExactly("the POM of g:p:1 adds g:gone in profile `j21`, which only some machines activate;"
                        + " the lock leaves it out: declare it if you need it");
    }

    /**
     * Maven warns that a POM is invalid whose dependency has no version anywhere, and leaves it out.
     * One managed, optional, for tests, excluded or in the graph by another edge is not missing.
     */
    @Test
    void a_dependency_with_no_version_anywhere_is_named_when_its_pom_is_in_the_graph() throws Exception {
        for (String leaf : List.of("managed", "held", "dropped", "bare")) publish(leaf, "1", "");
        String bare = "<dependency><groupId>g</groupId><artifactId>%s</artifactId>%s</dependency>";
        publish("p", "1", """
                <dependencyManagement><dependencies>%s</dependencies></dependencyManagement>
                <dependencies>%s%s%s%s%s%s</dependencies>
                """.formatted(
                        dep("managed", "1"),
                        bare.formatted("managed", ""),
                        bare.formatted("held", ""),
                        bare.formatted("dropped", ""),
                        bare.formatted("opt", "<optional>true</optional>"),
                        bare.formatted("tests", "<scope>test</scope>"),
                        bare.formatted("bare", "")));
        MavenPackageSource source = new MavenPackageSource(repos(), new EffectivePomBuilder(repos()));
        source.setBomExclusions(
                Map.of("g:p", new PlatformConstraints.BomExclusions("g:the-bom:1", List.of("g:dropped"))));

        source.dependencies("g:p:jar:", "1");
        assertThat(source.leftOut()).as("read, not decided").isEmpty();

        source.settled(Map.of("g:p:jar:", "1", "g:managed:jar:", "1", "g:held:jar:", "1"));
        assertThat(source.leftOut())
                .containsExactly("the POM of g:p:1 depends on g:bare and gives no version;"
                        + " the lock leaves it out: declare it if you need it");
        assertThat(solve("p").modules()).containsOnlyKeys(keys("p", "managed"));
    }

    /** Maven: an exclusion without its artifactId or groupId matches nothing, and is no reason to stop. */
    @Test
    void an_exclusion_that_names_half_a_module_excludes_nothing() throws Exception {
        publish("x", "1", "");
        publish("mid", "1", "<dependencies>" + dep("x", "1") + "</dependencies>");
        for (String half : List.of("<groupId>g</groupId>", "<artifactId>x</artifactId>")) {
            clean();
            publish("p", "1", """
                    <dependencies><dependency><groupId>g</groupId><artifactId>mid</artifactId><version>1</version>
                      <exclusions><exclusion>%s</exclusion></exclusions></dependency></dependencies>
                    """.formatted(half));
            assertThat(solve("p").modules()).as(half).containsOnlyKeys(keys("p", "mid", "x"));
        }
    }

    /** Maven: {@code <optional>${o}</optional>} is what the property says. */
    @Test
    void an_optional_flag_written_as_a_property_is_read() throws Exception {
        for (String leaf : List.of("yes", "no")) publish(leaf, "1", "");
        publish("p", "1", """
                <properties><t>true</t><f>false</f></properties>
                <dependencies>%s%s</dependencies>
                """.formatted(
                        dep("yes", "1").replace("</dependency>", "<optional>${t}</optional></dependency>"),
                        dep("no", "1").replace("</dependency>", "<optional>${f}</optional></dependency>")));

        assertThat(solve("p").modules()).containsOnlyKeys(keys("p", "no"));
    }

    /** A version whose POM is damaged is passed over as one that is not there; alone, it is named. */
    @Test
    void a_pom_that_does_not_read_costs_its_version_not_the_solve() throws Exception {
        publish("bad", "1", "");
        publish("bad", "2", "<dependencies><dependency><groupId>g</groupId></dependency></dependencies>");
        publish("p", "1", "<dependencies>" + dep("bad", "[1,2]") + "</dependencies>");
        assertThat(version("p", "bad")).isEqualTo("1");

        publish("only", "1", "<dependencies>" + dep("bad", "[2]") + "</dependencies>");
        assertThatThrownBy(() -> solve("only")).hasMessageContaining("the POM of g:bad:2 does not read as one");
    }

    /**
     * Maven stops at a version it finds no value for, which is the POM's fault: the lock says whose it
     * is, unless an exclusion leaves the package out or the project gives the version itself.
     */
    @Test
    void a_version_nothing_values_is_an_error_that_names_its_pom_and_its_property() throws Exception {
        publish("q", "1", "");
        publish("p", "1", "<dependencies>" + dep("q", "${q.version}") + "</dependencies>");
        publish("g", "1", "<dependencies>" + dep("${q.name}", "1") + "</dependencies>");
        publish(
                "b",
                "1",
                "<dependencyManagement><dependencies>"
                        + dep("bom", "${bom.version}")
                                .replace("</dependency>", "<type>pom</type><scope>import</scope></dependency>")
                        + "</dependencies></dependencyManagement>");

        assertThatThrownBy(() -> solve("p"))
                .hasMessageContaining("the POM of g:p:1 depends on g:q:${q.version}, and nothing gives ${q.version} a"
                        + " value; exclude g:q, or declare it with a version");
        assertThatThrownBy(() -> solve("g"))
                .hasMessageContaining("the POM of g:g:1 depends on g:${q.name}:1, and nothing gives ${q.name} a value");
        assertThatThrownBy(() -> solve("b"))
                .hasMessageContaining("g:b:1 imports the BOM g:bom:${bom.version}, and nothing gives ${bom.version}");

        Dependency p = new Dependency("g:p", VersionSelector.parse("=1"));
        assertThat(resolver().resolve(List.of(p.withExclusions(List.of("g:q")))).modules())
                .containsOnlyKeys(keys("p"));
        assertThat(new PubGrubResolver(repos(), Map.of("g:q", "1"))
                        .resolve(List.of(p))
                        .modules())
                .containsOnlyKeys(keys("p", "q"));
        MavenPackageSource declared = new MavenPackageSource(repos(), new EffectivePomBuilder(repos()));
        declared.setExactRoots(Map.of("g:q", "1"));
        assertThat(new PubGrubResolver(declared, null)
                        .resolve(List.of(p, new Dependency("g:q", VersionSelector.parse("=1"))))
                        .modules())
                .containsOnlyKeys(keys("p", "q"));
    }

    /** A floor on a release whose POM is no use takes a later one, and the lock says so. */
    @Test
    void the_release_passed_over_for_a_version_nothing_values_is_named() throws Exception {
        publish("mid", "1", "<dependencies>" + dep("q", "${q.version}") + "</dependencies>");
        publish("mid", "2", "");
        publish("p", "1", "<dependencies>" + dep("mid", "1") + "</dependencies>");
        MavenPackageSource source = new MavenPackageSource(repos(), new EffectivePomBuilder(repos()));

        Resolution solved = new PubGrubResolver(source, new EffectivePomBuilder(repos()))
                .resolve(List.of(new Dependency("g:p", VersionSelector.parse("=1"))));

        assertThat(solved.modules().get("g:mid:jar:"))
                .extracting(m -> m.version())
                .isEqualTo("2");
        assertThat(source.leftOut())
                .singleElement()
                .asString()
                .contains("the POM of g:mid:1 depends on g:q:${q.version}", "the lock takes g:mid 2 in its place");
    }

    /** Maven: a child that imports its parent's BOM at another version has that version's table, and nothing of the parent's. */
    @Test
    void a_childs_import_of_a_bom_replaces_its_parents() throws Exception {
        publish(
                "bom",
                "1",
                "<packaging>pom</packaging><dependencyManagement><dependencies>" + dep("a", "1") + dep("gone", "1")
                        + "</dependencies></dependencyManagement>");
        publish(
                "bom",
                "2",
                "<packaging>pom</packaging><dependencyManagement><dependencies>" + dep("a", "2")
                        + "</dependencies></dependencyManagement>");
        String bom = "<dependencyManagement><dependencies>%s</dependencies></dependencyManagement>";
        String imported = "<type>pom</type><scope>import</scope></dependency>";
        publish(
                "parent",
                "1",
                "<packaging>pom</packaging>" + bom.formatted(dep("bom", "1").replace("</dependency>", imported)));
        publish(
                "child",
                "1",
                """
                <parent><groupId>g</groupId><artifactId>parent</artifactId><version>1</version></parent>
                """ + bom.formatted(dep("bom", "2").replace("</dependency>", imported))
                        + "<dependencies>" + dep("a", "1").replace("<version>1</version>", "")
                        + dep("gone", "1").replace("<version>1</version>", "") + "</dependencies>");

        EffectivePom child = new EffectivePomBuilder(repos()).build(Coordinate.of("g", "child", "1"));

        assertThat(child.dependencies())
                .extracting(Pom.Dep::module, Pom.Dep::version)
                .containsExactly(tuple("g:a", "2"), tuple("g:gone", null));
    }

    /** Maven keeps a module's plain jar and its classified one apart; every machine's lock holds both. */
    @Test
    void a_plain_jar_stays_beside_its_platform_classified_one() throws Exception {
        publish("nat", "1", "");
        publish(
                "p",
                "1",
                "<dependencies>" + dep("nat", "1")
                        + dep("nat", "1")
                                .replace(
                                        "</dependency>",
                                        "<classifier>${os.detected.classifier}</classifier></dependency>")
                        + "</dependencies>");

        PubGrubResolver resolver = resolver().withLockPlatforms(List.of(Platform.parse("linux-amd64")));
        Resolution solved = resolver.resolve(List.of(new Dependency("g:p", VersionSelector.parse("=1"))));

        assertThat(solved.modules()).containsOnlyKeys("g:p:jar:", "g:nat:jar:", "g:nat:jar:linux-x86_64");
        assertThat(resolver.platformsOf("g:nat:jar:")).isNull();
        assertThat(resolver.platformsOf("g:nat:jar:linux-x86_64")).containsExactly("linux-amd64");
    }

    /**
     * bN, which the manifest declares without cN, has cN all the same on the path from c(N-1): Maven
     * keeps every one. The solver meets each such path after it expanded bN, so each round adds a link.
     */
    @Test
    void a_chain_of_exclusions_settles_however_long() throws Exception {
        int links = 7;
        List<Dependency> roots = new ArrayList<>();
        for (int i = 1; i <= links; i++) {
            publish("b" + i, "1", "<dependencies>" + dep("c" + i, "1") + "</dependencies>");
            publish("c" + i, "1", "<dependencies>" + (i < links ? dep("b" + (i + 1), "1") : "") + "</dependencies>");
            roots.add(new Dependency("g:b" + i, VersionSelector.parse("=1")).withExclusions(List.of("g:c" + i)));
        }
        publish("c0", "1", "<dependencies>" + dep("b1", "1") + "</dependencies>");
        publish("c0", "2", "<dependencies>" + dep("b1", "1") + "</dependencies>");
        roots.add(new Dependency("g:c0", VersionSelector.parse("[1,2]")));

        Resolution solved = resolver().resolve(roots);

        assertThat(solved.modules().keySet().stream().filter(k -> k.startsWith("g:c")))
                .hasSize(links + 1);
    }

    /** An {@code .aar} its repository refuses is that refusal, not a jar that is not there. */
    @Test
    void a_refused_aar_is_named() {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        publish("lib", "1", "<packaging>aar</packaging>");
        http.answer("/g/lib/1/lib-1.aar", 403);
        JkBuild app = JkBuild.builder(new Project("g", "app", "1", 0))
                .dependencies(new JkBuild.Dependencies(
                        Map.of(Scope.MAIN, List.of(new Dependency("g:lib", VersionSelector.parse("=1"))))))
                .build();
        assertThatThrownBy(() -> new LockOrchestrator(repos()).lock(app, List.of(), false, ResolveObserver.NOOP))
                .hasMessageContaining("HTTP 403");
    }

    @Test
    void exclusions_that_do_not_settle_are_said() throws Exception {
        List<String> said = new ArrayList<>();
        Session session = SessionContext.current();
        RunNotices.openSink(session.io(), (code, message) -> said.add(message));
        try {
            PubGrubResolver.warnUnsettled(Set.of("g:b:jar:@1", "g:a:jar:@1"));
        } finally {
            RunNotices.closeSink(session.io());
        }
        assertThat(said).singleElement().asString().contains("g:a, g:b").contains("do not settle");
    }

    private void publish(String artifact, String version, String body) {
        published.computeIfAbsent(artifact, k -> new ArrayList<>()).add(version);
        upstream.metadata(
                "g", artifact, published.get(artifact).stream().distinct().toArray(String[]::new));
        upstream.pomOnly(
                "g",
                artifact,
                version,
                "<project><groupId>g</groupId><artifactId>" + artifact + "</artifactId><version>" + version
                        + "</version>" + body + "</project>");
    }

    private final Map<String, List<String>> published = new HashMap<>();

    private static String dep(String artifact, String version) {
        return "<dependency><groupId>g</groupId><artifactId>" + artifact + "</artifactId><version>" + version
                + "</version></dependency>";
    }

    private static String[] keys(String... artifacts) {
        return List.of(artifacts).stream()
                .map(a -> "g:" + a + ":jar:")
                .collect(Collectors.toList())
                .toArray(String[]::new);
    }

    private Resolution solve(String artifact) throws Exception {
        return solve(artifact, "=1");
    }

    private Resolution solve(String artifact, String version) throws Exception {
        return resolver().resolve(List.of(new Dependency("g:" + artifact, VersionSelector.parse(version))));
    }

    private String version(String root, String artifact) throws Exception {
        return Objects.requireNonNull(solve(root).modules().get("g:" + artifact + ":jar:"))
                .version();
    }

    private PubGrubResolver resolver() {
        return new PubGrubResolver(repos(), Map.of());
    }

    private RepoGroup repos() {
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(tmp.resolve("cache"))));
    }
}
