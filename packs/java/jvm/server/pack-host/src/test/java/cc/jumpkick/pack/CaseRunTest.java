// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.test.SuiteEnvReads;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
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
                "[engine:junit-vintage]/[runner:a.P]/[test:%5Bp%5D%5B1%5D]/[test:odd%5Bp%5D(a.P)]|odd[p]|a.P,[p][1]|odd[p]",
            })
    void uniqueIdIsAContainerPathAndACase(String uniqueId, String display, String container, String leaf) {
        Map<String, Object> id = CaseRun.testId(uniqueId, display);
        assertThat(id).isNotNull();
        assertThat(id.get("container")).isEqualTo(List.of(container.split(",")));
        assertThat(id.get("case")).isEqualTo(leaf); // a container on its own has no case
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            nullValues = "-",
            value = {
                "[engine:junit-jupiter]/[class:a.P]/[test-template:p(int)]/[test-template-invocation:#2]|a.P|p",
                "[engine:junit-jupiter]/[class:a.P]/[nested-class:In]/[test-factory:d()]/[dynamic-container:#1]/[dynamic-test:#2]|a.P|d",
                "[engine:junit-jupiter]/[class:a.P]/[test-template:a, b(int)]/[test-template-invocation:#2]|a.P|-",
            })
    void anInvocationIsSelectedByItsMethod(String uniqueId, String container, String method) {
        Map<String, Object> selector = CaseIds.selector(uniqueId, null);
        assertThat(selector).isNotNull();
        assertThat(selector.get("container")).isEqualTo(container);
        assertThat(selector.get("case")).isEqualTo(method);
    }

    @Test
    void aPlainTestIsSelectedByItsContainer() {
        assertThat(CaseIds.selector("[engine:junit-jupiter]/[class:a.FooTest]/[method:adds()]", null))
                .isNull();
        assertThat(CaseIds.selector("[engine:spock]/[spec:a.S]/[feature:$spock_feature_0_0]/[iteration:0]", null))
                .isNull();
    }

    @Test
    void anotherEnginesTestIsSelectedAsItsRunnerSays() {
        String iteration = "[engine:spock]/[spec:a.S]/[feature:$spock_feature_0_0]/[iteration:0]";
        assertThat(CaseIds.selector(iteration, "sums"))
                .containsEntry("container", "a.S")
                .containsEntry("case", "sums");
        assertThat(CaseIds.selector("[engine:kotest]/[spec:a.K]/[test:adds]", ""))
                .containsEntry("container", "a.K")
                .doesNotContainEntry("case", "");
        // Cucumber's scenarios are in feature files, which no selection names.
        assertThat(CaseIds.selector("[engine:cucumber]/[feature:classpath%3Afeat%2Fa.feature]/[scenario:5]", ""))
                .isEmpty();
        assertThat(CaseIds.selector(
                        "[engine:junit-platform-suite]/[suite:a.Run]/[engine:cucumber]/[feature:classpath%3Aa.feature]",
                        ""))
                .containsEntry("container", "a.Run");
    }

    /** Cucumber's JUnit 4 runner numbers its features and scenarios by objects, which Vintage writes as bytes. */
    @Test
    void aCucumberScenarioOfJUnit4IsReportedByItsTitles() {
        String feature = "[engine:junit-vintage]/[runner:a.RunTest]/[test:rO0ABXNyAA%2Fx]";
        CaseIds.Titles titles = new CaseIds.Titles();
        titles.started(feature, "Belly");
        assertThat(CaseRun.testId(titles.titled(feature + "/[test:rO0ABXNyABQ%2B]"), "few"))
                .containsEntry("container", List.of("a.RunTest", "Belly"))
                .containsEntry("case", "few");
    }

    @Test
    void anIterationIsReportedUnderItsFeaturesTitle() {
        String feature = "[engine:spock]/[spec:a.S]/[feature:$spock_feature_0_0]";
        String iteration = feature + "/[iteration:0]";
        CaseIds.Titles titles = new CaseIds.Titles();
        titles.started("[engine:junit-jupiter]/[class:a.F]/[method:x()]", "x()");
        titles.started(feature, "sum of #a [and] #b");

        assertThat(CaseRun.testId(titles.titled(iteration), "sum of 1 and 2"))
                .containsEntry("container", List.of("a.S", "sum of #a [and] #b"))
                .containsEntry("case", "sum of 1 and 2");
        titles.ended(feature);
        assertThat(titles.titled(iteration)).isEqualTo(iteration);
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
    void eachJvmOfASplitSuiteGetsItsOwnTempRootAndState() {
        Map<String, String> base = new LinkedHashMap<>();
        base.put("JK_HOME", "/h");
        base.put("JK_STATE_DIR", "/h/state");
        base.put("JK_STORE_DIR", "/h/store");
        Map<String, String> w = TestJvms.workerEnv(base, 2, Path.of("/t/w2"));
        assertThat(w)
                .containsEntry("TMPDIR", "/t/w2")
                .containsEntry("TMP", "/t/w2")
                .containsEntry("JK_STATE_DIR", Path.of("/h/state/w2").toString())
                .containsEntry("JK_HOME", "/h")
                .containsEntry("JK_STORE_DIR", "/h/store");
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
        assertThat(CaseIds.containerOfCases("CONTAINER_AND_TEST", "finished", "SUCCESSFUL", feature, parents))
                .isTrue();
        assertThat(CaseIds.containerOfCases("CONTAINER_AND_TEST", "finished", "FAILED", feature, parents))
                .as("a feature that fails itself is reported")
                .isFalse();
        assertThat(CaseIds.containerOfCases("CONTAINER_AND_TEST", "finished", "SUCCESSFUL", feature, Set.of()))
                .as("one with no case under it is a case")
                .isFalse();
        assertThat(CaseIds.containerOfCases("TEST", "finished", "SUCCESSFUL", feature, parents))
                .isFalse();
    }

    /** The unique-id segments read without a regex are what the regex found, odd ids included. */
    @Test
    void aUniqueIdsSegmentsAreWhatThePatternFound() {
        Pattern segment = Pattern.compile("\\[([^:\\]]+):([^\\]]*)\\]");
        for (String id : List.of(
                "[engine:junit-jupiter]/[class:a.B]/[method:m()]",
                "[engine:junit-vintage]/[runner:a.B]/[test:a.C]/[test:m%5B0%5D(a.C)]",
                "[engine:junit-jupiter]/[class:a.B]/[nested-class:C]/[test-template:p(int)]/[test-template-invocation:#3]",
                "[engine:spock]/[spec:a.BSpec]/[feature:$spock_feature_0_0]",
                "[]/[:x]/[a]/[b:]/[c:d:e]/[[f:g]/[h:i",
                "no segment at all",
                "[a:b][c:d]x[e:f]",
                "")) {
            List<String> want = new ArrayList<>();
            Matcher m = segment.matcher(id);
            while (m.find()) {
                want.add(m.group(1));
                want.add(m.group(2));
            }
            assertThat(CaseIds.segments(id)).as(id).isEqualTo(want);
        }
    }

    /**
     * The parents of reported cases are held while open: a suite of a million cases under a
     * hundred thousand containers holds the few open at once, not every one (guava's host heap),
     * and a data-driven feature is still the container of its iterations.
     */
    @Test
    void theParentsOfCasesAreHeldOnlyWhileTheyAreOpen() {
        CaseIds.Parents parents = new CaseIds.Parents();
        for (int c = 0; c < 10_000; c++) {
            String container = "[engine:junit-vintage]/[runner:a.B]/[test:suite " + c + "]";
            for (int t = 0; t < 3; t++) parents.caseUnder(container);
            assertThat(parents.ended("CONTAINER", "finished", "SUCCESSFUL", container))
                    .isFalse();
        }
        assertThat(parents.size()).isZero();
        String feature = "[engine:spock]/[spec:a.S]/[feature:f]";
        parents.caseUnder(feature);
        assertThat(parents.ended("CONTAINER_AND_TEST", "finished", "SUCCESSFUL", feature))
                .isTrue();
        assertThat(parents.size()).isZero();
        assertThat(parents.ended("CONTAINER_AND_TEST", "finished", "SUCCESSFUL", feature))
                .isFalse();
    }
}
