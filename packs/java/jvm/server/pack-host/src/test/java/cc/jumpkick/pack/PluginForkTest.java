// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.protocol.SpecWriter;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class PluginForkTest {

    @Test
    void aScannedMainJoinsTheProjectLineOfTheHead() {
        List<String> head = new SpecWriter()
                .project(new ProjectFacts("g", "app", "1.0", 17, null, false, false, Map.of()))
                .lines();
        List<String> withMain = PluginFork.withMain(head, "org.example.App");
        assertThat(withMain).hasSize(head.size());
        assertThat(Jsonl.str(withMain.getFirst(), "mainClass")).isEqualTo("org.example.App");
        assertThat(Jsonl.str(withMain.getFirst(), "name")).isEqualTo("app");
    }

    @Test
    void aPluginsFlatTableIsNamedAsAMembersJkTomlSpellsIt() {
        assertThat(PluginFork.jkdTables("no main class for the Boot jar; set [application] main = \"...\""))
                .isEqualTo("no main class for the Boot jar; set [java.application] main = \"...\"");
        assertThat(PluginFork.jkdTables("[test.jvm] and [dependencies]"))
                .isEqualTo("[java.test.jvm] and [dependencies]");
    }
}
