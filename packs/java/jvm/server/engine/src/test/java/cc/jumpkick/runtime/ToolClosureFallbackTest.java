// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.base.LockMode;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A floating tool closure lands on a release whose whole closure is served. Maven Central lists a
 * release hours before its mirror carries it; while Central refuses this network, a lock can be
 * served the root's POM and then refused a jar the closure needs, which the mirror does not have
 * either: here the newest release's {@code fam-model} jar, a dependency the root's own POM was
 * served for. The root, its {@code with} and its BOM float on one version property, so they fall
 * back together to the release before it, and the lock says so once for the family.
 */
class ToolClosureFallbackTest {

    private static final String GROUP = "com.example.fam";

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    @TempDir
    Path isolatedStore;

    private final MavenStub upstream = new MavenStub(http);

    /** What the lock warned, as {@link LockPipeline.Progress#warn} hears it. */
    private final List<String> warned = Collections.synchronizedList(new ArrayList<>());

    @BeforeEach
    void publish() {
        System.setProperty("jk.env.JK_STORE_DIR", isolatedStore.resolve("store").toString());
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
            [plugin]
            id      = "fam"
            table   = "fam"
            version = "1.0.0"

            [schema]
            version = { type = "string", default = "1.0" }

            [[contribute.step-dependency]]
            artifact   = "fam"
            coordinate = "com.example.fam:fam-core:^${config.version}"
            with       = ["com.example.fam:fam-resolver:^${config.version}"]
            transitive = true
            managed-by = "com.example.fam:fam-bom:^${config.version}"
            """, "fam"), null);
        for (String module : List.of("fam-core", "fam-resolver", "fam-bom", "fam-model")) {
            upstream.metadata(GROUP, module, "1.0", "1.1");
        }
        for (String v : List.of("1.0", "1.1")) {
            upstream.pom(GROUP, "fam-bom", v, MavenStub.bom(GROUP, "fam-bom", v, List.of(GROUP + ":fam-model:" + v)));
            upstream.pom(GROUP, "fam-core", v, dependingOnModel("fam-core", v));
            upstream.pom(GROUP, "fam-resolver", v, dependingOnModel("fam-resolver", v));
        }
    }

    @Test
    void a_family_falls_back_together_when_a_jar_of_its_newest_closure_is_not_served(@TempDir Path tmp)
            throws Exception {
        // The newest release's POMs are all served; its fam-model jar is not.
        upstream.pom(GROUP, "fam-model", "1.0", MavenStub.emptyPom(GROUP, "fam-model", "1.0"));
        upstream.pomWithoutJar(GROUP, "fam-model", "1.1");

        Lockfile lock = pin(tmp);

        ToolEntry closure = Objects.requireNonNull(ToolEntry.closureIn(
                lock.tools(),
                GROUP + ":fam-core:^1.0",
                List.of(GROUP + ":fam-resolver:^1.0"),
                GROUP + ":fam-bom:^1.0"));
        assertThat(closure.closure())
                .containsExactlyInAnyOrder(
                        GROUP + ":fam-core:1.0", GROUP + ":fam-resolver:1.0", GROUP + ":fam-model:1.0");
        assertThat(warned)
                .containsExactly("`com.example.fam:fam-core`, `com.example.fam:fam-resolver`, `com.example.fam:fam-bom`"
                        + " `^1.0`: 1.1 is listed but no repository serves it yet; pinned 1.0");
    }

    @Test
    void a_family_whose_newest_closure_is_served_takes_it_and_says_nothing(@TempDir Path tmp) throws Exception {
        upstream.pom(GROUP, "fam-model", "1.0", MavenStub.emptyPom(GROUP, "fam-model", "1.0"));
        upstream.pom(GROUP, "fam-model", "1.1", MavenStub.emptyPom(GROUP, "fam-model", "1.1"));

        Lockfile lock = pin(tmp);

        assertThat(lock.tools()).anySatisfy(row -> assertThat(row.closure())
                .containsExactlyInAnyOrder(
                        GROUP + ":fam-core:1.1", GROUP + ":fam-resolver:1.1", GROUP + ":fam-model:1.1"));
        assertThat(warned).isEmpty();
    }

    @Test
    void a_family_with_no_release_whose_closure_is_served_fails_naming_the_file(@TempDir Path tmp) throws Exception {
        upstream.pomWithoutJar(GROUP, "fam-model", "1.0");
        upstream.pomWithoutJar(GROUP, "fam-model", "1.1");

        assertThatThrownBy(() -> pin(tmp))
                .hasMessageContaining("no release it admits has its whole closure served")
                .hasMessageContaining("com.example.fam:fam-model:1.0");
    }

    private Lockfile pin(Path tmp) throws IOException {
        Files.writeString(tmp.resolve("jk.toml"), """
            name    = "app"
            version = "0.1.0"

            [java]
            group   = "com.example"
            version = 25

            [java.fam]

            [java.repositories.fam]
            url = "%s"
            groups = ["com.example.fam"]
            """.formatted(http.baseUrl()));
        return new LockPipeline(
                        tmp,
                        JkBuildParser.parse(tmp.resolve("jk.toml")),
                        tmp.resolve("cache"),
                        null,
                        List.of(),
                        false,
                        new LockMode.Freshen())
                .pinTools(Lockfile.empty("test"), new LockPipeline.Progress() {
                    @Override
                    public void warn(String code, String message) {
                        warned.add(message);
                    }
                });
    }

    private static String dependingOnModel(String artifact, String version) {
        return """
            <project><modelVersion>4.0.0</modelVersion>
              <groupId>com.example.fam</groupId><artifactId>%s</artifactId><version>%s</version>
              <dependencies>
                <dependency><groupId>com.example.fam</groupId><artifactId>fam-model</artifactId><version>%s</version></dependency>
              </dependencies>
            </project>\
            """.formatted(artifact, version, version);
    }
}
