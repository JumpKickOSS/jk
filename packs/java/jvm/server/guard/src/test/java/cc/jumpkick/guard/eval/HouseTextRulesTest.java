// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.Allow;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.testing.RepoRoot;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;
import org.tomlj.TomlArray;

/** Text rules of the repository's own {@code jk-guards.toml}, each against the shapes it bans and the ones it allows. */
class HouseTextRulesTest {

    private static final String MAIN = "server/x/src/main/java/fx/";

    /** A rule, the files that break it (one shape each) and the files that do not. */
    private record Case(String rule, List<Planted> bad, List<Planted> ok) {
        @Override
        public String toString() {
            return rule;
        }
    }

    private record Planted(String path, String body) {}

    private static Planted java(String name, String statement) {
        return new Planted(
                MAIN + name + ".java", "class " + name + " {\n    void m() {\n" + statement + "\n    }\n}\n");
    }

    static List<Case> cases() {
        return List.of(
                new Case(
                        "hand-built-java-binary",
                        List.of(
                                java("Joined", "home.resolve(\"bin/java\");"),
                                java("Chained", "home.resolve(\"bin\")\n    .resolve(\"javac.exe\");"),
                                java("Parts", "Path.of(home, \"bin\", \"java\");"),
                                java("Chosen", "String exe = windows ? \"java.exe\" : \"java\";"),
                                java("Reversed", "String exe = unix ? \"javac\" : \"javac.exe\";")),
                        List.of(
                                java("Owner", "JdkFingerprint.java(home); // not home.resolve(\"bin/java\")"),
                                java("Other", "home.resolve(\"bin\").resolve(\"jlink\");"))),
                new Case(
                        "process-output-owner",
                        List.of(
                                java("Direct", "byte[] b = p.getInputStream().readAllBytes();"),
                                java("Errors", "byte[] b = p.getErrorStream()\n    .readNBytes(9);"),
                                java("Held", "try (var in = p.getInputStream()) {\n    in.readAllBytes();\n}")),
                        List.of(
                                java("Log", "try (var in = Files.newInputStream(log)) {\n    in.readAllBytes();\n}"),
                                java("Pumped", "p.getInputStream().transferTo(out);"))),
                new Case(
                        "single-truth-set",
                        List.of(
                                java("Left", "boolean on = \"true\".equals(raw);"),
                                java("Right", "boolean on = raw.equalsIgnoreCase(\"yes\");")),
                        List.of(java("Parsed", "boolean on = EnvValues.parseBool(raw) || raw.equals(\"always\");"))),
                new Case(
                        "one-json-codec",
                        List.of(java("Writer", """
                                        switch (c) {
                                            case '\\\\' -> sb.append("\\\\\\\\");
                                            case '"' -> sb.append("\\\\\\"");
                                            default -> sb.append(String.format("\\\\u%04x", (int) c));
                                        }
                                        return "{\\"name\\":" + sb + "}";"""), java("Reader", """
                                        switch (c) {
                                            case '"', '\\\\', '/' -> sb.append(c);
                                            case 'n' -> sb.append('\\n');
                                            case 't' -> sb.append('\\t');
                                            case 'u' -> sb.append(hex());
                                        }""")),
                        List.of(java("Toml", """
                                switch (c) {
                                    case '"', '\\\\' -> sb.append(c);
                                    case 'n' -> sb.append('\\n');
                                    case 't' -> sb.append('\\t');
                                }"""))),
                new Case(
                        "cheapest-rejection-first",
                        List.of(
                                java(
                                        "Suffix",
                                        "walk.filter(Files::isRegularFile)\n    .filter(p -> p.toString().endsWith(\".jar\"))\n    .toList();"),
                                java(
                                        "Name",
                                        "walk.filter(Files::isRegularFile).filter(p -> name.equals(p.getFileName())).count();")),
                        List.of(
                                java(
                                        "First",
                                        "walk.filter(p -> p.toString().endsWith(\".jar\")).filter(Files::isRegularFile).toList();"),
                                java(
                                        "Stats",
                                        "walk.filter(Files::isRegularFile).filter(p -> Files.isReadable(p)).toList();"))),
                new Case(
                        "jk-version-parity",
                        List.of(new Planted(
                                "shared/jk-api/src/main/java/cc/jumpkick/model/JkVersion.java",
                                "class JkVersion { public static final String VERSION = \"0.75.0\"; }\n")),
                        List.of(java("Elsewhere", "String VERSION = \"1\";"))),
                new Case(
                        "sdk-version-is-the-release",
                        List.of(new Planted("shared/plugin-sdk/jk.toml", "name = \"sdk\"\nversion = \"1.2.3\"\n")),
                        List.of(new Planted("shared/host/jk.toml", "name = \"host\"\n\n[java]\nversion = 25\n"))));
    }

    @ParameterizedTest
    @MethodSource("cases")
    void every_banned_shape_is_found_and_no_other(Case c, @TempDir Path root) throws Exception {
        Files.copy(
                RepoRoot.file(HouseTextRulesTest.class, GuardsPresence.RULES_FILE),
                root.resolve(GuardsPresence.RULES_FILE));
        for (List<Planted> files : List.of(c.bad(), c.ok())) {
            for (Planted p : files) {
                Path file = root.resolve(p.path());
                Files.createDirectories(file.getParent());
                Files.writeString(file, p.body());
            }
        }
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        List<Rule> rules = LaneRun.rulesFor(Lane.TREE, load.rules(), "").stream()
                .filter(r -> r.id().equals(c.rule()))
                .toList();
        assertThat(rules).as("the repository declares " + c.rule()).hasSize(1);
        // The banned shape is also in each file the rule excuses, which an unused excuse needs.
        for (String excused : excused(rules.getFirst())) {
            Path file = root.resolve(excused);
            Files.createDirectories(file.getParent());
            Files.writeString(file, c.bad().getFirst().body());
        }
        EvalContext ctx = new EvalContext(
                        Lane.TREE, root, "", null, List.of(), () -> FactsIndex.EMPTY, () -> null, List::of)
                .withRules(load.rules());
        RuleReport report =
                LaneRun.run(Lane.TREE, rules, ctx, Baseline.EMPTY).reports().getFirst();
        assertThat(report.outcome()).as(report.note()).isEqualTo(Outcome.VIOLATIONS);
        assertThat(report.fresh().stream().map(Observation::file).distinct())
                .as(report.fresh().toString())
                .containsExactlyInAnyOrderElementsOf(
                        c.bad().stream().map(Planted::path).toList());
    }

    /** The files {@code rule} allows the banned shape in: its owners and its allow entries. */
    private static List<String> excused(Rule rule) {
        List<String> out = new ArrayList<>(rule.allow().stream().map(Allow::in).toList());
        TomlArray owners = rule.table().getArray("owner");
        for (int i = 0; owners != null && i < owners.size(); i++) out.add(owners.getString(i));
        return out;
    }
}
