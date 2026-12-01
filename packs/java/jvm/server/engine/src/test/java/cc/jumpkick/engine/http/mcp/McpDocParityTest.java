// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.http.mcp;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.docs.JkSkill;
import cc.jumpkick.engine.http.mcp.tools.McpTools;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/**
 * The skill jk ships names every default MCP tool. (The user manual's MCP tables, which this class
 * also held against the registry, were the Java-only jk's {@code docs/user/mcp.md}; JumpKick's MCP
 * server and its manual are the Go product's.)
 */
class McpDocParityTest {

    /** A tool call in the skill's MCP column: {@code `build(kind=test)`}. */
    private static final Pattern MCP_CALL = Pattern.compile("`([a-z_]+)\\(");

    /**
     * The skill's {@code ## Loop} table names every default tool in its MCP column, so an agent that
     * reads the skill meets each one. Descriptions are not repeated there: an MCP client already has
     * them from {@code tools/list}.
     */
    @Test
    void skill_loop_table_names_every_default_tool() {
        Set<String> named = new LinkedHashSet<>();
        for (String line : skillSection("Loop")) {
            if (!line.startsWith("|")) continue;
            String[] cells = line.split("\\|");
            if (cells.length < 4) continue;
            Matcher m = MCP_CALL.matcher(cells[3]);
            while (m.find()) named.add(m.group(1));
        }
        assertThat(named)
                .as("MCP tools named in the skill's Loop table vs the default tools/list")
                .containsExactlyInAnyOrderElementsOf(McpTools.standard().loopNames());
    }

    /** The lines of one {@code ## <name>} section of the skill core, exclusive of the next heading. */
    private static List<String> skillSection(String name) {
        List<String> out = new ArrayList<>();
        boolean in = false;
        for (String line : JkSkill.core().split("\n")) {
            if (line.startsWith("## ")) in = line.equals("## " + name);
            else if (in) out.add(line);
        }
        assertThat(out).as("section `## %s` in the playbook", name).isNotEmpty();
        return out;
    }
}
