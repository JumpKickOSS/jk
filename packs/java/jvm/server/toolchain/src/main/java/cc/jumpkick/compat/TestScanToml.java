// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.BuildBlock;
import java.util.List;

/**
 * The {@code [java.test]} keys of a build's declared test selection, the {@code include-src} /
 * {@code exclude-src} source globs of {@code [java.build]} and {@code [java.test]}, and the {@code
 * [java.jar]} table, as TOML.
 */
final class TestScanToml {

    private TestScanToml() {}

    /** {@code include-classes}, {@code nested-classes} and {@code on-jar}, each when set. */
    static void render(StringBuilder sb, BuildBlock.TestScan scan) {
        if (!scan.includeClasses().isEmpty())
            sb.append("include-classes = ")
                    .append(JkBuildRenderer.list(scan.includeClasses()))
                    .append('\n');
        if (scan.nestedClasses()) sb.append("nested-classes = true\n");
        if (scan.onJar()) sb.append("on-jar = true\n");
    }

    /** {@code include-src} and {@code exclude-src}, each when set. */
    static void renderSources(StringBuilder sb, List<String> include, List<String> exclude) {
        if (!include.isEmpty())
            sb.append("include-src = ").append(JkBuildRenderer.list(include)).append('\n');
        if (!exclude.isEmpty())
            sb.append("exclude-src = ").append(JkBuildRenderer.list(exclude)).append('\n');
    }

    /** {@code [java.jar] exclude}, when the build excludes anything from its jar. */
    static void renderJar(StringBuilder sb, List<String> exclude) {
        if (!exclude.isEmpty())
            sb.append(JkBuildRenderer.header("jar"))
                    .append("exclude = ")
                    .append(JkBuildRenderer.list(exclude))
                    .append('\n');
    }
}
