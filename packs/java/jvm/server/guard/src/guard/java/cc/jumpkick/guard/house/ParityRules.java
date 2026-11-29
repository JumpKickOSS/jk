// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import cc.jumpkick.guard.api.Fixture;
import cc.jumpkick.guard.api.Guard;
import cc.jumpkick.guard.api.GuardSuite;
import cc.jumpkick.guard.api.Scope;
import cc.jumpkick.guard.api.Text;
import cc.jumpkick.guard.api.TextSite;
import cc.jumpkick.guard.api.Violations;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The parity letters whose two sides the closed extractor vocabulary cannot both read: the
 * bootstrap pin against the lock and the root manifest, the version literal against the release.
 * Each reads exactly what the gate compares and reports the site; the engine owns the baseline,
 * the {@code code} and the rendering. The docs, workflow and script rules of the Java-only
 * repository stayed there with their subjects.
 */
@GuardSuite(scope = Scope.WORKSPACE)
final class ParityRules {

    private static String text(Text text, String path) {
        return String.join("\n", text.lines(path));
    }

    private static @Nullable String textOrNull(Text text, String path) {
        try {
            return text(text, path);
        } catch (RuntimeException absent) {
            return null;
        }
    }

    private static final String MANIFEST = "jk.toml";
    /** The one place the release that builds this tree is written; every build of it reads it. */
    private static final String BOOTSTRAP_PIN = ".jk/ci/ci-bootstrap-version";
    /** The bridge commit the pinned release builds while it cannot build the tree itself. */
    private static final String BOOTSTRAP_READER = ".jk/ci/ci-bootstrap-reader";

    private static final Pattern COMMIT_SHA = Pattern.compile("[0-9a-f]{40}");
    private static final Pattern RELEASE_VERSION = Pattern.compile("\\d+\\.\\d+\\.\\d+");
    private static final Pattern TREE_VERSION = Pattern.compile("(?m)^version\\s*=\\s*\"(\\d+\\.\\d+\\.\\d+)");

    /** True when release version {@code a} is newer than {@code b}, both {@code x.y.z}. */
    private static boolean newer(String a, String b) {
        String[] as = a.split("\\.");
        String[] bs = b.split("\\.");
        for (int i = 0; i < 3; i++) {
            int d = Integer.parseInt(as[i]) - Integer.parseInt(bs[i]);
            if (d != 0) return d > 0;
        }
        return false;
    }

    // ---- G105 (and G57's pin arms) -----------------------------------------------------------

    private static final String LOCK = "jk-lock.toml";
    private static final Pattern LOCK_FLOOR_LINE = Pattern.compile("(?m)^jk-min\\s*=\\s*\"([^\"]*)\"");

    @Guard(
            id = "bootstrap-pin-reads-tree",
            why =
                    "the release " + BOOTSTRAP_PIN
                            + " pins is the only jk that builds this tree from nothing, so it is one release version, never newer than the tree it was cut from, and the lock's jk-min floor never exceeds it: a tree requiring a newer jk than the one bootstrapping it has no hosted bootstrap (the lock schema itself is G86's)",
            instead =
                    "reader first, writer second (packs/java/README.md, \"The bootstrap chain\"): host a release that satisfies the floor, move the pin to it, and only then let the tree require it")
    @Fixture("server/guard/fixtures/bootstrap-pin-reads-tree")
    void bootstrapPinReadsTree(Text text, Violations v) {
        String pin = textOrNull(text, BOOTSTRAP_PIN);
        if (pin == null) {
            v.add(
                    new TextSite(BOOTSTRAP_PIN, 0, BOOTSTRAP_PIN),
                    BOOTSTRAP_PIN + " is missing — the release that builds this tree is written there once and read by"
                            + " every build of it");
            v.population(1);
            return;
        }
        String release = pin.strip();
        if (!RELEASE_VERSION.matcher(release).matches()) {
            v.add(
                    new TextSite(BOOTSTRAP_PIN, 1, release),
                    BOOTSTRAP_PIN + " must hold exactly one release version (x.y.z), not '" + release + "'");
            v.population(1);
            return;
        }
        String reader = textOrNull(text, BOOTSTRAP_READER);
        if (reader != null && !COMMIT_SHA.matcher(reader.strip()).matches())
            v.add(
                    new TextSite(BOOTSTRAP_READER, 1, reader.strip()),
                    BOOTSTRAP_READER + " must hold one full commit sha, not '" + reader.strip() + "'");
        String manifest = textOrNull(text, MANIFEST);
        Matcher treeVersion = TREE_VERSION.matcher(manifest == null ? "" : manifest);
        if (treeVersion.find() && newer(release, treeVersion.group(1)))
            v.add(
                    new TextSite(BOOTSTRAP_PIN, 1, release),
                    BOOTSTRAP_PIN + " names " + release + ", newer than this tree's own " + treeVersion.group(1)
                            + " — a bootstrap release is cut from a tree, so it is never ahead of one");
        String lock = textOrNull(text, LOCK);
        // A tree with no lock states no floor.
        if (lock == null) {
            v.population(1);
            return;
        }
        Matcher floor = LOCK_FLOOR_LINE.matcher(lock);
        if (floor.find() && RELEASE_VERSION.matcher(floor.group(1)).matches() && newer(floor.group(1), release))
            v.add(
                    new TextSite(LOCK, lineOf(lock, floor.start()), floor.group()),
                    LOCK + " requires jk " + floor.group(1) + " (jk-min) and the bootstrap pin " + release
                            + " is older, so the one release meant to build this tree refuses it");
        v.population(2);
    }

    // ---- G112 --------------------------------------------------------------------------------

    /** What the jk CI builds this tree with reads at the top of the lock, from packs/java/bootstrap-reads.sh. */
    private static final String BOOTSTRAP_READS = ".jk/ci/bootstrap-reads.txt";

    private static final Pattern READS_SOURCE = Pattern.compile("(?m)^source\\s*=\\s*([0-9a-f]{40})\\s*$");
    private static final Pattern LOCK_TABLE = Pattern.compile("^\\[\\[?([A-Za-z0-9_-]+)");
    private static final Pattern LOCK_KEY = Pattern.compile("^([A-Za-z0-9_-]+)\\s*=");

    @Guard(
            id = "bootstrap-reads-lock",
            why = "CI builds this tree with the release " + BOOTSTRAP_PIN + " pins, or with the bridge "
                    + BOOTSTRAP_READER + " names while one is set, and that jk refuses a lock whose top-level"
                    + " keys it does not read; " + BOOTSTRAP_READS + " records the keys it reads. A changed reading"
                    + " of a key it knows is invisible here and needs a jk-min floor (G105)",
            instead = "reader first, writer second (packs/java/README.md, \"The bootstrap chain\"): host a release"
                    + " that reads the key and move the pin to it, or name a bridge commit that does in "
                    + BOOTSTRAP_READER + "; then run packs/java/bootstrap-reads.sh <commit> <jk-java clone> and"
                    + " only then let the tree write the key")
    @Fixture("server/guard/fixtures/bootstrap-reads-lock")
    void bootstrapReadsLock(Text text, Violations v) {
        String pin = textOrNull(text, BOOTSTRAP_PIN);
        String lock = textOrNull(text, LOCK);
        // A missing pin is bootstrap-pin-reads-tree's finding; a tree with no lock carries no keys.
        if (pin == null || lock == null) {
            v.population(0);
            return;
        }
        String reads = textOrNull(text, BOOTSTRAP_READS);
        if (reads == null) {
            v.add(
                    new TextSite(BOOTSTRAP_READS, 0, BOOTSTRAP_READS),
                    BOOTSTRAP_READS
                            + " is missing: run packs/java/bootstrap-reads.sh <commit> <jk-java clone> for the jk CI"
                            + " bootstraps with");
            v.population(1);
            return;
        }
        String reader = textOrNull(text, BOOTSTRAP_READER);
        Matcher source = READS_SOURCE.matcher(reads);
        if (reader != null && (!source.find() || !source.group(1).equals(reader.strip())))
            v.add(
                    new TextSite(BOOTSTRAP_READS, 0, BOOTSTRAP_READS),
                    BOOTSTRAP_READS + " does not record the bridge " + reader.strip() + " that " + BOOTSTRAP_READER
                            + " names: run packs/java/bootstrap-reads.sh " + reader.strip() + " <jk-java clone>");
        Set<String> known = new HashSet<>();
        for (String line : reads.lines().toList()) {
            String key = line.strip();
            if (!key.isEmpty() && !key.startsWith("#") && !key.startsWith("source")) known.add(key);
        }
        String reading = reader != null ? "the bridge " + reader.strip() : "jk " + pin.strip();
        Set<String> reported = new HashSet<>();
        boolean inTable = false;
        List<String> lines = lock.lines().toList();
        for (int i = 0; i < lines.size(); i++) {
            String line = lines.get(i);
            Matcher table = LOCK_TABLE.matcher(line);
            String key = null;
            if (table.find()) {
                key = table.group(1);
                inTable = true;
            } else if (!inTable) {
                Matcher scalar = LOCK_KEY.matcher(line);
                if (scalar.find()) key = scalar.group(1);
            }
            if (key != null && !known.contains(key) && reported.add(key))
                v.add(
                        new TextSite(LOCK, i + 1, line),
                        LOCK + " carries `" + key + "`, which " + reading
                                + " does not read: the jk CI bootstraps with refuses this lock");
        }
        v.population(2);
    }

    /** The 1-based line holding {@code offset} in {@code text}. */
    private static int lineOf(String text, int offset) {
        int line = 1;
        for (int i = 0; i < offset; i++) if (text.charAt(i) == '\n') line++;
        return line;
    }

    // ---- G106 --------------------------------------------------------------------------------

    private static final String JK_VERSION = "shared/jk-api/src/main/java/cc/jumpkick/model/JkVersion.java";
    private static final Pattern JK_VERSION_LITERAL = Pattern.compile("String VERSION\\s*=\\s*\"([^\"]+)\"");

    @Guard(
            id = "jk-version-parity",
            why =
                    "the build stamps JkVersion.VERSION from the root jk.toml version, so a typed literal can only drift from the version the jars are named by, and the client refuses an engine jar built beside it",
            instead =
                    "drop the literal: JkVersion reads the version the build stamps, so bumping the root jk.toml version is the whole edit")
    @Fixture("server/guard/fixtures/jk-version-parity")
    void jkVersionParity(Text text, Violations v) {
        String manifest = textOrNull(text, MANIFEST);
        String source = textOrNull(text, JK_VERSION);
        // A tree without JkVersion is not jk's own and states nothing to check.
        if (manifest == null || source == null) {
            v.population(0);
            return;
        }
        List<String> lines = text.lines(JK_VERSION);
        for (int i = 0; i < lines.size(); i++) {
            Matcher m = JK_VERSION_LITERAL.matcher(lines.get(i));
            if (m.find())
                v.add(
                        new TextSite(JK_VERSION, i + 1, m.group()),
                        "JkVersion.VERSION is typed as " + m.group(1) + "; the build stamps it from " + MANIFEST
                                + ", so a literal can only drift from it");
        }
        v.population(1);
    }

    // ---- G113 --------------------------------------------------------------------------------

    private static final List<String> SDK_MANIFESTS = List.of("shared/host/jk.toml", "shared/plugin-sdk/jk.toml");
    private static final Pattern OWN_VERSION = Pattern.compile("^version\\s*=");

    @Guard(
            id = "sdk-version-is-the-release",
            why =
                    "a plugin pins jk-plugin-sdk at the jk release it targets, so the SDK and the jk-host it depends on publish under the workspace version; an own `version` drifts the moment the release moves",
            instead = "drop the `version` key and inherit the root jk.toml version")
    @Fixture("server/guard/fixtures/sdk-version-is-the-release")
    void sdkVersionIsTheRelease(Text text, Violations v) {
        int population = 0;
        for (String manifest : SDK_MANIFESTS) {
            if (textOrNull(text, manifest) == null) continue;
            population++;
            List<String> lines = text.lines(manifest);
            // Top-level keys only: the first table header ends them.
            for (int i = 0; i < lines.size() && !lines.get(i).startsWith("["); i++)
                if (OWN_VERSION.matcher(lines.get(i)).find())
                    v.add(
                            new TextSite(manifest, i + 1, lines.get(i)),
                            manifest + " declares its own version; the SDK publishes under the release's");
        }
        v.population(population);
    }
}
