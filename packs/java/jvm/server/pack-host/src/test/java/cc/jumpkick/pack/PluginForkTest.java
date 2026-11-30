// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.protocol.PluginReply;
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

    @Test
    void aPluginsDiagnosticKeepsItsSeverityPlaceAndRule() {
        // As jk's plugin SDK writes it (a lint finding): sev, file, line, col, key, msg.
        Map<String, Object> d = PluginFork.diagnostic(PluginReply.diagnostic(
                "warning", "/m/src/main/java/demo/A.java", 12, 5, "[FinalClass] x", "FinalClass"));
        assertThat(d).containsEntry("severity", "warning").containsEntry("message", "[FinalClass] x");
        assertThat(d).containsEntry("code", "FinalClass");
        assertThat(d.get("location")).isEqualTo(Map.of("file", "/m/src/main/java/demo/A.java", "line", 12, "col", 5));
        // A notice (no jkd severity) is a warning; a diagnostic with no file has no location.
        Map<String, Object> notice = PluginFork.diagnostic(PluginReply.diagnostic("notice", null, 0, 0, "left out"));
        assertThat(notice).containsEntry("severity", "warning").doesNotContainKey("location");
    }
}
