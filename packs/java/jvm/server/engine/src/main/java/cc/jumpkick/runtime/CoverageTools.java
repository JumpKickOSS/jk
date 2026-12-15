// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.engine.plugin.WorkerContainment;
import cc.jumpkick.host.DomXml;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.Processes;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.w3c.dom.Element;

/**
 * JaCoCo for a coverage run: the agent a suite JVM starts with and the command-line tool that turns
 * its execution data into the XML the {@code coverage.*} guard measures and the results file read,
 * and the HTML report beside it. Both come from the
 * project's repositories at the newest stable JaCoCo — coverage is an inventory, not a build input,
 * so the version is not a lock's business — and live in the CAS like any other fetched artifact.
 */
public final class CoverageTools {

    /** How long one JaCoCo report may take before it is killed. */
    private static final Duration REPORT_TIMEOUT = Duration.ofMinutes(30);

    /** The agent and the CLI of one JaCoCo release. */
    public record Jacoco(String version, Path agentJar, Path cliJar) {}

    private static final String GROUP = "org.jacoco";
    private static final String AGENT = "org.jacoco.agent";
    private static final String CLI = "org.jacoco.cli";

    private CoverageTools() {}

    static Jacoco resolve(JkBuild project, Cas cas) throws IOException, InterruptedException {
        return resolve(RepoGroupBuilder.buildFor(project, null, cas));
    }

    /** {@link #resolve(JkBuild, Cas)} through {@code repos} (the jkd pack's, which fetch through jkd). */
    public static Jacoco resolve(RepoGroup repos) throws IOException, InterruptedException {
        Coordinate agent =
                PluginBuild.resolveCoordinate(repos, GROUP + ":" + AGENT + ":latest:runtime", note -> Log.warn(note));
        Coordinate cli = new Coordinate(GROUP, CLI, agent.version(), "nodeps", "jar");
        return new Jacoco(agent.version(), fetch(repos, agent), fetch(repos, cli));
    }

    private static Path fetch(RepoGroup repos, Coordinate coord) throws IOException, InterruptedException {
        return repos.tryFetchArtifact(coord)
                .orElseThrow(
                        () -> new IOException("coverage needs JaCoCo: cannot fetch " + coord + " from any repository"))
                .fetched()
                .cachePath();
    }

    /** Whole-report {@code LINE} and {@code BRANCH} counters read off a JaCoCo XML report. */
    public record Counters(long linesCovered, long linesMissed, long branchesCovered, long branchesMissed) {
        static final Counters NONE = new Counters(0, 0, 0, 0);
    }

    /**
     * {@code java -jar org.jacoco.cli report <exec> --classfiles … --sourcefiles … --xml <out> --html
     * <dir>}: the report over every class directory that exists, with the source roots that exist so
     * the HTML shows lines. A module without a source root for a language it compiled is common;
     * the counters the guard and the results file read do not need sources.
     */
    static List<String> reportCommand(
            Path javaHome,
            Path cliJar,
            Path exec,
            List<Path> classDirs,
            List<Path> sourceDirs,
            Path xml,
            Path html,
            String name) {
        List<String> cmd = new ArrayList<>();
        cmd.add(JdkFingerprint.java(javaHome).toString());
        cmd.add("-jar");
        cmd.add(cliJar.toString());
        cmd.add("report");
        cmd.add(exec.toString());
        for (Path dir : classDirs) {
            if (!Files.isDirectory(dir)) continue;
            cmd.add("--classfiles");
            cmd.add(dir.toString());
        }
        for (Path dir : sourceDirs) {
            if (!Files.isDirectory(dir)) continue;
            cmd.add("--sourcefiles");
            cmd.add(dir.toString());
        }
        cmd.add("--xml");
        cmd.add(xml.toString());
        cmd.add("--html");
        cmd.add(html.toString());
        cmd.add("--name");
        cmd.add(name);
        return cmd;
    }

    /**
     * Write {@code xml} and the HTML report under {@code html} from {@code exec}; the tool's own
     * output is the failure message when it exits non-zero.
     */
    public static void writeReport(
            Path javaHome,
            Jacoco tools,
            Path exec,
            List<Path> classDirs,
            List<Path> sourceDirs,
            Path xml,
            Path html,
            String name)
            throws IOException, InterruptedException {
        if (!Files.isRegularFile(exec)) {
            throw new IOException("no coverage data at " + exec + "; no test JVM ran with the coverage agent");
        }
        Files.createDirectories(xml.toAbsolutePath().getParent());
        Files.createDirectories(html);
        ProcessBuilder pb = JavaHomes.underJdk(
                        new ProcessBuilder(
                                reportCommand(javaHome, tools.cliJar(), exec, classDirs, sourceDirs, xml, html, name)),
                        javaHome)
                .redirectErrorStream(true);
        Process process = JobWorkers.start(pb);
        Processes.Captured c = Processes.capture(pb, process, REPORT_TIMEOUT);
        int exit = c.exit();
        String output = c.timedOut() ? "timed out after " + REPORT_TIMEOUT.toMinutes() + " minutes" : c.output();
        if (exit != 0 || !Files.isRegularFile(xml)) {
            throw new IOException("jacoco report "
                    + WorkerContainment.failure(process.pid(), exit, "exited " + exit)
                    + " for "
                    + name
                    + ":\n"
                    + output.strip());
        }
    }

    /**
     * The report-level counters of a JaCoCo XML report: the {@code <counter>} children of
     * {@code <report>}. A kind the report lacks (a resources-only module has no BRANCH row) reads
     * as zero covered, zero missed.
     */
    public static Counters counters(Path xml) throws IOException {
        // JaCoCo writes a DOCTYPE naming its report DTD; the hardened parser refuses any DOCTYPE.
        String text = Files.readString(xml).replaceFirst("<!DOCTYPE[^>]*>", "");
        Element root = DomXml.parse(text).getDocumentElement();
        long lc = 0, lm = 0, bc = 0, bm = 0;
        for (Element c : DomXml.childElements(root, "counter")) {
            long missed = Long.parseLong(c.getAttribute("missed"));
            long covered = Long.parseLong(c.getAttribute("covered"));
            switch (c.getAttribute("type")) {
                case "LINE" -> {
                    lc = covered;
                    lm = missed;
                }
                case "BRANCH" -> {
                    bc = covered;
                    bm = missed;
                }
                default -> {}
            }
        }
        return new Counters(lc, lm, bc, bm);
    }
}
