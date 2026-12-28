// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowable;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkConfig;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * An offline lock that lacks something says that jk is offline, what is not on this machine and the
 * way out; never that no repository has it, which it did not ask, nor advice about versions.
 */
class OfflineAnswersTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    @TempDir
    Path dir;

    private RepoGroup repos;

    /** A machine that locked com.foo:lib 1.1 online, and com.foo:orphan's own POM without its parent. */
    @BeforeEach
    void lockOnline() throws Exception {
        clear();
        MavenStub upstream = new MavenStub(http)
                .leaf("org.junit.jupiter", "junit-jupiter", "6.1.0")
                .leaf("org.junit.platform", "junit-platform-launcher", "6.1.0")
                .leaf("com.foo", "lib", "1.1");
        upstream.pom("com.foo", "orphan", "1.0", """
                <project>
                  <parent><groupId>com.foo</groupId><artifactId>parent</artifactId><version>7</version></parent>
                  <artifactId>orphan</artifactId>
                </project>
                """);
        repos = at(http.base());
        new LockOrchestrator(repos).lock(project(Scope.MAIN, new Dependency("com.foo:lib", selector("=1.1"))));
        repos.tryFetchPom(Coordinate.of("com.foo", "orphan", "1.0"));
        clear();
        SessionContext.installConfig(JkConfig.empty().withOffline(true));
    }

    @AfterEach
    void online() {
        SessionContext.reset();
        clear();
    }

    @Test
    void a_dependency_names_the_version_that_is_not_here_and_the_ones_that_are() {
        assertThat(refusal(Scope.MAIN, new Dependency("com.foo:lib", selector("=1.0"))))
                .contains("jk is offline and com.foo:lib 1.0 is not on this machine")
                .contains("on this machine: 1.1")
                .contains("• jk is offline: " + Errors.ONLINE_ONCE)
                .doesNotContain("No versions of", "is in no repository", "available:", "Relax", "Pin ");
    }

    @Test
    void a_range_and_a_package_never_seen() {
        assertThat(refusal(Scope.MAIN, new Dependency("com.foo:lib", selector("^2.0"))))
                .contains("jk is offline and com.foo:lib ^2.0 is not on this machine", Errors.ONLINE_ONCE);
        assertThat(refusal(Scope.MAIN, new Dependency("com.foo:never", selector("=1.0"))))
                .contains("jk is offline and com.foo:never 1.0 is not on this machine", Errors.ONLINE_ONCE)
                .doesNotContain("not found in any repository");
    }

    @Test
    void a_platform_declared_or_implied_and_one_of_a_floating_version() {
        Dependency bom = Dependency.of("the-bom", "com.foo:the-bom", selector("=1.0"));
        String here = Errors.notHere("the POM of com.foo:the-bom:1.0");
        assertThat(refusal(Scope.PLATFORM, bom)).isEqualTo(here);
        assertThat(refusal(Scope.PLATFORM, bom.withImpliedBy("quarkus")))
                .as("the version in the plugin's table is not at fault")
                .isEqualTo(here);
        assertThat(refusal(
                        Scope.PLATFORM, Dependency.of("the-bom", "com.foo:the-bom", VersionSelector.parse("latest"))))
                .isEqualTo(Errors.notHere("a version of com.foo:the-bom that `latest` admits"));
    }

    @Test
    void a_parent_pom() {
        assertThat(refusal(Scope.PLATFORM, Dependency.of("orphan", "com.foo:orphan", selector("=1.0"))))
                .contains(Errors.notHere("the POM of com.foo:parent:7"));
    }

    /** A repository that is on this machine was asked: offline changes nothing it says. */
    @Test
    void a_repository_on_disk_has_what_it_has() throws Exception {
        repos = at(Files.createDirectories(dir.resolve("disk")).toUri());
        assertThat(refusal(Scope.PLATFORM, Dependency.of("the-bom", "com.foo:the-bom", selector("=1.0"))))
                .contains("POM not found in any declared repo");
    }

    private String refusal(Scope scope, Dependency d) {
        Throwable e = catchThrowable(() -> new LockOrchestrator(repos).lock(project(scope, d)));
        assertThat(e).isNotNull();
        return String.valueOf(e.getMessage());
    }

    private RepoGroup at(URI base) {
        return new RepoGroup(List.of(new MavenRepo("maven-stub", base, new Http(), new Cas(dir.resolve("cache")))));
    }

    private static void clear() {
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
    }

    private static VersionSelector selector(String s) {
        return VersionSelector.parse(s);
    }

    private static JkBuild project(Scope scope, Dependency d) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(Map.of(scope, List.of(d)));
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }
}
