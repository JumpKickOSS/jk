// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.validate;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;

/**
 * The test-tag tier table and its two invariants. Tags are cost: every root
 * {@code [test.suites.<name>]} that claims tests by tag is a tier of its own ({@code jk test -s
 * <name>}, the built-in {@code integration} suite among them), and the default suite, which keeps
 * what no suite claims, is the fast tier ({@code jk test}). Every subset of the tag vocabulary must
 * be run by exactly one tier: no two suites may run one test unless a suite's {@code exclude-tags}
 * settles it, and no claimed test may be left to none — exhaustive over {@code 2^|vocabulary|}, refused past
 * sixteen tags rather than enumerated — and every {@code @Tag} a compiled test carries must be a
 * tag some tier owns, or it runs in the fast tier by default, which is how a typo becomes a slow
 * {@code jk test}. Reports under the reserved code {@code tiers}.
 */
public final class TierPartition {

    public static final String CODE = "tiers";
    static final String FAST_TIER = "jk test";
    static final String SUITE_TIER = "jk test -s ";

    private TierPartition() {}

    /** JUnit's own tag semantics: runs when the include set is empty or intersects, and exclude does not. */
    public record Tier(String name, Set<String> include, Set<String> exclude) {}

    /**
     * The tiers a manifest declares, the vocabulary they own, and the tags that are scheduling
     * rather than routing.
     *
     * @param scheduling the root's {@code [test] serial-tags}. A tag there says <em>how</em> a
     *     class is run — alone, off the sharded pool — not <em>which tier</em> runs it, so it is
     *     exempt from the ownership arm. The routing arms still see the class's other tags; a class
     *     whose only tag is a scheduling one routes as an untagged test does, into the fast tier,
     *     which is what it is — a fast-tier test that happens to need the pool to itself.
     */
    public record Table(List<Tier> tiers, List<String> vocabulary, List<String> scheduling) {
        public static final Table EMPTY = new Table(List.of(), List.of(), List.of());
    }

    /**
     * The tier table the root manifest's suites declare; {@link Table#EMPTY} when there is no
     * manifest or no table claims tests by tag (a project that routes no tag has no tiers to check).
     */
    public static Table table(Path root) {
        Path manifest = ManifestPaths.manifestIn(root);
        if (!Files.isRegularFile(manifest)) return Table.EMPTY;
        List<Tier> tiers = new ArrayList<>();
        Set<String> vocabulary = new TreeSet<>();
        Set<String> scheduling = new TreeSet<>();
        try {
            JkBuild build = JkBuildParser.parse(manifest);
            if (build.build().testSuites().values().stream()
                    .allMatch(s -> s.tags().isEmpty())) return Table.EMPTY;
            scheduling.addAll(build.build().testSerialTags());
            Set<String> claimed = new LinkedHashSet<>();
            for (Map.Entry<String, DeclaredSuite> e : build.build().runSuites().entrySet()) {
                DeclaredSuite suite = e.getValue();
                if (suite.tags().isEmpty()) continue;
                claimed.addAll(suite.tags());
                tiers.add(new Tier(
                        SUITE_TIER + e.getKey(),
                        new LinkedHashSet<>(suite.tags()),
                        new LinkedHashSet<>(suite.excludeTags())));
            }
            tiers.addFirst(new Tier(FAST_TIER, Set.of(), claimed));
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (IOException | RuntimeException e) {
            // a manifest that does not parse has its own diagnostics upstream of every guard lane
            return Table.EMPTY;
        }
        for (Tier t : tiers) {
            vocabulary.addAll(t.include());
            vocabulary.addAll(t.exclude());
        }
        return new Table(tiers, List.copyOf(vocabulary), List.copyOf(scheduling));
    }
}
