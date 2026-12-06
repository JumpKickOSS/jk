// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestTranslation;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.function.BiPredicate;
import java.util.regex.Pattern;

/**
 * The {@code [java.lint]} table jk's importer writes for a build's Checkstyle, SpotBugs or PMD. The pack
 * runs it through jk's lint plugin ({@link Plugins}) under {@code jk guard}, and the report says so
 * once ({@link LintVerb}); a pack laid down without that plugin reads the
 * table as one no installed plugin reads, so a project imported with it would never build: then
 * the import takes the table out of the manifests it wrote and says so in place of the importer's
 * own row. The build file keeps the tools' configuration.
 */
final class ImportedLint {

    private ImportedLint() {}

    /** The importer's row for the table, which is not true of what this pack writes. */
    static final String IMPORTER_ROW = "lint plugins: became [java.lint]";

    private static final Pattern LINT_HEADER =
            Pattern.compile("^\\s*\\[\\s*\"?java\"?\\s*\\.\\s*\"?lint\"?\\s*(\\.[^\\]]*)?\\]\\s*(#.*)?$");
    private static final Pattern ANY_HEADER = Pattern.compile("^\\s*\\[\\[?[^\\[\\]]+\\]\\]?\\s*(#.*)?$");

    /** How jk's model refuses the table it reads as {@code [lint]} (ManifestBuild's unowned-table check). */
    static final String REFUSAL = "[lint]: no installed plugin reads this table";

    /** The report's one line on where a kept table runs ({@link LintVerb}). */
    static final String RUNS_UNDER_GUARD = "lint ([java.lint]): runs under `jk guard` and `jk test -g`, not"
            + " `jk build` or `jk test`; run-on = \"build\" in [java.lint] lints in every build too";

    /** Whether reading {@code text} (manifest {@code toml}) refuses its [java.lint] table. */
    static boolean refuses(Path toml, String text) {
        try {
            JkBuildParser.parseLocal(ManifestTranslation.toFlat(text, false), toml);
            return false;
        } catch (JkBuildParseException e) {
            return String.valueOf(e.getMessage()).contains(REFUSAL);
        } catch (RuntimeException other) {
            return false;
        }
    }

    /**
     * {@code issues} with {@code [java.lint]} taken out of every manifest in {@code manifests} that
     * this pack's reading refuses for it: the importer's row
     * replaced by one naming what was left out.
     */
    static List<String> drop(List<Path> manifests, List<String> issues) throws IOException {
        return drop(manifests, issues, ImportedLint::refuses);
    }

    static List<String> drop(List<Path> manifests, List<String> issues, BiPredicate<Path, String> refused)
            throws IOException {
        boolean dropped = false;
        for (Path m : manifests) {
            String text = Files.readString(m, StandardCharsets.UTF_8);
            String out = without(text);
            if (!out.equals(text) && refused.test(m, text)) {
                Files.writeString(m, out, StandardCharsets.UTF_8);
                dropped = true;
            }
        }
        if (!dropped) return kept(issues);
        List<String> out = new ArrayList<>();
        for (String issue : issues) {
            if (!issue.startsWith(IMPORTER_ROW)) out.add(issue);
        }
        out.add("lint plugins (Checkstyle, SpotBugs, PMD): [java.lint] not written; jk's lint plugin is not laid down"
                + " beside the Java pack, and a build would refuse the table. Their configuration stays in the build"
                + " file");
        return out;
    }

    /** {@code issues} with {@link #RUNS_UNDER_GUARD} once after them where the importer wrote the table. */
    private static List<String> kept(List<String> issues) {
        if (issues.stream().noneMatch(i -> i.startsWith(IMPORTER_ROW))) return issues;
        List<String> out = new ArrayList<>(issues);
        out.add(RUNS_UNDER_GUARD);
        return out;
    }

    /** {@code toml} without its {@code [java.lint]} and {@code [java.lint.*]} tables. */
    static String without(String toml) {
        StringBuilder out = new StringBuilder(toml.length());
        boolean skipping = false;
        for (String line : toml.split("(?<=\n)", -1)) {
            String bare = line.strip();
            if (ANY_HEADER.matcher(bare).matches())
                skipping = LINT_HEADER.matcher(bare).matches();
            if (!skipping) out.append(line);
        }
        return out.toString();
    }
}
