// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsFormat;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.host.BuildStamps;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Supplier;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.objectweb.asm.ClassWriter;
import org.objectweb.asm.Opcodes;

class CyclesAndSplitPackageTest {

    private static ClassFacts cls(String internal, String... refs) {
        return new ClassFacts(
                internal, 1, "java/lang/Object", List.of(), "A.java", List.of(), List.of(), List.of(), Set.of(refs));
    }

    private static FactsIndex index(ClassFacts... classes) {
        Map<String, ClassFacts> m = new LinkedHashMap<>();
        for (ClassFacts c : classes) m.put(c.name(), c);
        return new FactsIndex(m, Map.of(), "");
    }

    private static Rule rule(Path dir, String kind, String body) throws IOException {
        Files.writeString(
                dir.resolve(GuardsPresence.RULES_FILE), "[guards.r]\nkind = \"" + kind + "\"\nwhy = \"w\"\n" + body);
        LoadResult load = GuardRules.load(dir, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        return load.rules().rule("r").orElseThrow();
    }

    private static Evaluation module(Path dir, Rule rule, FactsIndex idx) throws Exception {
        EvalContext ctx = new EvalContext(
                Lane.MODULE, dir, "m", dir.resolve("m"), List.of(dir.resolve("m")), () -> idx, () -> null, List::of);
        return Evaluators.forKind(rule.kind()).evaluate(rule, ctx);
    }

    @Test
    void a_package_cycle_is_one_metric_per_component_naming_members_not_cycles(@TempDir Path dir) throws Exception {
        // a → b → c → a, plus d → a (d is not in the cycle), plus e alone
        FactsIndex idx = index(
                cls("p/a/A", "p/b/B"),
                cls("p/b/B", "p/c/C"),
                cls("p/c/C", "p/a/A"),
                cls("p/d/D", "p/a/A"),
                cls("p/e/E"));
        Evaluation e = module(dir, rule(dir, "cycles", "matching = \"p.(**)\"\n"), idx);
        assertThat(e.outcome()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(e.observations()).singleElement().satisfies(o -> {
            assertThat(o.isMetric()).isTrue();
            assertThat(o.key()).isEqualTo("m:a");
            assertThat(o.value()).isEqualTo(3.0);
            assertThat(o.detail()).contains("3 slices in one cycle in m: a, b, c");
        });
        assertThat(e.population()).containsEntry("edges", 4L).containsEntry("slices", 5L);
        Evaluation acyclic =
                module(dir, rule(dir, "cycles", "matching = \"p.(**)\"\n"), index(cls("p/a/A", "p/b/B"), cls("p/b/B")));
        assertThat(acyclic.outcome()).isEqualTo(Outcome.CLEAN);
        Evaluation unrelated =
                module(dir, rule(dir, "cycles", "matching = \"p.(**)\"\n"), index(cls("p/a/A"), cls("p/b/B")));
        assertThat(unrelated.outcome())
                .as("two packages that never meet have no cycle")
                .isEqualTo(Outcome.CLEAN);
        Evaluation blind = module(dir, rule(dir, "cycles", "matching = \"p.(**)\"\n"), index(cls("q/z/Z")));
        assertThat(blind.outcome()).as("no slice matched the pattern").isEqualTo(Outcome.BLIND);
    }

    @Test
    void slices_collapse_subpackages_by_the_captured_segment(@TempDir Path dir) throws Exception {
        // features.x.api ↔ features.y.impl are two slices (x, y) in a cycle; x's own subpackages are one slice
        FactsIndex idx = index(
                cls("f/x/api/A", "f/y/impl/B"), cls("f/x/impl/A2", "f/x/api/A"), cls("f/y/impl/B", "f/x/impl/A2"));
        Evaluation e = module(dir, rule(dir, "cycles", "matching = \"f.(*)..\"\n"), idx);
        assertThat(e.observations()).singleElement().satisfies(o -> {
            assertThat(o.key()).isEqualTo("m:x");
            assertThat(o.value()).isEqualTo(2.0);
            assertThat(o.detail()).contains("x, y");
        });
        assertThat(CyclesEvaluator.sliceName(
                        CyclesEvaluator.slicePattern("com.acme.features.(*).."), "com.acme.features.pay.api"))
                .isEqualTo("pay");
        assertThat(CyclesEvaluator.sliceName(CyclesEvaluator.slicePattern("com.acme.features.(*).."), "com.acme.core"))
                .isNull();
        assertThat(CyclesEvaluator.sliceName(CyclesEvaluator.slicePattern("..(*).."), "a.b.c"))
                .isEqualTo("a");
    }

    @Test
    void module_cycles_read_the_manifests_and_split_packages_read_every_index(@TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\njdk = { version = \"25\" }\n\n"
                        + "[workspace]\nmembers = [\"a\", \"b\", \"c\"]\n");
        for (String[] m : new String[][] {{"a", "b"}, {"b", "a"}, {"c", "a"}}) {
            Files.createDirectories(root.resolve(m[0]));
            Files.writeString(
                    root.resolve(m[0]).resolve("jk.toml"),
                    "name = \"" + m[0] + "\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n"
                            + "jdk = { version = \"25\" }\n\n"
                            + "[java.dependencies]\n" + m[1] + " = { group = \"t\", name = \"" + m[1]
                            + "\", version = \"0.0.1\" }\n");
        }
        List<Path> modules = List.of(root.resolve("a"), root.resolve("b"), root.resolve("c"));
        Rule over = rule(root, "cycles", "over = \"modules\"\n");
        assertThat(Evaluators.laneOf(over)).isEqualTo(Lane.MODEL);
        EvalContext model =
                new EvalContext(Lane.MODEL, root, "", null, modules, () -> FactsIndex.EMPTY, () -> null, List::of);
        Evaluation cycles = Evaluators.forKind(over.kind()).evaluate(over, model);
        assertThat(cycles.observations()).singleElement().satisfies(o -> {
            assertThat(o.key()).isEqualTo("workspace:a");
            assertThat(o.value()).isEqualTo(2.0);
            assertThat(o.detail()).contains("a, b");
        });

        // a and b both compile p.shared; c owns p.c alone
        for (String[] m : new String[][] {{"a", "p/shared/A"}, {"b", "p/shared/B"}, {"c", "p/c/C"}}) {
            Path idx = FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root.resolve(m[0])), "main");
            Files.createDirectories(idx.getParent());
            FactsFormat.write(idx, index(cls(m[1])));
        }
        Rule split = rule(root, "split-package", "");
        assertThat(Evaluators.laneOf(split)).isEqualTo(Lane.WORKSPACE);
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);
        Evaluation e = Evaluators.forKind(split.kind()).evaluate(split, ws);
        assertThat(e.observations()).extracting(Observation::key).containsExactly("p.shared | a + b");
        assertThat(e.population()).containsEntry("packages", 2L);
        Evaluation allowed = Evaluators.forKind(split.kind())
                .evaluate(
                        rule(
                                root,
                                "split-package",
                                "[[guards.r.allow]]\nin = \"p.shared\"\nreason = \"two halves of one tier boundary\"\n"),
                        ws);
        assertThat(allowed.outcome()).isEqualTo(Outcome.CLEAN);
        Evaluation stale = Evaluators.forKind(split.kind())
                .evaluate(rule(root, "split-package", "[[guards.r.allow]]\nin = \"p.c\"\nreason = \"gone\"\n"), ws);
        assertThat(stale.outcome()).isEqualTo(Outcome.STALE_ALLOW);

        // b compiles the very class a does: one shadows the other on a classpath, the split at its worst
        Path bIdx = FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root.resolve("b")), "main");
        FactsFormat.write(bIdx, index(cls("p/shared/A"), cls("p/b/B")));
        Evaluation duplicate = Evaluators.forKind(split.kind()).evaluate(split, ws);
        assertThat(duplicate.observations()).extracting(Observation::key).containsExactly("p.shared | a + b");
    }

    @Test
    void a_package_a_processor_generates_in_every_module_is_not_split(@TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n\n[workspace]\n"
                        + "members = [\"a\", \"b\"]\n");
        // each module compiles its own hilt_aggregated_deps class, generated into KSP's and javac's trees
        String[][] gen = {{"a", "ksp/java"}, {"b", "generated-sources/annotations"}};
        for (String[] m : gen) {
            Path module = Files.createDirectories(root.resolve(m[0]));
            Files.writeString(
                    module.resolve("jk.toml"),
                    "name = \"" + m[0] + "\"\nversion = \"0.0.1\"\n\n[java]\n" + "group = \"t\"\n");
            Path target = BuildLayout.moduleTargetDir(module);
            Files.createDirectories(target.resolve(m[1]).resolve("hilt_aggregated_deps"));
            Files.createDirectories(module.resolve("src/main/java/p/" + m[0]));
            Path idx = FactsIndexing.indexPath(target, "main");
            Files.createDirectories(idx.getParent());
            FactsFormat.write(
                    idx,
                    index(
                            cls("hilt_aggregated_deps/_p_" + m[0] + "_Module"),
                            cls("p/" + m[0] + "/A"),
                            cls("p/x/X" + m[0])));
        }
        // a hand-written p.x in b keeps that split real
        Files.createDirectories(root.resolve("b/src/main/java/p/x"));
        Files.createDirectories(BuildLayout.moduleTargetDir(root.resolve("a")).resolve("ksp/java/p/x"));
        List<Path> modules = List.of(root.resolve("a"), root.resolve("b"));
        Rule split = rule(root, "split-package", "");
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);
        Evaluation e = Evaluators.forKind(split.kind()).evaluate(split, ws);
        assertThat(e.observations())
                .as(
                        "generated in both modules is no split; generated in one beside hand-written in the other is one owner")
                .isEmpty();

        Files.createDirectories(root.resolve("a/src/main/java/p/x"));
        Evaluation handWritten = Evaluators.forKind(split.kind()).evaluate(split, ws);
        assertThat(handWritten.observations()).extracting(Observation::key).containsExactly("p.x | a + b");
    }

    @Test
    void an_allow_is_judged_stale_only_once_every_module_whose_sources_hold_the_package_is_indexed(@TempDir Path dir)
            throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n\n[workspace]\n"
                        + "members = [\"a\", \"b\"]\n");
        for (String m : List.of("a", "b")) {
            Path module = Files.createDirectories(root.resolve(m));
            Files.writeString(
                    module.resolve("jk.toml"),
                    "name = \"" + m + "\"\nversion = \"0.0.1\"\n\n" + "[java]\ngroup = \"t\"\n");
            Files.writeString(
                    Files.createDirectories(module.resolve("src/main/java/p/shared"))
                            .resolve(m.toUpperCase() + ".java"),
                    "package p.shared;\n");
        }
        // a is built; b, the other half of the allowed split, is not yet compiled in this worktree
        Path idx = FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root.resolve("a")), "main");
        Files.createDirectories(idx.getParent());
        FactsFormat.write(idx, index(cls("p/shared/A")));
        List<Path> modules = List.of(root.resolve("a"), root.resolve("b"));
        Rule allowed = rule(root, "split-package", "[[guards.r.allow]]\nin = \"p.shared\"\nreason = \"two halves\"\n");
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);

        Evaluation partial = Evaluators.forKind(allowed.kind()).evaluate(allowed, ws);
        assertThat(partial.outcome())
                .as("b's sources hold p.shared and no index of b was read: the lane cannot see the split")
                .isEqualTo(Outcome.CLEAN);

        // b is built and compiles no p.shared: now the allow is stale
        Path bIdx = FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root.resolve("b")), "main");
        Files.createDirectories(bIdx.getParent());
        FactsFormat.write(bIdx, index(cls("p/b/B")));
        Evaluation built = Evaluators.forKind(allowed.kind()).evaluate(allowed, ws);
        assertThat(built.outcome()).isEqualTo(Outcome.STALE_ALLOW);
    }

    @Test
    void an_unbuilt_module_leaves_an_allow_unjudged_only_when_its_sources_hold_a_package_the_allow_names(
            @TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n\n[workspace]\n"
                        + "members = [\"a\", \"b\"]\n");
        for (String m : List.of("a", "b")) {
            Path module = Files.createDirectories(root.resolve(m));
            Files.writeString(
                    module.resolve("jk.toml"),
                    "name = \"" + m + "\"\nversion = \"0.0.1\"\n\n" + "[java]\ngroup = \"t\"\n");
        }
        Files.writeString(
                Files.createDirectories(root.resolve("a/src/main/java/p/shared"))
                        .resolve("A.java"),
                "");
        Files.writeString(
                Files.createDirectories(root.resolve("b/src/main/java/p/b")).resolve("B.java"), "");
        // a directory with no source file in it declares no package
        Files.createDirectories(root.resolve("b/src/main/java/p/shared"));
        Path idx = FactsIndexing.indexPath(BuildLayout.moduleTargetDir(root.resolve("a")), "main");
        Files.createDirectories(idx.getParent());
        FactsFormat.write(idx, index(cls("p/shared/A")));
        List<Path> modules = List.of(root.resolve("a"), root.resolve("b"));
        Rule allowed = rule(root, "split-package", "[[guards.r.allow]]\nin = \"p.*\"\nreason = \"two halves\"\n");
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);

        assertThat(Evaluators.forKind(allowed.kind()).evaluate(allowed, ws).outcome())
                .as("b is not indexed and its sources hold p.b, which the glob covers: the lane cannot tell")
                .isEqualTo(Outcome.CLEAN);
        Rule literal = rule(root, "split-package", "[[guards.r.allow]]\nin = \"p.shared\"\nreason = \"two halves\"\n");
        assertThat(Evaluators.forKind(literal.kind()).evaluate(literal, ws).outcome())
                .as("no unbuilt module's sources hold p.shared, so the one indexed owner proves it is not split")
                .isEqualTo(Outcome.STALE_ALLOW);
    }

    @Test
    void a_module_whose_index_is_behind_its_sources_leaves_an_allow_unjudged(@TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n\n[workspace]\n"
                        + "members = [\"a\", \"b\"]\n");
        for (String m : List.of("a", "b")) {
            Path module = Files.createDirectories(root.resolve(m));
            Files.writeString(
                    module.resolve("jk.toml"),
                    "name = \"" + m + "\"\nversion = \"0.0.1\"\n\n" + "[java]\ngroup = \"t\"\n");
        }
        Path a = root.resolve("a");
        Path b = root.resolve("b");
        Files.writeString(
                Files.createDirectories(a.resolve("src/main/java/p/shared")).resolve("A.java"), "package p.shared;\n");
        writeClass(a, "p/shared/A", "A.java");
        // b's last compile read B.java alone; Half.java in p.shared was added after it
        Path bSrc = b.resolve("src/main/java");
        Files.writeString(Files.createDirectories(bSrc.resolve("p/b")).resolve("B.java"), "package p.b;\n");
        writeClass(b, "p/b/B", "B.java");
        Path stamp = BuildLayout.moduleTargetDir(b).resolve("classes").resolve(BuildStamps.JAVA);
        Files.writeString(
                stamp,
                "TASK compile-main\nKEY k\n" + BuildStamps.SOURCE_LINE + "none " + bSrc.resolve("p/b/B.java") + "\n");
        Path half = Files.createDirectories(bSrc.resolve("p/shared")).resolve("Half.java");
        Files.writeString(half, "package p.shared;\n");
        List<Path> modules = List.of(a, b);
        Rule allowed = rule(root, "split-package", "[[guards.r.allow]]\nin = \"p.shared\"\nreason = \"two halves\"\n");
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);

        assertThat(Evaluators.forKind(allowed.kind()).evaluate(allowed, ws).outcome())
                .as("b's index predates Half.java, which holds p.shared: the lane cannot see the split")
                .isEqualTo(Outcome.CLEAN);

        Files.writeString(half.resolveSibling("notes.txt"), "");
        Files.delete(half);
        assertThat(Evaluators.forKind(allowed.kind()).evaluate(allowed, ws).outcome())
                .as("a file b's compile would not read declares no package")
                .isEqualTo(Outcome.STALE_ALLOW);

        Files.writeString(half, "package p.shared;\n");
        Files.writeString(
                stamp,
                "TASK compile-main\nKEY k\n" + BuildStamps.SOURCE_LINE + "none " + bSrc.resolve("p/b/B.java") + "\n"
                        + BuildStamps.SOURCE_LINE + "none " + half + "\n");
        assertThat(Evaluators.forKind(allowed.kind()).evaluate(allowed, ws).outcome())
                .as("b's last compile read Half.java and its index holds no p.shared: the allow is stale")
                .isEqualTo(Outcome.STALE_ALLOW);
    }

    @Test
    void a_class_whose_source_moved_out_of_an_unbuilt_module_does_not_split_its_package(@TempDir Path dir)
            throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n\n[workspace]\n"
                        + "members = [\"a\", \"b\"]\n");
        for (String m : List.of("a", "b")) {
            Path module = Files.createDirectories(root.resolve(m));
            Files.writeString(
                    module.resolve("jk.toml"),
                    "name = \"" + m + "\"\nversion = \"0.0.1\"\n\n" + "[java]\ngroup = \"t\"\n");
        }
        Path a = root.resolve("a");
        Path b = root.resolve("b");
        Files.writeString(
                Files.createDirectories(a.resolve("src/main/java/p/shared")).resolve("A.java"), "package p.shared;\n");
        writeClass(a, "p/shared/A", "A.java");
        // b's last compile read Moved.java and package-info.java in p.shared; both have moved out since
        Path bSrc = b.resolve("src/main/java");
        Files.writeString(Files.createDirectories(bSrc.resolve("p/b")).resolve("B.java"), "package p.b;\n");
        writeClass(b, "p/b/B", "B.java");
        writeClass(b, "p/shared/Moved", "Moved.java");
        writeClass(b, "p/shared/Moved$In", "Moved.java");
        writeClass(b, "p/shared/package-info", "package-info.java");
        Path moved = bSrc.resolve("p/shared/Moved.java");
        Files.writeString(
                BuildLayout.moduleTargetDir(b).resolve("classes").resolve(BuildStamps.JAVA),
                "TASK compile-main\nKEY k\n" + BuildStamps.SOURCE_LINE + "none " + bSrc.resolve("p/b/B.java") + "\n"
                        + BuildStamps.SOURCE_LINE + "none " + moved + "\n"
                        + BuildStamps.SOURCE_LINE + "none " + bSrc.resolve("p/shared/package-info.java") + "\n");
        List<Path> modules = List.of(a, b);
        Rule split = rule(root, "split-package", "");
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);

        assertThat(Evaluators.forKind(split.kind()).evaluate(split, ws).observations())
                .as("b holds p.shared only as classes of sources that are gone: b no longer declares it")
                .isEmpty();

        Files.writeString(Files.createDirectories(moved.getParent()).resolve("Moved.java"), "package p.shared;\n");
        assertThat(Evaluators.forKind(split.kind()).evaluate(split, ws).observations())
                .as("the source is back, so its class is b's again")
                .extracting(Observation::key)
                .containsExactly("p.shared | a + b");

        Files.delete(moved);
        writeClass(b, "p/shared/Kept", "Kept.java");
        assertThat(Evaluators.forKind(split.kind()).evaluate(split, ws).observations())
                .as("a class whose source no stamp names keeps b's claim: nothing says it went")
                .extracting(Observation::key)
                .containsExactly("p.shared | a + b");
    }

    @Test
    void a_cycle_only_through_a_class_whose_source_is_gone_is_no_cycle(@TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"0.0.1\"\n\n[java]\ngroup = \"t\"\n\n[workspace]\n"
                        + "members = [\"a\", \"b\"]\n");
        for (String m : List.of("a", "b")) {
            Path module = Files.createDirectories(root.resolve(m));
            Files.writeString(
                    module.resolve("jk.toml"),
                    "name = \"" + m + "\"\nversion = \"0.0.1\"\n\n" + "[java]\ngroup = \"t\"\n");
        }
        Path a = root.resolve("a");
        Path b = root.resolve("b");
        Files.writeString(
                Files.createDirectories(a.resolve("src/main/java/p/a")).resolve("A.java"), "package p.a;\n");
        writeClass(a, "p/a/A", "A.java", "p/b/B");
        // b's last compile read B.java, which has gone since; its class still points back at p.a
        Path gone = b.resolve("src/main/java/p/b/B.java");
        writeClass(b, "p/b/B", "B.java", "p/a/A");
        Files.writeString(
                BuildLayout.moduleTargetDir(b).resolve("classes").resolve(BuildStamps.JAVA),
                "TASK compile-main\nKEY k\n" + BuildStamps.SOURCE_LINE + "none " + gone + "\n");
        List<Path> modules = List.of(a, b);
        Rule cycles = rule(root, "cycles", "matching = \"p.(*)\"\nacross-modules = true\n");
        assertThat(Evaluators.laneOf(cycles)).isEqualTo(Lane.WORKSPACE);
        Supplier<FactsIndex> merged = EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules));
        EvalContext ws = new EvalContext(Lane.WORKSPACE, root, "", null, modules, merged, () -> null, List::of);

        assertThat(Evaluators.forKind(cycles.kind()).evaluate(cycles, ws).outcome())
                .as("B's source is gone, so the workspace no longer has the edge back to p.a")
                .isEqualTo(Outcome.CLEAN);

        Files.writeString(Files.createDirectories(gone.getParent()).resolve("B.java"), "package p.b;\n");
        EvalContext again = new EvalContext(
                Lane.WORKSPACE,
                root,
                "",
                null,
                modules,
                EvalContext.lazy(() -> WorkspaceFacts.merged(root, modules)),
                () -> null,
                List::of);
        assertThat(Evaluators.forKind(cycles.kind()).evaluate(cycles, again).observations())
                .as("the source is back, so its class closes the cycle again")
                .extracting(Observation::key)
                .containsExactly("workspace:a");
    }

    /** A class file compiled from {@code sourceFile} in the module's classes tree, with a field of each type in {@code refs}. */
    private static void writeClass(Path module, String internal, String sourceFile, String... refs) throws IOException {
        ClassWriter cw = new ClassWriter(0);
        cw.visit(Opcodes.V17, Opcodes.ACC_PUBLIC, internal, null, "java/lang/Object", null);
        cw.visitSource(sourceFile, null);
        for (int i = 0; i < refs.length; i++)
            cw.visitField(Opcodes.ACC_PUBLIC, "f" + i, "L" + refs[i] + ";", null, null)
                    .visitEnd();
        cw.visitEnd();
        Path file = BuildLayout.moduleTargetDir(module).resolve("classes").resolve(internal + ".class");
        Files.createDirectories(file.getParent());
        Files.write(file, cw.toByteArray());
    }
}
