// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import java.nio.file.Files;
import java.nio.file.Path;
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

    @Test
    void theRecordingStartsWithoutItsStartUpNote(@TempDir Path dir) throws Exception {
        // A suite defining the probe's own package runs without the probe: the recording alone.
        Path classes = dir.resolve("classes");
        Files.createDirectories(classes.resolve("cc/jumpkick/testrunner/env"));
        List<String> flags = TestReads.start(dir.resolve("run"), dir.resolve("runner.jar"), classes)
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
}
