// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.BuildBlock;
import java.util.List;

/** The {@code [test]} keys of a build's declared test selection, and the {@code [jar]} table, as TOML. */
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

    /** {@code [jar] exclude}, when the build excludes anything from its jar. */
    static void renderJar(StringBuilder sb, List<String> exclude) {
        if (!exclude.isEmpty())
            sb.append("\n[jar]\nexclude = ")
                    .append(JkBuildRenderer.list(exclude))
                    .append('\n');
    }
}
