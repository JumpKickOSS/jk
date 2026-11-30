// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.test.SuiteEnvReads;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class CaseRunTest {

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            nullValues = "-",
            value = {
                "[engine:junit-jupiter]/[class:a.FooTest]/[method:adds()]|-|a.FooTest|adds()",
                "[engine:junit-jupiter]/[class:a.FooTest]/[nested-class:Inner]/[method:x()]|-|a.FooTest,Inner|x()",
                "[engine:junit-jupiter]/[class:a.P]/[test-template:p(int)]/[test-template-invocation:#2]|[2] 7|a.P,p(int)|[2] 7",
                "[engine:junit-jupiter]/[class:a.FooTest]|-|a.FooTest|-",
            })
    void uniqueIdIsAContainerPathAndACase(String uniqueId, String display, String container, String leaf) {
        Map<String, Object> id = CaseRun.testId(uniqueId, display);
        assertThat(id).isNotNull();
        assertThat(id.get("container")).isEqualTo(List.of(container.split(",")));
        assertThat(id.get("case")).isEqualTo(leaf); // a container on its own has no case
    }

    private static final Map<String, String> CALLER = Map.of(
            "PATH",
            "/usr/bin",
            "SPRING_PROFILE",
            "dev",
            "MY_APP_URL",
            "http://x",
            "OTHER",
            "1",
            "JAVA_TOOL_OPTIONS",
            "-Duser.home=/private");

    @Test
    void aTestJvmGetsTheCallersWholeEnvironmentByDefault() {
        assertThat(CaseRun.callerEnv(CALLER, SuiteEnvReads.Policy.NONE)).isEqualTo(CALLER);
    }

    @Test
    void aScopeKeepsOfTheCallersOnlyTheNamesItMatchesBesidesTheAllowList() {
        var scoped = new SuiteEnvReads.Policy(false, List.of("SPRING_*"), Set.of("MY_APP_URL"));
        assertThat(CaseRun.callerEnv(CALLER, scoped))
                .containsOnlyKeys("PATH", "SPRING_PROFILE", "MY_APP_URL", "JAVA_TOOL_OPTIONS");
    }

    @Test
    void aStrictModuleGetsTheAllowListAndItsDeclaredNamesAlone() {
        var strict = new SuiteEnvReads.Policy(true, List.of("SPRING_*"), Set.of("MY_APP_URL"));
        assertThat(CaseRun.callerEnv(CALLER, strict)).containsOnlyKeys("PATH", "MY_APP_URL", "JAVA_TOOL_OPTIONS");
    }

    @Test
    void thePolicyRidesTheSpec() {
        var p = CaseRun.policy(J.obj("strict", true, "scope", List.of("A_*"), "declared", List.of("B")));
        assertThat(p.strict()).isTrue();
        assertThat(p.scope()).containsExactly("A_*");
        assertThat(p.held("B")).isTrue();
        assertThat(CaseRun.policy(J.obj())).isEqualTo(SuiteEnvReads.Policy.NONE);
    }

    @Test
    void eachJvmOfASplitSuiteGetsItsOwnTempRootStateAndOnRequestHome() {
        Map<String, String> base = new LinkedHashMap<>();
        base.put("JK_HOME", "/h");
        base.put("JK_STATE_DIR", "/h/state");
        base.put("GIT_CONFIG_GLOBAL", "/h/gitconfig");
        base.put("JK_STORE_DIR", "/h/store");
        Map<String, String> w = CaseRun.workerEnv(base, 2, Path.of("/t/w2"), true);
        assertThat(w)
                .containsEntry("TMPDIR", "/t/w2")
                .containsEntry("TMP", "/t/w2")
                .containsEntry("JK_STATE_DIR", Path.of("/h/state/w2").toString())
                .containsEntry("JK_HOME", Path.of("/h/w2").toString())
                .containsEntry("GIT_CONFIG_GLOBAL", Path.of("/h/w2/gitconfig").toString())
                .containsEntry("JK_STORE_DIR", "/h/store");
        assertThat(CaseRun.workerEnv(base, 2, Path.of("/t/w2"), false)).containsEntry("JK_HOME", "/h");
    }

    /** The runner's class filter: a class name matches as TestRunner.classNamePattern reads it. */
    private static boolean runs(List<String> runnerArgs, String cls) {
        for (String a : runnerArgs) {
            if (a.startsWith("--filter=")) {
                String f = a.substring("--filter=".length()).trim();
                String p = f.startsWith("^") || f.endsWith("$") ? f : ".*" + f + ".*";
                return Pattern.matches(p, cls);
            }
        }
        return true;
    }

    @Test
    void settledClassesAndTheirNestedClassesAreLeftOutOfTheFilter() {
        List<String> plain =
                RunnerArgs.withoutClasses(List.of("--include-tags=fast"), List.of("a.FooTest", "a.Bar$Test"));
        assertThat(plain).contains("--include-tags=fast");
        assertThat(runs(plain, "a.FooTest")).isFalse();
        assertThat(runs(plain, "a.FooTest$Inner")).isFalse();
        assertThat(runs(plain, "a.Bar$Test")).isFalse();
        assertThat(runs(plain, "a.FooTests")).isTrue();
        assertThat(runs(plain, "b.OtherTest")).isTrue();
        // A selection's own filter still holds: a substring, or an anchored pattern as it is.
        List<String> sub = RunnerArgs.withoutClasses(List.of("--filter=Foo"), List.of("a.FooTest"));
        assertThat(runs(sub, "a.FooTest")).isFalse();
        assertThat(runs(sub, "a.FooOtherTest")).isTrue();
        assertThat(runs(sub, "b.OtherTest")).isFalse();
        List<String> anchored = RunnerArgs.withoutClasses(List.of("--filter=^a\\..*Test$"), List.of("a.FooTest"));
        assertThat(runs(anchored, "a.BarTest")).isTrue();
        assertThat(runs(anchored, "a.FooTest")).isFalse();
        assertThat(runs(anchored, "b.BarTest")).isFalse();
        assertThat(RunnerArgs.withoutClasses(List.of("--filter=x"), List.of())).containsExactly("--filter=x");
    }

    @Test
    void aSelectionOfMethodsLeavesNoClassOut() {
        assertThat(RunnerArgs.leavable(List.of("--method=a.FooTest#adds"))).isFalse();
        assertThat(RunnerArgs.leavable(List.of("--filter=Foo", "--exclude-tags=slow")))
                .isTrue();
    }

    @Test
    void aDataDrivenFeatureWithIterationsIsTheirContainerNotACase() {
        String feature = "[engine:spock]/[spec:DataDrivenSpec]/[feature:$spock_feature_0_0]";
        Set<String> parents = Set.of(feature);
        assertThat(CaseRun.containerOfCases("CONTAINER_AND_TEST", "finished", "SUCCESSFUL", feature, parents))
                .isTrue();
        assertThat(CaseRun.containerOfCases("CONTAINER_AND_TEST", "finished", "FAILED", feature, parents))
                .as("a feature that fails itself is reported")
                .isFalse();
        assertThat(CaseRun.containerOfCases("CONTAINER_AND_TEST", "finished", "SUCCESSFUL", feature, Set.of()))
                .as("one with no case under it is a case")
                .isFalse();
        assertThat(CaseRun.containerOfCases("TEST", "finished", "SUCCESSFUL", feature, parents))
                .isFalse();
    }
}
