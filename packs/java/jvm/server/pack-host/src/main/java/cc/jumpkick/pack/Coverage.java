// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.DebugJvm;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.CoverageTools;
import cc.jumpkick.test.CoverageAgent;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;

/**
 * {@code jk test -T} and {@code jk test -U}, as jk's engine runs them. Coverage: every JVM that
 * runs a member's tests carries jk's JaCoCo agent ({@link CoverageAgent}, appending to the
 * member's {@code target/jacoco.exec}), the suites run rather than replay, and a {@code
 * java:coverage} action after them writes JaCoCo's XML and HTML report under {@code
 * target/site/jacoco} with jk's {@link CoverageTools} and reports its line and branch counters
 * as an info diagnostic whose data is jkd's neutral finding (kind {@code coverage}). JaCoCo's agent
 * and CLI resolve through the member's repositories (through jkd), at the release the pack pins.
 * Debug: the test JVM starts with {@link DebugJvm}'s JDWP agent; the run is one JVM.
 */
final class Coverage {

    private Coverage() {}

    static final String KIND = "java:coverage";

    /** JaCoCo's jars by the repositories they were resolved through: another project's may serve others. */
    private static final Map<String, CoverageTools.Jacoco> JACOCO = new ConcurrentHashMap<>();

    /** JaCoCo's jars, resolved once per host through {@code m}'s repositories. */
    static CoverageTools.Jacoco jacoco(Resolutions resolutions, Members.Member m) throws IOException {
        RepoGroup repos = resolutions.repositories(m);
        CoverageTools.Jacoco j = JACOCO.get(repos.processIdentity());
        if (j != null && Files.isRegularFile(j.agentJar()) && Files.isRegularFile(j.cliJar())) return j;
        try {
            j = CoverageTools.resolve(repos);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted resolving JaCoCo", e);
        }
        JACOCO.put(repos.processIdentity(), j);
        return j;
    }

    /** Where the member's coverage data goes: jk's {@code target/jacoco.exec}. */
    static Path exec(Members.Member m) {
        return BuildLayout.of(m.dir(), m.build()).jacocoExec();
    }

    /** The test action's {@code coverage} spec: the agent and the data file. */
    static Map<String, Object> testSpec(Members.Member m, CoverageTools.Jacoco j) {
        return J.obj("agent", j.agentJar().toString(), "exec", exec(m).toString(), "version", j.version());
    }

    /** The flags a test JVM gets for the spec's coverage and debug parts (none without them). */
    static List<String> jvmFlags(Map<String, Object> spec) {
        List<String> out = new ArrayList<>();
        Map<String, Object> cov = J.map(spec, "coverage");
        String agent = J.str(cov, "agent");
        if (agent != null && !agent.isBlank())
            out.add(new CoverageAgent(Path.of(agent), Path.of(J.str(cov, "exec", "jacoco.exec"))).agentArg());
        String debug = J.str(spec, "debug");
        if (debug != null && !debug.isBlank()) out.add(DebugJvm.parse(debug).agentArg());
        return out;
    }

    /** The report action after the member's test actions. */
    static Map<String, Object> reportAction(
            Members.Member m,
            CoverageTools.Jacoco j,
            String compile,
            List<String> tests,
            List<Path> sourceRoots,
            String javaHome,
            String code) {
        BuildLayout layout = BuildLayout.of(m.dir(), m.build());
        Path html = layout.buildDir().resolve("site").resolve("jacoco");
        List<Object> sources = new ArrayList<>();
        for (Path p : sourceRoots) sources.add(p.toString());
        return J.obj(
                "id",
                Planner.prefix(m) + KIND,
                "member",
                m.id(),
                "kind",
                KIND,
                "label",
                "coverage",
                "stage",
                "test",
                "deps",
                new ArrayList<Object>(tests),
                "inputs",
                J.list(J.obj("role", "classes", "action", compile, "output", "classes")),
                "outputs",
                J.list(),
                "cacheable",
                false,
                "key",
                Planner.key(code, "op", "coverage", "jacoco", j.version()),
                "run",
                Quality.worker(J.obj(
                        "op", "coverage",
                        "javaHome", javaHome,
                        "version", j.version(),
                        "agent", j.agentJar().toString(),
                        "cli", j.cliJar().toString(),
                        "exec", exec(m).toString(),
                        "sources", sources,
                        "xml", html.resolve("jacoco.xml").toString(),
                        "html", html.toString(),
                        "name", m.group().isEmpty() ? m.name() : m.group() + ":" + m.name())));
    }

    /** The worker's half: the report, its counters as a finding, then the data file goes. */
    static PackWorkerMain.Outcome report(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path exec = Path.of(J.str(spec, "exec", ""));
        Path xml = Path.of(J.str(spec, "xml", ""));
        Path html = Path.of(J.str(spec, "html", ""));
        List<Path> sources = new ArrayList<>();
        for (String s : J.strs(spec, "sources")) sources.add(Path.of(s));
        CoverageTools.Jacoco j = new CoverageTools.Jacoco(
                J.str(spec, "version", ""), Path.of(J.str(spec, "agent", "")), Path.of(J.str(spec, "cli", "")));
        try {
            CoverageTools.writeReport(
                    Path.of(J.str(spec, "javaHome", "")),
                    j,
                    exec,
                    x.inputs("classes"),
                    sources,
                    xml,
                    html,
                    J.str(spec, "name", ""));
        } catch (IOException e) {
            x.event(
                    "diagnostic",
                    J.obj("diagnostic", J.obj("severity", "error", "code", "coverage", "message", e.getMessage())));
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        } finally {
            Files.deleteIfExists(exec);
        }
        CoverageTools.Counters c = CoverageTools.counters(xml);
        String text = "coverage: jacoco " + j.version() + " · lines " + pct(c.linesCovered(), c.linesMissed())
                + " · branches " + pct(c.branchesCovered(), c.branchesMissed()) + " · " + html.resolve("index.html");
        x.event("label", J.obj("text", text));
        x.event(
                "diagnostic",
                J.obj(
                        "diagnostic",
                        J.obj(
                                "severity",
                                "notice",
                                "code",
                                "coverage",
                                "message",
                                text,
                                "data",
                                J.obj(
                                        "kind", "coverage",
                                        "covered", c.linesCovered(),
                                        "missed", c.linesMissed(),
                                        "branchesCovered", c.branchesCovered(),
                                        "branchesMissed", c.branchesMissed(),
                                        "report", xml.toString()))));
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    /** jk's percentage: one decimal, 100.0% when there is nothing to count. */
    static String pct(long covered, long missed) {
        long total = covered + missed;
        double v = total == 0 ? 100.0 : 100.0 * covered / total;
        return String.format(Locale.ROOT, "%.1f%%", v);
    }
}
