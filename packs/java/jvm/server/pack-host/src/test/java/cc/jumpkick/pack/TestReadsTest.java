// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import cc.jumpkick.testrunner.env.SocketPeers;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestReadsTest {

    @Test
    void theTestJvmGetsTheCallersValuesOfWhatItIsKeyedOnThenWhatJkFixes() {
        Map<String, String> env = CaseRun.childEnv(
                Map.of("PATH", "/bin", "STALE", "daemon's", "KEPT", "worker's", "TZ", "Europe/Paris"),
                Map.of("FOO", "caller's"),
                List.of("FOO", "STALE"),
                Map.of("TZ", "UTC", "JK_HOME", "/sandbox/home"),
                Path.of("/jdks/21"));
        assertThat(env)
                .containsEntry("FOO", "caller's")
                .doesNotContainKey("STALE") // keyed as unset: the caller has none
                .containsEntry("KEPT", "worker's")
                .containsEntry("TZ", "UTC")
                .containsEntry("JK_HOME", "/sandbox/home")
                .containsEntry("JAVA_HOME", "/jdks/21")
                .containsEntry("PATH", "/bin");
    }

    /** One of jk's credentials passes when it is keyed or fixed by name, and is named to what the tests start. */
    @Test
    void aCredentialReachesTheTestJvmOnlyWhenListed() {
        Map<String, String> env = CaseRun.childEnv(
                Map.of("JK_REPO_A_TOKEN", "a", "JK_REPO_B_TOKEN", "b", "JK_ENV_FORWARDED", "JK_REPO_B_TOKEN"),
                Map.of("JK_REPO_A_TOKEN", "a"),
                List.of("JK_REPO_A_TOKEN"),
                Map.of("JK_REPO_C_PASSWORD", "c"),
                Path.of("/jdks/21"));
        assertThat(env)
                .containsEntry("JK_REPO_A_TOKEN", "a")
                .containsEntry("JK_REPO_C_PASSWORD", "c")
                .containsEntry("JK_ENV_FORWARDED", "JK_REPO_A_TOKEN,JK_REPO_C_PASSWORD")
                .doesNotContainKey("JK_REPO_B_TOKEN");
    }

    @Test
    void theProbesLookupsNameWhatWasReadLessWhatJkFixes(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("101.lookups"),
                "t.A\tt.A\tFOO\tset\nt.A\tt.A\tTZ\tset\nt.B\tlib.X\tBAR\tunset\nt.B\tlib.X\tSSH_CLIENT\tset\n");
        Files.writeString(dir.resolve("102.lookups"), "");
        SuiteEnvReads.Record r = TestReads.envReads(dir, Set.of("TZ"));
        assertThat(r.names()).containsExactlyInAnyOrder("FOO", "BAR");
        assertThat(r.listed()).isFalse();

        Files.writeString(dir.resolve("103.lookups"), "t.C\tlib.Y\t*\tset\n");
        assertThat(TestReads.envReads(dir, Set.of()).listed()).isTrue();
    }

    @Test
    void aRunReportsWhatItReadBeyondItsKeyForJkdToKeyItsResultOver(@TempDir Path ws) throws Exception {
        Path module = ws.resolve("app");
        Files.createDirectories(module.resolve("src/test/data"));
        Files.writeString(module.resolve("jk.toml"), "name = \"app\"\n");
        Path data = module.resolve("src/test/data/name.txt");
        Path top = module.resolve("notes.txt");
        Map<String, Object> spec = Map.of(
                "envPolicy", Map.of("strict", false, "scope", List.of("E2E_*"), "declared", List.of()),
                "callerEnv", List.of("E2E_FORWARDED"));
        var env = new SuiteEnvReads.Record(Set.of("E2E_READ", "E2E_FORWARDED", "OUT_OF_SCOPE"), false, false);
        Map<String, Object> r = TestReads.reported(env, Set.of(data, top), ws, spec, List.of(), null);
        assertThat(r).isNotNull();
        // Keyed already (forwarded) and out of the scope's sight: not reported.
        assertThat(r.get("env")).isEqualTo(List.of("E2E_READ"));
        assertThat(r.get("files")).isEqualTo(List.of(top.toString(), data.toString()));
        // A module directory's listing leaves its build output out.
        assertThat(r.get("dirs"))
                .isEqualTo(List.of(
                        Map.of("path", module.toString(), "except", List.of("target")),
                        Map.of("path", data.getParent().toString())));
        assertThat(r).doesNotContainKey("material");

        var listed = new SuiteEnvReads.Record(Set.of(), true, false);
        assertThat(TestReads.reported(listed, Set.of(), ws, Map.of(), List.of(), null))
                .isEqualTo(Map.of("material", List.of(TestInputs.ENV_NAMES)));
        assertThat(TestReads.reported(SuiteEnvReads.Record.NONE, Set.of(), ws, Map.of(), List.of(), null))
                .isNull();
    }

    @Test
    void theFixedEnvironmentNamesTheCallersVariablesItTook(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [test]
                env = ["FROM_FILE", "CALLERS", { URL = "db://${CI_X}:${env:CI_Y}@${target}/${module}", MODE = "fast" }]
                """);
        JkBuild b = JkBuildParser.parse(dir.resolve("jk.toml"));
        Map<String, String> shell = Map.of("HOME", "/home/someone", "LANG", "C.UTF-8", "CALLERS", "v");
        // CALLERS is an env input of its own, so jk fixes no value for it; LANG is jk's own, though
        // the caller's reads the same.
        Map<String, Object> fixed =
                Map.of("FROM_FILE", "x", "URL", "db://a:b@/t/m", "MODE", "fast", "LANG", "C.UTF-8", "HOME", "/sandbox");
        assertThat(RequestShell.where(shell, () -> TestInputs.taken(b, fixed)))
                .containsExactly("CI_X", "CI_Y", "FROM_FILE");

        Map<String, Object> key = Planner.tookEnv(
                Planner.key("sha256:c0de", "env", "URL=db", "network", "false"), "env", Set.of("CI_Y", "CI_X"));
        assertThat(J.maps(key, "material"))
                .contains(
                        Map.of("name", "env", "value", "URL=db", "env", List.of("CI_X", "CI_Y")),
                        Map.of("name", "network", "value", "false"));
    }

    @Test
    void aFileUnderTheBuildOutputReadAndThenWrittenKeepsTheRunUncached(@TempDir Path ws) {
        Path out = ws.resolve("target");
        Path state = out.resolve("state.txt");
        Path input = out.resolve("data.txt");
        Path source = ws.resolve("notes.txt");
        // Read and then written: the next run reads what this one wrote.
        assertThat(TestReads.readThenWritten(Set.of(state, input), Map.of(state, 5L), out))
                .contains(state.toString());
        // Read only, or written but outside the output (the workspace rule makes it an input): keyed.
        assertThat(TestReads.readThenWritten(Set.of(input, source), Map.of(source, 5L), out))
                .isNull();
    }

    @Test
    void aRunThatStartedAProgramReportsItsFileAndEveryNameTheProgramSaw(@TempDir Path ws) {
        Map<String, Object> spec = Map.of(
                "envPolicy", Map.of("strict", false, "scope", List.of(), "declared", List.of()),
                "callerEnv", List.of("JAVA_TOOL_OPTIONS"));
        var whole = new SuiteEnvReads.Record(Set.of("APP_MODE"), false, true);
        List<String> names = TestInputs.wholeNames(
                Set.of("APP_MODE", "PATH", "HOME", "OLDPWD", "JAVA_HOME", "TZ", "JAVA_TOOL_OPTIONS"),
                SuiteEnvReads.Policy.NONE,
                Set.of("HOME", "TZ"));
        // jk fixes HOME and TZ, JAVA_HOME is the JDK's, OLDPWD moves between terminals.
        assertThat(names).containsExactly("APP_MODE", "JAVA_TOOL_OPTIONS", "PATH");
        Path ldconfig = Path.of("/sbin/ldconfig");
        Map<String, Object> r = TestReads.reported(whole, Set.of(), ws, spec, List.of(ldconfig), names);
        assertThat(r).isNotNull();
        // JAVA_TOOL_OPTIONS is keyed already, as an input of the action.
        assertThat(r.get("env")).isEqualTo(List.of("APP_MODE", "PATH"));
        assertThat(r.get("files")).isEqualTo(List.of(ldconfig.toString()));
        assertThat(r.get("material")).isEqualTo(List.of(TestInputs.ENV_ALL_NAMES));
    }

    @Test
    void aSuiteThatReachesOutOrStartsAProgramJkCannotIdentifyIsNotCached() {
        var none = SuiteReads.Discovered.NONE;
        assertThat(TestInputs.uncacheable(none, false)).isNull();
        // A program jk can identify keys the result instead (TestProgramsTest).
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of("/sbin/ldconfig"), Set.of()), false))
                .isNull();
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of("bin/tool"), Set.of()), false))
                .contains("bin/tool")
                .contains("cannot identify");
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of(), Set.of("example.com")), false))
                .contains("example.com");
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of(), Set.of("example.com")), true))
                .isNull();
    }

    /** A JVM whose sockets could not be watched may have reached anything, so its suite is not cached. */
    @Test
    void thePeersTheProbeSawAreHostsUnlessTheyAreThisOne(@TempDir Path dir) throws Exception {
        assertThat(TestReads.peers(dir.resolve("none"))).isEmpty();
        Files.writeString(dir.resolve("101.peers"), "localhost\t127.0.0.1\nrepo.example\t192.0.2.7\n");
        Files.writeString(dir.resolve("102.peers"), "");
        assertThat(TestReads.peers(dir)).containsExactly("repo.example");
        Files.writeString(dir.resolve("103.peers"), SocketPeers.UNWATCHED + "\n");
        assertThat(TestReads.peers(dir)).containsExactly(SocketPeers.UNWATCHED, "repo.example");
    }

    @Test
    void theRecordingStartsWithoutItsStartUpNote(@TempDir Path dir) throws Exception {
        // A suite defining the probe's own package runs without the probe: the recording alone.
        Path classes = dir.resolve("classes");
        Files.createDirectories(classes.resolve("cc/jumpkick/testrunner/env"));
        List<String> flags = TestReads.start(dir.resolve("run"), dir.resolve("runner.jar"), classes, 25)
                .flags();
        assertThat(flags).hasSize(2);
        assertThat(flags.get(0)).startsWith("-XX:StartFlightRecording=");
        assertThat(flags.get(1)).isEqualTo("-Xlog:jfr+startup=error");
    }

    @Test
    void aDriverReadsAsManyRecordingsAtOnceAsItsHeapHolds() {
        long mib = 1L << 20;
        assertThat(TestReads.readPermits(115 * mib)).isEqualTo(1);
        assertThat(TestReads.readPermits(64 * mib + 3 * SuiteReads.READ_PEAK_BYTES))
                .isEqualTo(3);
        assertThat(TestReads.readPermits(8L << 30)).isEqualTo(8);
    }

    /**
     * What a plan reads of a suite's record is kept apart from it, and written only when it
     * changes: nothing for a suite that started no program and reached no other host (its first run
     * leaves the plan standing), the programs and hosts when it did, removed when it no longer does.
     */
    @Test
    void thePlansPartOfTheRecordIsWrittenOnlyWhenItChanges(@TempDir Path dir) throws Exception {
        Path reads = dir.resolve("suite-reads").resolve("test-inputs-x");
        Path reach = TestInputs.reachFile(reads);
        SuiteReads.Discovered quiet =
                SuiteReads.Discovered.NONE.with(Set.of(dir.resolve("data.txt")), Set.of(), Set.of());
        TestInputs.saveReach(reads, dir, quiet);
        assertThat(reach).doesNotExist();
        assertThat(TestInputs.loadReach(reads, dir)).isEqualTo(SuiteReads.Discovered.NONE);

        SuiteReads.Discovered online = quiet.with(Set.of(), Set.of(), Set.of("example.com"));
        TestInputs.saveReach(reads, dir, online);
        assertThat(TestInputs.loadReach(reads, dir).hosts()).containsExactly("example.com");
        assertThat(TestInputs.loadReach(reads, dir).files()).isEmpty();
        var stamp = Files.getLastModifiedTime(reach);
        Files.setLastModifiedTime(reach, FileTime.fromMillis(stamp.toMillis() - 60_000));
        stamp = Files.getLastModifiedTime(reach);
        TestInputs.saveReach(reads, dir, online.with(Set.of(dir.resolve("more.txt")), Set.of(), Set.of()));
        assertThat(Files.getLastModifiedTime(reach))
                .as("another file read rewrites nothing a plan reads")
                .isEqualTo(stamp);

        TestInputs.saveReach(reads, dir, quiet);
        assertThat(reach).doesNotExist();
    }

    /** A run that split as planned records no split the plan had not: only a split that differs, or one already kept. */
    @Test
    void aSplitAsPlannedIsNotRecordedAnew(@TempDir Path dir) throws Exception {
        Path split = dir.resolve("test-inputs-x.split");
        TestJvms.recordSplit(split, 1, 1);
        assertThat(split).doesNotExist();
        TestJvms.recordSplit(split, 3, 1);
        assertThat(TestJvms.readSplit(split)).isEqualTo(3);
        TestJvms.recordSplit(split, 2, 2);
        assertThat(TestJvms.readSplit(split))
                .as("a kept split follows the runs")
                .isEqualTo(2);
    }
}
