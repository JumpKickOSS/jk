// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.protocol.PluginReply;
import cc.jumpkick.plugin.protocol.SpecWriter;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;

class PluginForkTest {

    /** A step's routed repositories reach its spec in order, each with its proxy and no credential. */
    @Test
    void aStepsRepositoriesAreWrittenInOrderWithoutACredential() {
        SpecWriter w = new SpecWriter();
        PluginFork.repositories(
                w,
                Map.of(
                        "repositories",
                        List.of(
                                J.obj("id", "central", "url", "https://repo.maven.apache.org/maven2/"),
                                J.obj("id", "corp", "url", "https://corp.example/m2/", "proxy", "http://proxy:3128"))));
        List<String> lines = w.lines();
        assertThat(lines).hasSize(2);
        assertThat(Jsonl.str(lines.get(0), "id")).isEqualTo("central");
        assertThat(Jsonl.str(lines.get(1), "url")).isEqualTo("https://corp.example/m2/");
        assertThat(Jsonl.str(lines.get(1), "proxy")).isEqualTo("http://proxy:3128");
        assertThat(lines).noneMatch(l -> l.contains("secret") || l.contains("username"));
    }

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
        // A notice is context (info, off a person's terminal); a diagnostic with no file has no
        // location.
        Map<String, Object> notice = PluginFork.diagnostic(PluginReply.diagnostic("notice", null, 0, 0, "left out"));
        assertThat(notice).containsEntry("severity", "info").doesNotContainKey("location");
    }

    /**
     * A plugin step jkd cancelled kills its fork and what the fork started (commons-io: its lint
     * plugins' Checkstyle and SpotBugs JVMs ran on 4 s past the failed build, 1.7 GiB into the
     * next command); a step that is not cancelled is left alone.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void aCancelledStepKillsItsForkAndTheToolsItStarted() throws Exception {
        Process p = new ProcessBuilder("sh", "-c", "sleep 60 & sleep 60 & wait").start();
        AtomicBoolean cancelled = new AtomicBoolean();
        Future<?> watch = PluginFork.killWhenCancelled(p, cancelled::get);
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
        while (p.descendants().count() < 2 && System.nanoTime() < deadline) Thread.sleep(20);
        List<ProcessHandle> tools = p.descendants().toList();
        assertThat(tools).hasSize(2);
        Thread.sleep(3 * PluginFork.CANCEL_POLL_MS);
        assertThat(p.isAlive()).as("not cancelled: left running").isTrue();

        cancelled.set(true);
        assertThat(p.waitFor(10, TimeUnit.SECONDS)).isTrue();
        for (ProcessHandle t : tools) {
            t.onExit().get(10, TimeUnit.SECONDS);
            assertThat(t.isAlive()).isFalse();
        }
        watch.get(10, TimeUnit.SECONDS);
        assertThat(watch.isDone()).isTrue();
    }

    /**
     * A forked plugin worker's tools get what its own JVM leaves of the step's lease, never less than
     * a worker's share; an in-host plugin's tools see the whole lease on the run's thread and on the
     * threads it starts, and nothing once it ends.
     */
    @Test
    void theToolsOfAStepAreLeasedItsMemory() throws Exception {
        assertThat(PluginFork.forkedToolMemory(0)).isZero();
        assertThat(PluginFork.forkedToolMemory(Plugins.STEP_CHILD_BYTES)).isEqualTo(Plugins.STEP_CHILD_BYTES);
        assertThat(PluginFork.forkedToolMemory(Plugins.STEP_CHILD_BYTES + (1L << 30))).isEqualTo(1L << 30);
        long lease = 704L << 20;
        try (cc.jumpkick.host.ChildEnv.Tracking t =
                cc.jumpkick.host.ChildEnv.track(getClass().getClassLoader(), p -> {}, lease)) {
            assertThat(cc.jumpkick.host.ChildEnv.toolMemory()).isEqualTo(lease);
            long[] seen = new long[1];
            Thread child = new Thread(() -> seen[0] = cc.jumpkick.host.ChildEnv.toolMemory());
            child.start();
            child.join();
            assertThat(seen[0]).isEqualTo(lease);
        }
        assertThat(cc.jumpkick.host.ChildEnv.toolMemory()).isZero();
    }
}
