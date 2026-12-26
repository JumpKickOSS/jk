// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.guard.extract.FactsExtractor;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Kind;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.guard.schema.Substrate;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.io.StringWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import javax.tools.JavaCompiler;
import javax.tools.StandardJavaFileManager;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;

/**
 * Bite evidence by example: {@code fixture = "guard-fixtures/<id>"} names a directory whose {@code
 * Bad*} files must break the rule and whose {@code Ok*} files must not. A bytecode rule's fixture is
 * Java, compiled here against the run's classpath with the stub types beside it, and judged over its
 * own classes alone; a text rule's is read as text.
 *
 * <p>It is run only for a rule that found no evidence in the tree, which is what a fixture answers
 * for.
 *
 * @param problem why the fixture proves nothing, or {@code null} when it proves the rule bites
 * @param unresolved the signatures that name no type even here ({@link Evaluation#unresolved})
 */
public record FixtureProof(@Nullable String problem, List<String> unresolved) {

    private static FixtureProof none(String why) {
        return new FixtureProof(why, List.of());
    }

    /** Runs {@code rule}'s fixture; {@code classpath} is what its Java compiles against beside its own stubs. */
    public static FixtureProof of(Path root, Rule rule, List<Path> classpath) {
        Path dir = dir(root, rule);
        try {
            List<Path> files = new ArrayList<>();
            if (Files.isDirectory(dir)) PathUtil.forEachRegularFile(dir, (f, attrs) -> files.add(f));
            files.sort(null);
            if (files.stream().noneMatch(FixtureProof::bad)) return none("it has no Bad file in " + rule.fixture());
            if (rule.kind() == Kind.TEXT) return text(rule, files);
            if (rule.kind().substrate() != Substrate.BYTECODE)
                return none("a " + rule.kind().id() + " rule is not proved by a fixture");
            return compiled(root, rule, dir, files, classpath);
        } catch (IOException | RuntimeException e) {
            return none(e.getClass().getSimpleName() + ": " + e.getMessage());
        }
    }

    /** Beside a pack's or member's own rules file, else under the root as written. */
    private static Path dir(Path root, Rule rule) {
        String fixture = String.valueOf(rule.fixture());
        Path beside = rule.source().file().resolveSibling(fixture);
        return Files.isDirectory(beside) ? beside : root.resolve(fixture);
    }

    private static boolean bad(Path file) {
        return String.valueOf(file.getFileName()).startsWith("Bad");
    }

    private static boolean ok(Path file) {
        return String.valueOf(file.getFileName()).startsWith("Ok");
    }

    private static FixtureProof text(Rule rule, List<Path> files) throws IOException {
        int bad = 0;
        int ok = 0;
        for (Path f : files) {
            if (!bad(f) && !ok(f)) continue;
            int n = TextEvaluator.snippetHits(
                    rule,
                    Files.readString(f, StandardCharsets.UTF_8),
                    f.getFileName().toString());
            if (n < 0) return none("the rule's pattern does not compile");
            if (bad(f)) bad += n;
            else ok += n;
        }
        return verdict(bad, ok, List.of());
    }

    private static FixtureProof verdict(int bad, int ok, List<String> unresolved) {
        if (bad == 0) return new FixtureProof("its Bad files break nothing", unresolved);
        if (ok > 0) return new FixtureProof("its Ok files break the rule too", unresolved);
        return new FixtureProof(null, unresolved);
    }

    private static FixtureProof compiled(Path root, Rule rule, Path dir, List<Path> files, List<Path> classpath)
            throws IOException {
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        if (javac == null) return none("compiling it needs a JDK");
        List<Path> java =
                files.stream().filter(f -> f.toString().endsWith(".java")).toList();
        Path out = HostTemp.directory("guard-fixture");
        try {
            StringWriter errors = new StringWriter();
            try (StandardJavaFileManager fm = javac.getStandardFileManager(null, null, StandardCharsets.UTF_8)) {
                List<String> args = List.of(
                        "-proc:none", "-nowarn", "-d", out.toString(), "-classpath", Classpaths.join(classpath));
                if (!javac.getTask(errors, fm, null, args, null, fm.getJavaFileObjectsFromPaths(java))
                        .call())
                    return none("it does not compile: "
                            + errors.toString().lines().findFirst().orElse(""));
            }
            Map<String, ClassFacts> bad = new LinkedHashMap<>();
            Map<String, ClassFacts> ok = new LinkedHashMap<>();
            PathUtil.forEachRegularFile(out, (f, attrs) -> {
                if (!f.toString().endsWith(".class")) return;
                ClassFacts c = FactsExtractor.extract(Files.readAllBytes(f));
                String source = String.valueOf(c.sourceFile());
                if (source.startsWith("Bad")) bad.put(c.name(), c);
                else if (source.startsWith("Ok")) ok.put(c.name(), c);
            });
            List<Path> types = new ArrayList<>(List.of(out));
            types.addAll(classpath);
            Evaluation broken = judge(root, rule, dir, bad, types);
            if (broken.outcome() == Outcome.SCANNER_FAILED) return none(broken.note());
            return verdict(
                    broken.observations().size(),
                    ok.isEmpty()
                            ? 0
                            : judge(root, rule, dir, ok, types).observations().size(),
                    broken.unresolved());
        } finally {
            PathUtil.deleteRecursively(out);
        }
    }

    private static Evaluation judge(
            Path root, Rule rule, Path dir, Map<String, ClassFacts> classes, List<Path> classpath) {
        FactsIndex facts = new FactsIndex(classes, Map.of(), "");
        EvalContext ctx =
                new EvalContext(Lane.MODULE, root, "", dir, List.of(dir), () -> facts, () -> null, () -> classpath);
        return LaneRun.evaluate(List.of(rule), ctx).getOrDefault(rule.id(), Evaluation.failed("no result"));
    }
}
