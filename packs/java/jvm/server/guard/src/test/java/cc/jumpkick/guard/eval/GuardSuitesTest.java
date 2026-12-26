// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.baseline.RuleBaseline;
import cc.jumpkick.guard.extract.FactsExtractor;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.extract.ModuleIndexes;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsFormat;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Kind;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Label;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;

/** A compiled suite declares its guards through class-file annotations; a report line becomes an evaluation. */
class GuardSuitesTest {

    /** A {@code @GuardSuite(scope)} class with the given {@code @Guard} methods: {@code id|why|instead|desc[|allow=in;reason][|fixture=path]}. */
    private static ClassFacts suite(String internal, String scope, String... guards) {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_FINAL, internal, null, "java/lang/Object", null);
        cw.visitSource(internal.substring(internal.lastIndexOf('/') + 1) + ".java", null);
        AnnotationVisitor sa = cw.visitAnnotation("Lcc/jumpkick/guard/api/GuardSuite;", true);
        sa.visitEnum("scope", "Lcc/jumpkick/guard/api/Scope;", scope);
        sa.visitEnd();
        int line = 10;
        for (String g : guards) {
            String[] p = g.split("\\|");
            MethodVisitor mv = cw.visitMethod(0, p[0].replace('-', '_'), p[3], null, null);
            AnnotationVisitor ga = mv.visitAnnotation("Lcc/jumpkick/guard/api/Guard;", true);
            ga.visit("id", p[0]);
            ga.visit("why", p[1]);
            if (!p[2].isEmpty()) ga.visit("instead", p[2]);
            ga.visitEnd();
            for (int i = 4; i < p.length; i++) {
                if (p[i].startsWith("allow=")) {
                    String[] ar = p[i].substring(6).split(";");
                    AnnotationVisitor aa = mv.visitAnnotation("Lcc/jumpkick/guard/api/Allow;", true);
                    aa.visit("in", ar[0]);
                    aa.visit("reason", ar[1]);
                    aa.visitEnd();
                } else if (p[i].startsWith("fixture=")) {
                    AnnotationVisitor fa = mv.visitAnnotation("Lcc/jumpkick/guard/api/Fixture;", true);
                    fa.visit("value", p[i].substring(8));
                    fa.visitEnd();
                }
            }
            mv.visitCode();
            Label l = new Label();
            mv.visitLabel(l);
            mv.visitLineNumber(line += 5, l);
            mv.visitInsn(Opcodes.RETURN);
            mv.visitMaxs(0, 8);
            mv.visitEnd();
        }
        cw.visitEnd();
        return FactsExtractor.extract(cw.toByteArray());
    }

    private static FactsIndex index(ClassFacts... classes) {
        Map<String, ClassFacts> m = new LinkedHashMap<>();
        for (ClassFacts c : classes) m.put(c.name(), c);
        return new FactsIndex(m, Map.of(), "s");
    }

    private static final String FACTS_V = "(Lcc/jumpkick/guard/api/Facts;Lcc/jumpkick/guard/api/Violations;)V";

    @Test
    void a_report_line_is_an_evaluation_with_allows_applied(@TempDir Path root) throws Exception {
        FactsIndex idx = index(suite(
                "rules/R",
                "MODULE",
                "esc|w|codec|" + FACTS_V + "|allow=a.Legacy;grandfathered",
                "stale|w||" + FACTS_V + "|allow=nothing.Here;typo",
                "boom|w||" + FACTS_V,
                "owner|w||" + FACTS_V,
                "quiet|w||" + FACTS_V + "|fixture=guard-fixtures/quiet",
                "silent|w||" + FACTS_V,
                "skip|w||" + FACTS_V));
        List<GuardSuites.Declared> declared = GuardSuites.declared(idx);
        Map<String, Rule> rules = new LinkedHashMap<>();
        for (GuardSuites.Declared d : declared) rules.put(d.id(), GuardSuites.rule(d, root, "m"));
        Path report = GuardSuites.report(root.resolve("m/target"));
        Files.createDirectories(report.getParent());
        Files.writeString(report, """
                {"id":"esc","outcome":"ok","population":12,"violations":[{"fingerprint":"a.Esc#write()V -> java.lang.String#replace(CC)Ljava/lang/String;","file":"a/Esc.java","line":7,"detail":"an escaper"},{"fingerprint":"a.Legacy#old()V -> java.lang.String#replace(CC)Ljava/lang/String;","file":"a/Legacy.java","line":3,"detail":"old escaper"},{"fingerprint":"a/Big.java","value":900,"detail":"lines = 900"}]}
                {"id":"stale","outcome":"ok","violations":[]}
                {"id":"boom","outcome":"threw","error":"java.lang.IllegalStateException: kaboom","violations":[]}
                {"id":"owner","outcome":"owner-missing","error":"owner a.Missing is not in the facts in scope","violations":[]}
                {"id":"quiet","outcome":"ok","violations":[]}
                {"id":"silent","outcome":"ok","violations":[]}
                {"id":"skip","outcome":"skipped","error":"shellcheck: not installed — skipping 9 scripts","tools":["shellcheck","podman"],"violations":[]}
                """);
        Map<String, Object> lines = GuardSuites.readReport(report);
        assertThat(lines).containsKeys("esc", "stale", "boom", "owner", "quiet", "silent", "skip");
        assertThat(MiniJson.str(lines.get("esc"), "outcome")).isEqualTo("ok");

        Evaluation esc = GuardSuites.evaluate(Objects.requireNonNull(rules.get("esc")), lines.get("esc"), "m");
        assertThat(esc.outcome()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(esc.observations())
                .extracting(Observation::key)
                .containsExactly("a.Esc#write()V -> java.lang.String#replace(CC)Ljava/lang/String;", "a/Big.java");
        assertThat(esc.observations().get(0).file()).isEqualTo("m/src/main/java/a/Esc.java");
        assertThat(esc.observations().get(0).line()).isEqualTo(7);
        assertThat(esc.observations().get(1).isMetric()).isTrue();
        assertThat(esc.observations().get(1).value()).isEqualTo(900.0);
        assertThat(esc.population()).containsEntry("examined", 12L);
        assertThat(esc.bites()).isTrue();

        Evaluation stale = GuardSuites.evaluate(Objects.requireNonNull(rules.get("stale")), lines.get("stale"), "m");
        assertThat(stale.outcome()).isEqualTo(Outcome.STALE_ALLOW);
        assertThat(stale.note()).contains("nothing.Here");
        Evaluation boom = GuardSuites.evaluate(Objects.requireNonNull(rules.get("boom")), lines.get("boom"), "m");
        assertThat(boom.outcome()).isEqualTo(Outcome.SCANNER_FAILED);
        assertThat(boom.note()).contains("kaboom");
        assertThat(GuardSuites.evaluate(Objects.requireNonNull(rules.get("owner")), lines.get("owner"), "m")
                        .outcome())
                .isEqualTo(Outcome.OWNER_MISSING);
        // a guard that examined nothing has no bite, and a fixture it only names is no evidence
        assertThat(GuardSuites.evaluate(Objects.requireNonNull(rules.get("quiet")), lines.get("quiet"), "m")
                        .bites())
                .isFalse();
        assertThat(GuardSuites.evaluate(Objects.requireNonNull(rules.get("silent")), lines.get("silent"), "m")
                        .bites())
                .isFalse();
        assertThat(GuardSuites.evaluate(Objects.requireNonNull(rules.get("silent")), null, "m")
                        .outcome())
                .isEqualTo(Outcome.SCANNER_FAILED);
        // a guard whose tool is not on this machine is skipped: a notice with the reason, never red
        Evaluation skip = GuardSuites.evaluate(Objects.requireNonNull(rules.get("skip")), lines.get("skip"), "m");
        assertThat(skip.outcome()).isEqualTo(Outcome.SKIPPED);
        assertThat(skip.note()).isEqualTo("shellcheck: not installed — skipping 9 scripts");
        assertThat(skip.tools()).as("the tools its absence stands for").containsExactly("shellcheck", "podman");
        assertThat(skip.outcome().red(false)).isFalse();

        // the test kind's evaluator reads the same report through the module lane context
        EvalContext ctx = new EvalContext(
                Lane.MODULE,
                root,
                "m",
                root.resolve("m"),
                List.of(root.resolve("m")),
                () -> FactsIndex.EMPTY,
                () -> null,
                List::of);
        assertThat(Evaluators.forKind(Kind.TEST)
                        .evaluate(Objects.requireNonNull(rules.get("esc")), ctx)
                        .observations())
                .hasSize(2);
    }

    @Test
    void a_bytecode_site_names_the_source_root_that_holds_it(@TempDir Path root) throws Exception {
        FactsIndex idx = index(suite("rules/R", "MODULE", "kt|w||" + FACTS_V));
        Rule rule = GuardSuites.rule(GuardSuites.declared(idx).get(0), root, "m");
        Path report = GuardSuites.report(root.resolve("m/target"));
        Files.createDirectories(report.getParent());
        Files.writeString(report, """
                {"id":"kt","outcome":"ok","population":1,"violations":[{"fingerprint":"a.K#f()V -> java.lang.System#exit(I)V","file":"a/K.kt","line":4,"detail":"exit"}]}
                """);
        Object line = GuardSuites.readReport(report).get("kt");
        Path source = root.resolve("m/src/main/kotlin/a/K.kt");
        Files.createDirectories(source.getParent());
        Files.writeString(source, "");
        assertThat(GuardSuites.evaluate(rule, line, "m", root.resolve("m"))
                        .observations()
                        .get(0)
                        .file())
                .isEqualTo("m/src/main/kotlin/a/K.kt");
        assertThat(GuardSuites.evaluate(rule, line, "m").observations().get(0).file())
                .as("without the module directory the spelling is the default layout")
                .isEqualTo("m/src/main/java/a/K.kt");
        EvalContext ctx = new EvalContext(
                Lane.MODULE,
                root,
                "m",
                root.resolve("m"),
                List.of(root.resolve("m")),
                () -> FactsIndex.EMPTY,
                () -> null,
                List::of);
        assertThat(Evaluators.forKind(Kind.TEST)
                        .evaluate(rule, ctx)
                        .observations()
                        .get(0)
                        .file())
                .isEqualTo("m/src/main/kotlin/a/K.kt");
    }

    @Test
    void a_workspace_suite_site_is_spelled_under_the_module_that_owns_the_class(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.0.1"

                [java]
                group = "t"
                version = 25

                [workspace]
                members = ["m", "n"]
                """);
        // n compiled b.Other from its Kotlin root; the suite in m judges the whole workspace
        Path source = root.resolve("n/src/main/kotlin/b/Other.kt");
        Files.createDirectories(source.getParent());
        Files.writeString(source, "");
        Path idx = FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root.resolve("n")), "main");
        Files.createDirectories(idx.getParent());
        ClassFacts other = new ClassFacts(
                "b/Other", 1, "java/lang/Object", List.of(), "Other.kt", List.of(), List.of(), List.of(), Set.of());
        FactsFormat.write(idx, new FactsIndex(Map.of("b/Other", other), Map.of(), "n"));
        FactsIndex suite = index(
                suite("rules/R", "WORKSPACE", "ws|w||" + FACTS_V, "esc|w||" + FACTS_V + "|allow=n;n owns the exit"));
        Map<String, Rule> rules = new LinkedHashMap<>();
        for (GuardSuites.Declared d : GuardSuites.declared(suite)) rules.put(d.id(), GuardSuites.rule(d, root, "m"));
        Path report = GuardSuites.report(BuildLayout.moduleTargetDir(root.resolve("m")));
        Files.createDirectories(report.getParent());
        String sites = "[{\"fingerprint\":\"b.Other#f()V -> java.lang.System#exit(I)V\",\"file\":\"b/Other.kt\","
                + "\"line\":4,\"detail\":\"exit\",\"root\":\"source\"},"
                + "{\"fingerprint\":\"z.Ghost#g()V -> java.lang.System#exit(I)V\",\"file\":\"z/Ghost.java\","
                + "\"line\":2,\"detail\":\"exit\",\"root\":\"source\"}]";
        Files.writeString(
                report,
                "{\"id\":\"ws\",\"outcome\":\"ok\",\"population\":2,\"violations\":" + sites + "}\n"
                        + "{\"id\":\"esc\",\"outcome\":\"ok\",\"population\":2,\"violations\":" + sites + "}\n");
        EvalContext ctx = new EvalContext(
                        Lane.MODULE,
                        root,
                        "m",
                        root.resolve("m"),
                        List.of(root.resolve("m")),
                        () -> FactsIndex.EMPTY,
                        () -> null,
                        List::of)
                .withWorkspace(ModuleIndexes.in(List.of(root.resolve("m"), root.resolve("n"))));

        Evaluation ws = Evaluators.forKind(Kind.TEST).evaluate(Objects.requireNonNull(rules.get("ws")), ctx);
        assertThat(ws.observations()).hasSize(2);
        Observation owned = ws.observations().get(0);
        assertThat(owned.file()).isEqualTo("n/src/main/kotlin/b/Other.kt");
        assertThat(root.resolve(Objects.requireNonNull(owned.file())))
                .as("the SARIF artifact location names a file that exists")
                .isRegularFile();
        Observation ghost = ws.observations().get(1);
        assertThat(ghost.file())
                .as("no member's index holds z.Ghost: no fabricated path")
                .isNull();
        assertThat(ghost.detail()).contains("z.Ghost").contains("no workspace member");

        // an @Allow naming the owning module exempts the sites that module owns, not the suite's
        Evaluation esc = Evaluators.forKind(Kind.TEST).evaluate(Objects.requireNonNull(rules.get("esc")), ctx);
        assertThat(esc.observations())
                .extracting(Observation::key)
                .containsExactly("z.Ghost#g()V -> java.lang.System#exit(I)V");

        // scoped to m, the workspace guard leaves n's site to n
        Rule scoped = Objects.requireNonNull(rules.get("ws")).withScope(List.of("m"));
        assertThat(Evaluators.forKind(Kind.TEST).evaluate(scoped, ctx).observations())
                .extracting(Observation::key)
                .containsExactly("z.Ghost#g()V -> java.lang.System#exit(I)V");
    }

    @Test
    void kind_test_is_not_written_in_toml(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), "[guards.x]\nkind = \"test\"\nwhy = \"w\"\n");
        var load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).isTrue();
        assertThat(load.problems().get(0).render())
                .contains("not a rule jk runs")
                .contains("src/test");
    }

    @Test
    void declared_guards_are_found_workspace_wide_and_freeze_reaches_them(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.0.1"

                [java]
                group = "t"
                jdk = { version = "25" }
                [workspace]
                members = ["m"]
                """);
        Files.createDirectories(root.resolve("m"));
        Files.writeString(root.resolve("m/jk.toml"), "name = \"m\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n");
        Files.writeString(
                root.resolve(GuardsPresence.RULES_FILE),
                "[guards.other]\nkind = \"text\"\npattern = \"x\"\ninstead = \"y\"\nwhy = \"w\"\n");
        // the module lane left a suite index and a report behind
        Path target = root.resolve("m/target");
        Path idx = FactsIndexing.indexPath(target, "guard");
        Files.createDirectories(idx.getParent());
        FactsFormat.write(idx, index(suite("rules/R", "MODULE", "esc|w|codec|" + FACTS_V)));
        Files.createDirectories(target.resolve("classes/main"));
        Path report = GuardSuites.report(target);
        Files.createDirectories(report.getParent());
        Files.writeString(
                report,
                "{\"id\":\"esc\",\"outcome\":\"ok\",\"population\":3,\"violations\":[{\"fingerprint\":\"a.Esc#write()V -> java.lang.String#replace(CC)Ljava/lang/String;\",\"file\":\"a/Esc.java\",\"line\":7,\"detail\":\"an escaper\"}]}\n");

        Map<String, GuardSuites.Located> declared = GuardSuites.declaredAcrossWorkspace(root);
        assertThat(declared).containsOnlyKeys("esc");
        GuardSuites.Located esc = Objects.requireNonNull(declared.get("esc"));
        assertThat(esc.module()).isEqualTo("m");
        Rule rule = GuardSuites.rule(esc.declared(), root, "m");
        assertThat(GuardSuites.moduleOf(rule)).isEqualTo("m");

        Freezer.Result frozen =
                Freezer.freeze(root, "esc", "grandfathered until the codec lands", false, false, ModuleContexts::of);
        assertThat(frozen.error()).isNull();
        assertThat(frozen.accepted()).isEqualTo(1);
        String baseline = Files.readString(GuardsPresence.baselineFile(root));
        assertThat(baseline)
                .contains("[esc]")
                .contains("a.Esc#write()V -> java.lang.String#replace(CC)Ljava/lang/String;")
                .contains("grandfathered");
        assertThat(Freezer.freeze(root, "nope", "r", false, false, ModuleContexts::of)
                        .error())
                .contains("no rule `nope`");
    }

    @Test
    void source_guard_ids_are_live_without_a_compiled_index(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.0.1"

                [java]
                group = "t"

                [workspace]
                members = ["cli"]
                """);
        Files.createDirectories(root.resolve("cli"));
        Files.writeString(root.resolve("cli/jk.toml"), """
                name = "cli"
                version = "0.0.1"

                [java]
                group = "t"
                """);
        Path trad = Files.createDirectories(root.resolve("cli/src/guard/java/house"));
        Files.writeString(trad.resolve("House.java"), """
                package house;
                import cc.jumpkick.guard.api.Guard;
                import cc.jumpkick.guard.api.GuardSuite;
                import cc.jumpkick.guard.api.Scope;
                @GuardSuite(scope = Scope.MODULE)
                final class House {
                  @Guard(
                      id = "still-here",
                      why = "a live rule (parens in why)")
                  void stillHere() {}
                  // @Guard(id = "commented-out", why = "w")
                  void other() {}
                }
                """);
        Path compact = Files.createDirectories(root.resolve("cli/guard/src/house"));
        Files.writeString(compact.resolve("Compact.java"), """
                package house;
                import cc.jumpkick.guard.api.Guard;
                import cc.jumpkick.guard.api.GuardSuite;
                import cc.jumpkick.guard.api.Scope;
                @GuardSuite(scope = Scope.MODULE)
                final class Compact {
                  @Guard(id = "compact-id", why = "from the compact root")
                  void compact() {}
                }
                """);
        assertThat(GuardSuites.declaredAcrossWorkspace(root)).isEmpty();
        assertThat(GuardSuites.declaredIdsInSource(root)).containsExactly("compact-id", "still-here");
        assertThat(GuardSuites.liveIds(root, Set.of("toml-rule")))
                .containsExactly("compact-id", "still-here", "toml-rule");
        Baseline baseline = Baseline.EMPTY
                .with("still-here", RuleBaseline.of(Map.of("examined", 1L), List.of()))
                .with("gone", RuleBaseline.of(Map.of("examined", 1L), List.of()));
        assertThat(baseline.orphans(GuardSuites.liveIds(root, Set.of()))).containsExactly("gone");
    }

    @Test
    void ids_declared_in_read_the_id_attribute_not_the_first_id_shaped_string() throws IOException {
        assertThat(GuardSuites.idsDeclaredIn("""
                class H {
                  @Guard(why = "a why that says id = \\"decoy\\"", id = "real")
                  void a() {}
                }
                """)).containsExactly("real");
    }

    @Test
    void a_guard_id_that_is_not_a_string_literal_is_an_error_not_an_absence() {
        assertThatThrownBy(() -> GuardSuites.idsDeclaredIn("""
                class H {
                  @Guard(id = Ids.NO_PRINTLN, why = "w")
                  void a() {}
                }
                """))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("string literal")
                .hasMessageContaining("Ids.NO_PRINTLN");
    }

    @Test
    void ids_declared_in_ignore_suite_annotation_comments_and_strings() throws IOException {
        assertThat(GuardSuites.idsDeclaredIn("""
                @GuardSuite(scope = Scope.MODULE)
                class H {
                  @Guard(id = "one", why = "w")
                  void a() {}
                }
                """)).containsExactly("one");
        assertThat(GuardSuites.idsDeclaredIn("String s = \"@Guard(id = \\\"nope\\\", why = \\\"w\\\")\";"))
                .isEmpty();
        assertThat(GuardSuites.idsDeclaredIn("// @Guard(id = \"nope\", why = \"w\")\nclass H {}"))
                .isEmpty();
    }
}
