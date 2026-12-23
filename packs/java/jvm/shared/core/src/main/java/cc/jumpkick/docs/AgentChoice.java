// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.docs;

import java.io.IOException;
import java.nio.file.Path;
import java.util.Collections;
import java.util.EnumSet;
import java.util.Set;

/**
 * Which agents a project is wired for: the user's {@code JK_AGENTS} setting and the agents found on
 * the machine. Every surface that creates a project settles one and hands it to the create, so a
 * project made by {@code jk new}, MCP {@code new} or the dashboard's wizard gets the same files.
 *
 * @param mode {@code JK_AGENTS}: {@code all}, {@code none}, else detection
 * @param hosts the agents present: the calling agent's shell, and every agent CLI on {@code PATH}
 */
public record AgentChoice(AgentSetup.Mode mode, Set<AgentSetup.Host> hosts) {

    public AgentChoice {
        hosts = hosts.isEmpty() ? Set.of() : Collections.unmodifiableSet(EnumSet.copyOf(hosts));
    }

    /** {@link AgentSetup#install} into {@code dir} for this choice. */
    public AgentSetup.Report install(Path dir) throws IOException {
        return AgentSetup.install(dir, mode, hosts);
    }
}
