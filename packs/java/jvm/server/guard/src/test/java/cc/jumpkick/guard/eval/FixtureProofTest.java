// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A fixture is evidence only when it is run: its Bad files break the rule, its Ok files do not. */
class FixtureProofTest {

    private static final String BAN = """
            [guards.r]
            kind       = "forbid"
            signatures = ["org.acme.Lib#call()"]
            instead    = "Ours"
            why        = "w"
            fixture    = "guard-fixtures/r"
            """;

    private static final String TEXT = """
            [guards.r]
            kind    = "text"
            pattern = "TODO"
            instead = "TODO(<owner>)"
            why     = "w"
            fixture = "guard-fixtures/r"
            """;

    private static LoadResult rules(Path root, String toml, Map<String, String> fixture) throws IOException {
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), toml);
        for (var f : fixture.entrySet()) {
            Path file = root.resolve("guard-fixtures/r").resolve(f.getKey());
            Files.createDirectories(file.getParent());
            Files.writeString(file, f.getValue());
        }
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        return load;
    }

    private static FixtureProof proof(Path root, String toml, Map<String, String> fixture) throws IOException {
        Rule rule = rules(root, toml, fixture).rules().rule("r").orElseThrow();
        return FixtureProof.of(root, rule, List.of());
    }

    private static final String LIB = "package org.acme; public class Lib { public static void call() {} }";
    private static final String CALLS = "class Bad { void f() { org.acme.Lib.call(); } }";

    @Test
    void a_bytecode_fixture_is_compiled_with_its_stubs_and_judged(@TempDir Path root) throws Exception {
        FixtureProof good = proof(
                root, BAN, Map.of("Bad.java", CALLS, "Ok.java", "class Ok { void f() {} }", "org/acme/Lib.java", LIB));
        assertThat(good.problem()).isNull();
        assertThat(good.unresolved()).isEmpty();
    }

    @Test
    void a_fixture_whose_bad_file_breaks_nothing_proves_nothing(@TempDir Path root) throws Exception {
        assertThat(proof(root, BAN, Map.of("Bad.java", "class Bad {}", "org/acme/Lib.java", LIB))
                        .problem())
                .contains("Bad files break nothing");
    }

    @Test
    void a_fixture_whose_ok_file_breaks_the_rule_proves_nothing(@TempDir Path root) throws Exception {
        assertThat(proof(
                                root,
                                BAN,
                                Map.of(
                                        "Bad.java",
                                        CALLS,
                                        "Ok.java",
                                        CALLS.replace("Bad", "Ok"),
                                        "org/acme/Lib.java",
                                        LIB))
                        .problem())
                .contains("Ok files break the rule");
    }

    @Test
    void a_fixture_that_does_not_compile_or_is_not_there_says_so(@TempDir Path root) throws Exception {
        assertThat(proof(root, BAN, Map.of("Bad.java", CALLS)).problem()).contains("does not compile");
        assertThat(proof(root, BAN.replace("fixtures/r", "fixtures/none"), Map.of())
                        .problem())
                .contains("no Bad file");
    }

    @Test
    void a_text_rule_s_fixture_is_read_as_text(@TempDir Path root) throws Exception {
        assertThat(proof(root, TEXT, Map.of("Bad.java", "class B { int TODO; }\n", "Ok.java", "class B {}\n"))
                        .problem())
                .isNull();
        assertThat(proof(root, TEXT, Map.of("Bad.java", "class B {}\n")).problem())
                .contains("break nothing");
    }

    /** The tree lane: a clean rule passes on its fixture only when the fixture is run and bites. */
    @Test
    void a_clean_rule_is_red_when_its_fixture_proves_nothing(@TempDir Path root) throws Exception {
        Path src = Files.createDirectories(root.resolve("src/main/java"));
        Files.writeString(src.resolve("A.java"), "class A {}\n");
        for (String bad : List.of("class B {}\n", "class B { int TODO; }\n")) {
            LoadResult load = rules(root, TEXT, Map.of("Bad.java", bad));
            EvalContext ctx = new EvalContext(
                            Lane.TREE, root, "", null, List.of(root), () -> FactsIndex.EMPTY, () -> null, List::of)
                    .withRules(load.rules());
            // the fixture itself is not the tree's site
            Rule rule = load.rules().rule("r").orElseThrow();
            RuleReport report = LaneRun.run(Lane.TREE, List.of(rule), ctx, Baseline.EMPTY)
                    .reports()
                    .get(0);
            if (bad.contains("TODO")) assertThat(report.outcome()).isNotEqualTo(Outcome.NO_BITE);
            else {
                assertThat(report.outcome()).isEqualTo(Outcome.NO_BITE);
                assertThat(report.note()).contains("its fixture proves nothing");
            }
        }
    }
}
