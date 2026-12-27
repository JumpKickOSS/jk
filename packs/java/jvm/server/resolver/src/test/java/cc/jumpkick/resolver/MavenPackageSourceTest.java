// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.pubgrub.Term;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

class MavenPackageSourceTest {

    @RegisterExtension
    final QuiescedSources sources = new QuiescedSources();

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @Test
    void versions_returns_highest_first(@TempDir Path tempDir) throws Exception {
        upstream.text("/com/foo/widget/maven-metadata.xml", """
                <metadata>
                  <groupId>com.foo</groupId>
                  <artifactId>widget</artifactId>
                  <versioning>
                    <versions>
                      <version>1.0</version>
                      <version>2.0</version>
                      <version>1.5</version>
                    </versions>
                  </versioning>
                </metadata>
                """);
        MavenPackageSource src = newSource(tempDir);
        assertThat(src.versions("com.foo:widget")).containsExactly("2.0", "1.5", "1.0");
    }

    @Test
    void dependencies_filters_to_compile_and_runtime(@TempDir Path tempDir) throws Exception {
        upstream.pomOnly("com.foo", "widget", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>a</artifactId><version>1.0</version>
                    </dependency>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>b</artifactId><version>1.0</version>
                      <scope>runtime</scope>
                    </dependency>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>c</artifactId><version>1.0</version>
                      <scope>test</scope>
                    </dependency>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>d</artifactId><version>1.0</version>
                      <optional>true</optional>
                    </dependency>
                  </dependencies>
                </project>
                """);
        MavenPackageSource src = newSource(tempDir);
        assertThat(src.dependencies("com.foo:widget", "1.0"))
                .extracting(Term::pkg)
                .containsExactlyInAnyOrder("com.foo:a:jar:", "com.foo:b:jar:");
    }

    @Test
    void preferredVersion_lock_beats_bom(@TempDir Path tempDir) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), cas);
        MavenPackageSource src = sources.track(new MavenPackageSource(
                RepoGroup.of(repo),
                new EffectivePomBuilder(repo),
                Map.of("com.foo:widget", "1.0"),
                Map.of("com.foo:widget", "2.0")));
        assertThat(src.preferredVersion("com.foo:widget")).contains("2.0");
        assertThat(src.preferredVersion("com.foo:widget:jar:")).contains("2.0");
        assertThat(src.preferredVersion("com.other:lib")).isEmpty();
    }

    @Test
    void a_platform_pin_published_only_to_a_later_repository_is_walked_to(@TempDir Path tempDir) throws Exception {
        // The first repository's catalog ends the walk unless a version is asked for by name; the
        // version a BOM manages a package at is asked for by name.
        Path first = tempDir.resolve("first");
        Path second = tempDir.resolve("second");
        writeMetadata(first, "com.foo", "widget", "1.0");
        writeMetadata(second, "com.foo", "widget", "1.0", "2.0");
        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo a = new MavenRepo("first", first.toUri(), new Http(), cas);
        MavenRepo b = new MavenRepo("second", second.toUri(), new Http(), cas);
        RepoGroup repos = new RepoGroup(List.of(a, b));

        MavenPackageSource unpinned = sources.track(new MavenPackageSource(repos, new EffectivePomBuilder(repos)));
        assertThat(unpinned.versions("com.foo:widget:jar:"))
                .as("nothing asked for by name")
                .containsExactly("1.0");

        MavenPackageSource pinned = sources.track(
                new MavenPackageSource(repos, new EffectivePomBuilder(repos), Map.of("com.foo:widget", "2.0")));
        assertThat(pinned.versions("com.foo:widget:jar:"))
                .as("the BOM pin is walked to")
                .contains("2.0");
    }

    @Test
    void a_version_declared_after_the_catalog_was_read_is_walked_to(@TempDir Path tempDir) throws Exception {
        Path first = tempDir.resolve("first");
        Path second = tempDir.resolve("second");
        writeMetadata(first, "com.foo", "widget", "1.0");
        writeMetadata(second, "com.foo", "widget", "1.0", "2.0");
        writePom(first, "com.foo", "app", "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>app</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency><groupId>com.foo</groupId><artifactId>widget</artifactId><version>2.0</version></dependency>
                  </dependencies>
                </project>
                """);
        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo a = new MavenRepo("first", first.toUri(), new Http(), cas);
        MavenRepo b = new MavenRepo("second", second.toUri(), new Http(), cas);
        RepoGroup repos = new RepoGroup(List.of(a, b));
        MavenPackageSource src = sources.track(new MavenPackageSource(repos, new EffectivePomBuilder(repos)));

        assertThat(src.versions("com.foo:widget:jar:")).containsExactly("1.0");
        assertThat(src.expandedVersions("com.foo:widget:jar:")).containsExactly("1.0");
        src.dependencies("com.foo:app", "1.0");

        assertThat(src.versions("com.foo:widget:jar:"))
                .as("the edge's version sends the walk on to the second repository")
                .containsExactly("2.0", "1.0");
        assertThat(src.expandedVersions("com.foo:widget:jar:")).containsExactly("2.0", "1.0");
        assertThat(src.versions("com.foo:widget:jar:"))
                .as("the recomputed list is what the cache now holds")
                .containsExactly("2.0", "1.0");
    }

    private static void writePom(Path repoDir, String group, String artifact, String version, String pom)
            throws Exception {
        Path dir = repoDir.resolve(group.replace('.', '/')).resolve(artifact).resolve(version);
        Files.createDirectories(dir);
        Files.writeString(dir.resolve(artifact + "-" + version + ".pom"), pom);
    }

    private static void writeMetadata(Path repoDir, String group, String artifact, String... versions)
            throws Exception {
        Path dir = repoDir.resolve(group.replace('.', '/')).resolve(artifact);
        Files.createDirectories(dir);
        StringBuilder sb = new StringBuilder("<metadata><groupId>" + group + "</groupId><artifactId>" + artifact
                + "</artifactId><versioning><versions>");
        for (String v : versions) sb.append("<version>").append(v).append("</version>");
        sb.append("</versions></versioning></metadata>");
        Files.writeString(dir.resolve("maven-metadata.xml"), sb.toString());
    }

    @Test
    void a_blocked_repository_s_note_masks_the_credential_its_url_carries() {
        String note = MavenPackageSource.blockedNote(
                new RepositorySpec("corp", URI.create("http://alice:hunter2@nexus.corp/maven/?token=abc123")));

        assertThat(note)
                .startsWith("repository `corp` at http://nexus.corp/maven/?token=*** is blocked")
                .doesNotContain("hunter2")
                .doesNotContain("abc123");
    }

    /** A member's repository whose claim the root's outranks is named when nobody has the package. */
    @Test
    void a_claimant_passed_over_for_a_stronger_one_is_named(@TempDir Path tempDir) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo root = new MavenRepo("releases", tempDir.resolve("r").toUri(), new Http(), cas);
        MavenRepo member = new MavenRepo("snapshots", tempDir.resolve("s").toUri(), new Http(), cas);
        RepoGroup repos = RepoGroup.claiming(
                List.of(root, member),
                List.of(Claim.of(List.of("com.acme"), 0), Claim.of(List.of("com.acme", "org.x"), 2)),
                List.of());
        MavenPackageSource src = sources.track(new MavenPackageSource(repos, new EffectivePomBuilder(repos)));

        assertThat(src.refusalNotes("com.acme:widget:jar:"))
                .containsExactly("repository `snapshots` claims com.acme too and was not asked: the claim of"
                        + " `releases` is stronger; have the workspace root claim the group for `snapshots` as well");
        assertThat(src.refusalNotes("org.x:lib:jar:")).isEmpty();
    }

    /** A snapshot list that could not be read keeps the pin and says so; it does not read as nothing newer. */
    @Test
    void an_unread_snapshot_list_keeps_the_pin_and_says_so(@TempDir Path tempDir) throws Exception {
        http.answer("/com/foo/widget/maven-metadata.xml", 503);
        MavenPackageSource src = newSource(tempDir, Http.failFast());
        src.setSnapshotPackages(Set.of("com.foo:widget"));
        src.setLockedVersionPrefs(Map.of("com.foo:widget", "1.0-SNAPSHOT"));
        List<String> said = new ArrayList<>();
        RunNotices.clear();
        RunNotices.openSink(SessionContext.current().io(), (code, message) -> said.add(code + " " + message));
        try {
            assertThat(src.preferredVersion("com.foo:widget")).contains("1.0-SNAPSHOT");
        } finally {
            RunNotices.clear();
        }
        assertThat(said)
                .anySatisfy(line -> assertThat(line)
                        .startsWith("repo-snapshot-unread:com.foo:widget ")
                        .contains("the lock's 1.0-SNAPSHOT is kept", "503"));
    }

    private MavenPackageSource newSource(Path tempDir) {
        return newSource(tempDir, new Http());
    }

    private MavenPackageSource newSource(Path tempDir, Http client) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo repo = new MavenRepo("local", http.base(), client, cas);
        return sources.track(new MavenPackageSource(repo, new EffectivePomBuilder(repo)));
    }
}
