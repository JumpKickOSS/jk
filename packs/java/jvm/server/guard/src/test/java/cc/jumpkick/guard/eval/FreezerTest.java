// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.BaselineFile;
import cc.jumpkick.guard.baseline.Entry;
import cc.jumpkick.guard.baseline.RuleBaseline;
import cc.jumpkick.guard.extract.fixture.FixtureBytes;
import cc.jumpkick.guard.extract.fixture.Sample;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.util.FileLocks;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class FreezerTest {

    private static final String RULES = """
            [guards.one-digest]
            kind       = "forbid"
            signatures = ["java.security.MessageDigest#getInstance(**)"]
            instead    = "Hashing"
            why        = "one algorithm table"
            baseline   = true
            """;

    private static Path project(Path dir) throws IOException {
        Path p = Files.createDirectories(dir.resolve("p"));
        Files.writeString(
                p.resolve(ManifestPaths.MANIFEST), "name = \"p\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n");
        Files.writeString(p.resolve(GuardsPresence.RULES_FILE), RULES);
        // The last build's output: the fixture class in the module's classes dir.
        BuildLayout layout = BuildLayout.of(p, JkBuildParser.parse(p.resolve(ManifestPaths.MANIFEST)));
        Path pkg = Files.createDirectories(layout.classesDir().resolve("cc/jumpkick/guard/extract/fixture"));
        Files.write(pkg.resolve("Sample.class"), FixtureBytes.of(Sample.class));
        return p;
    }

    @Test
    void freeze_accepts_the_current_new_sites_with_the_reason(@TempDir Path dir) throws Exception {
        Path p = project(dir);
        Freezer.Result r = Freezer.freeze(p, "one-digest", "PGP needs SHA-1 by spec", false, false, ModuleContexts::of);
        assertThat(r.error()).isNull();
        assertThat(r.accepted()).isEqualTo(1);
        Baseline b = BaselineFile.read(GuardsPresence.baselineFile(p));
        assertThat(b.of("one-digest").entries()).singleElement().satisfies(e -> {
            assertThat(e.key()).startsWith("cc.jumpkick.guard.extract.fixture.Sample#digest()");
            assertThat(e.reason()).isEqualTo("PGP needs SHA-1 by spec");
        });
        assertThat(b.of("one-digest").population()).containsKey("classes");
        // A second freeze has nothing new.
        assertThat(Freezer.freeze(p, "one-digest", "again", false, false, ModuleContexts::of)
                        .accepted())
                .isZero();
    }

    /**
     * A freeze writes the named rule's new entries and nothing else: a stale entry in the same slice,
     * the slice's population, the rule's other slices and every other rule stay byte for byte.
     */
    @Test
    void a_freeze_adds_only_the_new_entries(@TempDir Path dir) throws Exception {
        Path p = project(dir);
        Path file = GuardsPresence.baselineFile(p);
        RuleBaseline sha = new RuleBaseline(
                Map.of("", Map.of("classes", 1L), "other", Map.of("classes", 40L)),
                List.of(
                        new Entry.Site("gone.Gone#m()V -> x", "an old site", ""),
                        new Entry.Site("o.O#m()V -> y", "elsewhere", "other")));
        Baseline before = Baseline.EMPTY
                .with("one-digest", sha)
                .with(
                        "clock",
                        RuleBaseline.of(Map.of("classes", 7L), List.of(new Entry.Site("c.C#t()V -> z", "stale"))));
        BaselineFile.write(file, before);
        List<String> was = Files.readAllLines(file);

        Freezer.Result r = Freezer.freeze(p, "one-digest", "PGP needs SHA-1 by spec", false, false, ModuleContexts::of);

        assertThat(r.error()).isNull();
        assertThat(r.accepted()).isEqualTo(1);
        List<String> now = Files.readAllLines(file);
        assertThat(now).containsSubsequence(was);
        List<String> added = new ArrayList<>(now);
        for (String line : was) added.remove(line);
        assertThat(added).hasSize(3).anySatisfy(l -> assertThat(l).contains("Sample#digest()"));
        assertThat(String.join("\n", added)).contains("PGP needs SHA-1 by spec");
    }

    /** A freeze that examined nothing accepts nothing: it says so, and never "nothing new". */
    @Test
    void a_freeze_with_nothing_to_judge_is_refused(@TempDir Path dir) throws Exception {
        Path p = project(dir);

        Freezer.Result none = Freezer.freeze(
                p, "one-digest", "PGP needs SHA-1 by spec", false, false, (root, lane, rule) -> List.of());
        assertThat(none.error()).contains("one-digest").contains("was not frozen");

        EvalContext empty =
                new EvalContext(Lane.MODULE, p, "", p, List.of(p), () -> FactsIndex.EMPTY, () -> null, List::of);
        Freezer.Result blind = Freezer.freeze(
                p, "one-digest", "PGP needs SHA-1 by spec", false, false, (root, lane, rule) -> List.of(empty));
        assertThat(blind.error()).contains("it examined nothing: ");
        assertThat(GuardsPresence.baselineFile(p)).doesNotExist();
    }

    @Test
    void refusals_no_reason_unknown_rule_and_retire(@TempDir Path dir) throws Exception {
        Path p = project(dir);
        assertThat(Freezer.freeze(p, "one-digest", "", false, false, ModuleContexts::of)
                        .error())
                .contains("-W");
        assertThat(Freezer.freeze(p, "nope", "r", false, false, ModuleContexts::of)
                        .error())
                .contains("no rule `nope`")
                .contains("one-digest");
        assertThat(Freezer.freeze(p, "one-digest", null, true, false, ModuleContexts::of)
                        .error())
                .contains("still declared");
        // Retire a rule that is gone from the file but still in the baseline.
        BaselineFile.write(
                GuardsPresence.baselineFile(p),
                Baseline.EMPTY.with("gone", RuleBaseline.of(Map.of(), List.of(new Entry.Site("x", "r")))));
        Freezer.Result retired = Freezer.freeze(p, "gone", null, true, false, ModuleContexts::of);
        assertThat(retired.error()).isNull();
        assertThat(retired.accepted()).isEqualTo(1);
        assertThat(BaselineFile.read(GuardsPresence.baselineFile(p)).rules()).isEmpty();
    }

    /** A shrink is a question a plain freeze refuses to answer; --accept-scope is the answer, recorded with its reason. */
    @Test
    void a_shrunk_population_is_refused_until_accept_scope_records_it_with_the_reason(@TempDir Path dir)
            throws Exception {
        Path p = project(dir);
        // The baseline remembers a population the tree no longer has: ten classes, and the fixture holds one.
        Path file = GuardsPresence.baselineFile(p);
        BaselineFile.write(file, Baseline.EMPTY.with("one-digest", RuleBaseline.of(Map.of("classes", 10L), List.of())));
        Freezer.Result plain = Freezer.freeze(p, "one-digest", "sites", false, false, ModuleContexts::of);
        assertThat(plain.error()).contains("classes: 10 → ").contains("jk guard freeze one-digest --accept-scope");
        assertThat(BaselineFile.read(file).of("one-digest").population())
                .as("a refused freeze writes nothing")
                .containsEntry("classes", 10L);

        Freezer.Result accepted =
                Freezer.freeze(p, "one-digest", "the sample corpus is one class", false, true, ModuleContexts::of);
        assertThat(accepted.error()).isNull();
        assertThat(accepted.rebased()).isEqualTo(1);
        assertThat(accepted.accepted())
                .as("the fresh site rides the same freeze")
                .isEqualTo(1);
        RuleBaseline after = BaselineFile.read(file).of("one-digest");
        assertThat(after.population()).containsKey("classes").doesNotContainEntry("classes", 10L);
        assertThat(after.scopeReason("")).isEqualTo("the sample corpus is one class");
        assertThat(Files.readString(file)).contains("\nscope-reason = \"the sample corpus is one class\"\n");

        // Nothing shrank and nothing is new: an accept-scope freeze has nothing to record and says so.
        Freezer.Result nothing = Freezer.freeze(p, "one-digest", "again", false, true, ModuleContexts::of);
        assertThat(nothing.error()).isNull();
        assertThat(nothing.rebased()).isZero();
        assertThat(nothing.accepted()).isZero();
    }

    @Test
    void a_rule_without_baseline_true_accepts_no_site(@TempDir Path dir) throws Exception {
        Path p = project(dir);
        Files.writeString(p.resolve(GuardsPresence.RULES_FILE), RULES.replace("baseline   = true\n", ""));
        Freezer.Result r = Freezer.freeze(p, "one-digest", "PGP needs SHA-1 by spec", false, false, ModuleContexts::of);
        assertThat(r.error()).contains("has no baseline = true");
        assertThat(r.accepted()).isZero();
        assertThat(GuardsPresence.baselineFile(p)).doesNotExist();
    }

    /**
     * The floor is every rule's: one that tolerates no site has its smaller corpus accepted too, and
     * only that. While it finds a site, nothing is written.
     */
    @Test
    void accept_scope_rebases_a_rule_that_tolerates_no_site(@TempDir Path dir) throws Exception {
        Path p = project(dir);
        Path file = GuardsPresence.baselineFile(p);
        Path rules = p.resolve(GuardsPresence.RULES_FILE);
        String intolerant = RULES.replace("baseline   = true\n", "");
        RuleBaseline ten = RuleBaseline.of(Map.of("classes", 10L), List.of(new Entry.Site("x.X#m()V -> y", "old")));
        BaselineFile.write(file, Baseline.EMPTY.with("one-digest", ten));
        String was = Files.readString(file);

        Files.writeString(rules, intolerant);
        Freezer.Result red = Freezer.freeze(p, "one-digest", "fewer classes", false, true, ModuleContexts::of);
        assertThat(red.error()).contains("tolerates no site").contains("finds 1");
        assertThat(Files.readString(file)).isEqualTo(was);

        Files.writeString(rules, intolerant.replace("getInstance(**)", "isEqual(**)"));
        Freezer.Result plain = Freezer.freeze(p, "one-digest", "fewer classes", false, false, ModuleContexts::of);
        assertThat(plain.error()).contains("has no baseline = true");
        Freezer.Result accepted = Freezer.freeze(p, "one-digest", "fewer classes", false, true, ModuleContexts::of);
        assertThat(accepted.error()).isNull();
        assertThat(accepted.accepted()).isZero();
        assertThat(accepted.rebased()).isEqualTo(1);
        RuleBaseline after = BaselineFile.read(file).of("one-digest");
        assertThat(after.population()).containsKey("classes").doesNotContainEntry("classes", 10L);
        assertThat(after.scopeReason("")).isEqualTo("fewer classes");
        assertThat(after.entries()).as("entries are not the scope's").hasSize(1);
    }

    /** A freeze waits for whoever holds the baseline lock, so it never writes over their write. */
    @Test
    void freeze_waits_for_the_baseline_lock(@TempDir Path dir) throws Exception {
        Path p = project(dir);
        CountDownLatch held = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        Thread holder = Thread.ofPlatform().start(() -> {
            try {
                FileLocks.withLock(GuardsPresence.baselineLock(p), () -> {
                    held.countDown();
                    try {
                        release.await();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                });
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
        });
        assertThat(held.await(10, TimeUnit.SECONDS)).isTrue();
        CompletableFuture<Freezer.Result> freeze = CompletableFuture.supplyAsync(() -> {
            try {
                return Freezer.freeze(p, "one-digest", "PGP needs SHA-1 by spec", false, false, ModuleContexts::of);
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
        });
        Thread.sleep(500);
        assertThat(freeze).as("the freeze waits while the lock is held").isNotDone();
        release.countDown();
        assertThat(freeze.get(30, TimeUnit.SECONDS).accepted()).isEqualTo(1);
        holder.join();
    }
}
