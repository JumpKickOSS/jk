// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.testing.RepoRoot;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.stream.Stream;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * Every starter rule pack the Java pack ships ({@code packs/java/guards/}, beside this tree, which
 * {@code GuardPins} lays down as jars): its fragment loads clean and within the token budget as a
 * root rules file.
 */
class StarterPacksTest {

    static Stream<String> packs() {
        return Stream.of("spring", "quarkus", "helidon", "android", "library", "monorepo");
    }

    @ParameterizedTest
    @MethodSource("packs")
    void the_pack_loads_clean(String pack, @TempDir Path tmp) throws Exception {
        Path resources = RepoRoot.dir(StarterPacksTest.class, "../guards/" + pack);
        Path root = Files.createDirectories(tmp.resolve("proj"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"consumer\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n" + "jdk = { version = \"25\" }\n");
        Files.copy(resources.resolve(GuardsPresence.RULES_FILE), root.resolve(GuardsPresence.RULES_FILE));

        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.problems()).as("load errors and token-budget warnings").isEmpty();
        assertThat(load.rules().ids()).isNotEmpty();
        for (Rule r : load.rules().rules().values()) {
            assertThat(r.why()).as(r.id() + " why").isNotBlank();
        }
    }
}
