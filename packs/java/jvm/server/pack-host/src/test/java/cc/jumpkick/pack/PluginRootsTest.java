// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.manifest.PluginContributions.SourceRoot;
import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * A plugin's layout roots ({@code [[contribute.source-roots]]}, Grails's {@code grails-app/…}):
 * source roots join the main compiles, resource roots the copied resources, each once, slashed, in
 * the manifest's order; a generated root is a step's output and joins neither.
 */
class PluginRootsTest {

    private static final List<SourceRoot> GRAILS = List.of(
            new SourceRoot("grails-app/domain", false, false),
            new SourceRoot("grails-app/controllers/", false, false),
            new SourceRoot("grails-app\\init", false, false),
            new SourceRoot("grails-app/domain", false, false),
            new SourceRoot("grails-app/conf", true, false),
            new SourceRoot("grails-app/views", true, false),
            new SourceRoot("build/generated-gsp", false, true));

    @Test
    void sourceRootsJoinTheCompilesAndResourceRootsTheResources() {
        assertThat(PluginRoots.select(GRAILS, false))
                .containsExactly("grails-app/domain", "grails-app/controllers", "grails-app/init");
        assertThat(PluginRoots.select(GRAILS, true)).containsExactly("grails-app/conf", "grails-app/views");
        assertThat(PluginRoots.select(List.of(), false)).isEmpty();
    }
}
