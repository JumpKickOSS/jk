// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.explain.RuleSummaries;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A guard run and a freeze over a two-module workspace, from the execution jkd sends. */
class GuardJudgeTest {

    private static final String STORE = "jk.env.JK_STORE_DIR";

    private static final String NO_UUID = """
            [guards.no-uuid]
            kind       = "forbid"
            signatures = ["java.util.UUID#randomUUID()"]
            owner      = "p.b.B"
            instead    = "B.id()"
            why        = "one id source"
            baseline   = true
            """;

    private static final String SPLIT = """
            [guards.one-owner]
            kind     = "split-package"
            why      = "one module per package"
            baseline = true
            """;

    @TempDir
    Path dir;

    private Path root;
    private @Nullable String wasStore;
    private final Map<String, Object> spec = new LinkedHashMap<>();
    private final Map<String, Object> env = new LinkedHashMap<>();
    private final List<Object> inputs = new ArrayList<>();

    @BeforeEach
    void workspace() throws Exception {
        wasStore = System.getProperty(STORE);
        System.setProperty(STORE, dir.resolve("store").toString());
        root = Files.createDirectories(dir.resolve("ws")).toRealPath();
        Files.writeString(
                root.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n\n[workspace]\nmembers = [\"a\", \"b\"]\n");
        for (String m : List.of("a", "b")) {
            Files.createDirectories(root.resolve(m));
            Files.writeString(
                    root.resolve(m).resolve("jk.toml"),
                    "name = \"" + m + "\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n");
            compile(
                    root.resolve("target").resolve(m).resolve("classes"),
                    "p." + m,
                    m.toUpperCase(Locale.ROOT),
                    m.equals("b") ? CALLS : "");
            inputs.add(J.obj(
                    "role",
                    "classes:" + m,
                    "path",
                    root.resolve("target").resolve(m).resolve("classes").toString()));
        }
        spec.put("root", root.toString());
        spec.put("code", "one");
        spec.put(
                "modules",
                J.list(
                        J.obj("rel", "a", "dir", root.resolve("a").toString()),
                        J.obj("rel", "b", "dir", root.resolve("b").toString())));
    }

    @AfterEach
    void restore() {
        if (wasStore == null) System.clearProperty(STORE);
        else System.setProperty(STORE, wasStore);
    }

    private void rules(String toml) throws IOException {
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), toml);
    }

    /** Compiles {@code public class <name> { <body> }} of {@code pkg} into {@code classes}. */
    private void compile(Path classes, String pkg, String name, String body, String... beside) throws IOException {
        Path source = Files.createTempDirectory(dir, "src").resolve(name + ".java");
        Files.createDirectories(classes);
        List<String> args = new ArrayList<>(List.of("-proc:none", "-d", classes.toString(), source.toString()));
        for (String other : beside) {
            Path f = Files.createTempDirectory(dir, "src")
                    .resolve(other.replaceAll("(?s).*class (\\w+).*", "$1") + ".java");
            Files.writeString(f, other);
            args.add(f.toString());
        }
        Files.writeString(source, "package " + pkg + "; public class " + name + " { " + body + " }\n");
        int rc = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler())
                .run(null, null, null, args.toArray(String[]::new));
        assertThat(rc).isZero();
    }

    private static final String CALLS = "Object id() { return java.util.UUID.randomUUID(); }";

    private record Ran(PackWorkerMain.Outcome outcome, String events, List<Map<String, Object>> diagnostics) {
        List<String> of(String severity) {
            return diagnostics.stream()
                    .filter(d -> severity.equals(J.str(d, "severity")))
                    .map(d -> J.str(d, "message", ""))
                    .toList();
        }
    }

    private Ran run(Map<String, Object> ask) throws Exception {
        Path report = dir.resolve("diagnostics.jsonl");
        Map<String, Object> params = J.obj(
                "cwd",
                root.toString(),
                "stateDir",
                dir.resolve("state").toString(),
                "env",
                env,
                "inputs",
                inputs,
                "outputs",
                J.list(J.obj("name", "diagnostics", "path", report.toString(), "kind", "file")));
        ByteArrayOutputStream events = new ByteArrayOutputStream();
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                events,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        spec.put("guard", ask);
        PackWorkerMain.Outcome outcome = GuardRun.run(new PackWorkerMain.Exec(rpc, "e1", params), spec);
        List<Map<String, Object>> diagnostics = new ArrayList<>();
        for (String line : Files.readAllLines(report)) diagnostics.add(Rpc.asMap(MiniJson.parse(line)));
        return new Ran(outcome, events.toString(StandardCharsets.UTF_8), diagnostics);
    }

    private Ran judge() throws Exception {
        return run(Map.of());
    }

    private Ran freeze(String rule) throws Exception {
        return run(J.obj("freeze", true, "rule", rule, "reason", "being moved"));
    }

    /** What another tool left in a module's own target is neither judged nor written to. */
    @Test
    void theClassesThisPlanCompiledAreJudgedNotThoseLeftInTheModule() throws Exception {
        rules(NO_UUID + SPLIT);
        compile(root.resolve("a/target/classes"), "p.b", "Old", CALLS);
        assertThat(judge().of("error")).isEmpty();
        assertThat(root.resolve("a/target/incremental")).doesNotExist();

        compile(root.resolve("target/a/classes"), "p.b", "New", CALLS);
        assertThat(judge().of("error")).hasSize(2).anySatisfy(m -> assertThat(m).contains("p.b"));
    }

    /** A green verdict stands only for the code that judged it and the rules it judged. */
    @Test
    void aVerdictIsNotReplayedForOtherCodeOrOtherRules() throws Exception {
        rules(NO_UUID);
        judge();
        Path summary = RuleSummaries.file(root, "guard:module:a");
        String first = Files.readString(summary);
        Thread.sleep(5);
        judge();
        assertThat(summary).as("the same inputs replay it").hasContent(first);

        spec.put("code", "two");
        judge();
        String second = Files.readString(summary);
        assertThat(second).as("other judging code judges again").isNotEqualTo(first);

        Path kept = dir.resolve("state/guard-verdicts.json");
        Files.writeString(kept, Files.readString(kept).replace("no-uuid", "another-rule"));
        Thread.sleep(5);
        judge();
        assertThat(summary)
                .as("a verdict of other rules is none of these")
                .content()
                .isNotEqualTo(second);
    }

    /** An edit judges again the lanes that read what it changed, and no other. */
    @Test
    void anEditJudgesAgainOnlyTheLanesThatReadIt() throws Exception {
        rules(NO_UUID + SPLIT + "[guards.no-todo]\nkind = \"text\"\nfiles = [\"**/*.md\"]\npattern = \"TODO\"\n"
                + "hit = \"TODO\"\nmiss = \"x\"\ninstead = \"a ticket\"\nwhy = \"w\"\n");
        Path readme = Files.writeString(root.resolve("README.md"), "one\n");
        assertThat(judge().of("error")).isEmpty();
        assertThat(judgedAgain()).isEmpty();

        Files.writeString(readme, "another line\n");
        assertThat(judgedAgain()).containsExactly("guard:tree");

        // The same class with another body: only its module, and what reads every module, see it.
        compile(root.resolve("target/a/classes"), "p.a", "A", "int one() { return 1; }");
        assertThat(judgedAgain()).containsExactly("guard:module:a", "guard:tree", "guard:workspace");

        // A new class: an allow entry of another module may have named it.
        compile(root.resolve("target/a/classes"), "p.a", "Another", "");
        assertThat(judgedAgain()).containsExactly("guard:module:a", "guard:module:b", "guard:tree", "guard:workspace");

        env.put("CI", "true");
        assertThat(judgedAgain()).containsExactly("guard:module:a", "guard:module:b", "guard:tree", "guard:workspace");
    }

    /** Runs the guard and answers the lanes whose verdict was not a kept one: they wrote their evidence. */
    private List<String> judgedAgain() throws Exception {
        List<String> lanes = List.of("guard:module:a", "guard:module:b", "guard:tree", "guard:workspace");
        Map<String, String> before = new LinkedHashMap<>();
        for (String lane : lanes) before.put(lane, Files.readString(RuleSummaries.file(root, lane)));
        Thread.sleep(5);
        judge();
        List<String> judged = new ArrayList<>();
        for (String lane : lanes) {
            if (!Files.readString(RuleSummaries.file(root, lane)).equals(before.get(lane))) judged.add(lane);
        }
        return judged;
    }

    /** A freeze sees what the judging run sees: the workspace lane's sites are accepted, then green. */
    @Test
    void aFreezeOfAWorkspaceRuleAcceptsWhatTheRunReports() throws Exception {
        rules("[guards.r]\nkind = \"cycles\"\nmatching = \"p.(*)\"\nacross-modules = true\n"
                + "why = \"w\"\nbaseline = true\n");
        Path classes = root.resolve("target/a/classes");
        compile(classes, "p.c", "C", "p.d.D d;", "package p.d; public class D { p.c.C c; }");
        assertThat(judge().of("error")).isNotEmpty();

        assertThat(freeze("r").outcome().status()).isEqualTo("succeeded");

        assertThat(GuardsPresence.baselineFile(root)).content().contains("workspace:c");
        assertThat(judge().of("error")).isEmpty();
    }

    @Test
    void aFreezeOfARuleNoLaneJudgesIsAnError() throws Exception {
        rules("[guards.no-trailers]\nkind = \"commit\"\npattern = \"X-By\"\ninstead = \"none\"\nwhy = \"w\"\n"
                + "baseline = true\n");
        Ran frozen = freeze("no-trailers");
        assertThat(frozen.outcome().status()).isEqualTo("failed");
        assertThat(GuardsPresence.baselineFile(root)).doesNotExist();
    }

    /** A rule nothing judges is said on every run, the replayed one too; one that is judged is not. */
    @Test
    void aRuleNoLaneJudgesIsAWarning() throws Exception {
        rules(NO_UUID
                + "\n[guards.no-trailers]\nkind = \"commit\"\npattern = \"X-By\"\ninstead = \"none\"\nwhy = \"w\"\n");
        for (int i = 0; i < 2; i++) {
            Ran ran = judge();
            assertThat(ran.of("warning"))
                    .singleElement()
                    .satisfies(m -> assertThat(m).contains("not judged"));
            assertThat(ran.outcome().status()).isEqualTo("succeeded");
        }
    }

    @Test
    void aSignatureNoModuleResolvesIsAWarning() throws Exception {
        rules(NO_UUID.replace("randomUUID()\"", "randomUUID()\", \"org.acme.Gone#x()\""));
        Ran ran = judge();
        assertThat(ran.of("warning"))
                .singleElement()
                .satisfies(m -> assertThat(m).contains("org.acme.Gone#x()"));
    }

    /** The evidence of a module that has gone is not this run's: its lane's files go with it. */
    @Test
    void theFilesOfALaneThatNoLongerRunsAreDeleted() throws Exception {
        rules(NO_UUID);
        judge();
        assertThat(RuleSummaries.file(root, "guard:module:b")).exists();
        spec.put("modules", J.list(J.obj("rel", "a", "dir", root.resolve("a").toString())));
        judge();
        assertThat(RuleSummaries.file(root, "guard:module:a")).exists();
        assertThat(RuleSummaries.file(root, "guard:module:b")).doesNotExist();
    }

    /** CI is the caller's, as jkd sent it, not the daemon's. */
    @Test
    void theCallersCiRefusesAFreeze() throws Exception {
        rules(NO_UUID);
        compile(root.resolve("target/a/classes"), "p.a", "Uses", CALLS);
        env.put("CI", "true");
        assertThat(freeze("no-uuid").outcome().status()).isEqualTo("failed");
        assertThat(GuardsPresence.baselineFile(root)).doesNotExist();
        env.clear();
        assertThat(freeze("no-uuid").outcome().status()).isEqualTo("succeeded");
    }

    /** A snapshot only this machine has: a developer's run takes it, the caller's CI and a release do not. */
    @Test
    void aLocallyInstalledSnapshotIsRefusedUnderTheCallersCiAndForARelease() throws Exception {
        rules("[guards.no-snapshots]\nkind = \"depend\"\nno-snapshot = true\nwhy = \"w\"\n");
        Lockfile lock = LockRows.lock(new Lockfile.Artifact(
                "zz.lib:liba:jar:",
                "0.1.0-SNAPSHOT",
                RepositorySpec.LOCAL_INSTALL,
                "sha256:" + "0".repeat(64),
                null,
                List.of(Scope.MAIN),
                List.of(),
                null));
        spec.put("lock", GuardLock.data(Map.of("a", lock, "b", lock), "a", List.of()));
        assertThat(judge().of("error")).isEmpty();

        env.put("CI", "true");
        assertThat(judge().of("error"))
                .as("the developer's green verdict is not replayed")
                .singleElement()
                .satisfies(m -> assertThat(m).contains("zz.lib:liba"));
        env.clear();
        spec.put("release", true);
        assertThat(judge().of("error"))
                .singleElement()
                .satisfies(m -> assertThat(m).contains("which jk release refuses"));
        spec.put("release", false);
        assertThat(judge().of("error")).isEmpty();
    }
}
