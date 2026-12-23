// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lint;

import java.util.Locale;
import org.jspecify.annotations.Nullable;

/**
 * The tools {@code [java.lint]} runs, each one step named {@code lint-<tool>} forking one
 * step-dependency artifact — the tool's runtime closure — and writing one XML report the step
 * reads back.
 */
public enum LintTool {
    CHECKSTYLE("com.puppycrawl.tools.checkstyle.Main", "checkstyle.xml"),
    PMD("net.sourceforge.pmd.cli.PmdCli", "pmd.xml"),
    SPOTBUGS("edu.umd.cs.findbugs.FindBugs2", "spotbugs.xml"),
    DETEKT("io.gitlab.arturbosch.detekt.cli.Main", "detekt.xml");

    private final String main;
    private final String report;

    LintTool(String main, String report) {
        this.main = main;
        this.report = report;
    }

    /** The tool's name in the table, the manifest and the step: {@code checkstyle}, {@code pmd}, …. */
    public String id() {
        return name().toLowerCase(Locale.ROOT);
    }

    /** The step of one {@code [java.lint.<run>]} Checkstyle run: {@code lint-checkstyle-<run>}; the table's own for null. */
    public String stepName(@Nullable String run) {
        return "lint-" + id() + (run == null ? "" : "-" + run);
    }

    /** The class the forked JVM runs. */
    public String main() {
        return main;
    }

    /** The report file the tool writes under the step's output dir. */
    public String report() {
        return report;
    }

    /** The output dir of one {@code [java.lint.<run>]} run: {@code lint/checkstyle-<run>}; the table's own for null. */
    public String out(@Nullable String run) {
        return "lint/" + id() + (run == null ? "" : "-" + run);
    }
}
