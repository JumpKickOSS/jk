// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.runtime;

import cc.jumpkick.docs.AgentChoice;
import cc.jumpkick.docs.AgentSetup;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Log;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * The agent wiring of a new project. {@code jk new} sends the agents setting of the shell it runs
 * in; MCP {@code new} and the dashboard's wizard have no shell of their own, so they take the
 * engine's ({@code JK_AGENTS}, and the agents its environment shows), and MCP {@code new} adds the
 * agent its client declared itself to be.
 */
public final class NewProjectAgents {

    private NewProjectAgents() {}

    /**
     * Wire {@code dir} for {@code choice}; the last note names the agents the wiring wired, those
     * the setting asked for and those whose folder the template shipped. The project exists
     * already, so a failure is a note, not a failed create.
     */
    static AgentSetup.Report wire(Path dir, AgentChoice choice) {
        try {
            AgentSetup.Report report = choice.install(dir);
            List<String> notes = new ArrayList<>(report.notes());
            notes.add(wiredNote(report, choice));
            return new AgentSetup.Report(report.changes(), notes, report.wired());
        } catch (IOException | RuntimeException e) {
            Log.debug("new project: agent wiring failed", e);
            return new AgentSetup.Report(List.of(), List.of("Agent files not written: " + Errors.text(e)));
        }
    }

    /**
     * The note naming the agents {@code report} wired ({@code Agents wired: claude, codex}), or, when
     * it wired none, why: {@code choice} turned agents off, or found none.
     */
    static String wiredNote(AgentSetup.Report report, AgentChoice choice) {
        List<String> names = new ArrayList<>();
        for (AgentSetup.Host h : report.wired()) names.add(h.name().toLowerCase(Locale.ROOT));
        if (!names.isEmpty()) return "Agents wired: " + String.join(", ", names);
        return choice.mode() == AgentSetup.Mode.NONE
                ? "Agents wired: none (JK_AGENTS=none), AGENTS.md only"
                : "Agents wired: none detected, AGENTS.md only";
    }
}
