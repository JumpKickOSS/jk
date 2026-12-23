// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.util.MinimalToml;
import java.util.List;
import java.util.Map;

/**
 * {@code [java.resources] source-templates} and {@code from-classes} as {@link JkBuildRenderer} writes
 * them: one inline table per entry.
 */
final class SourceTemplatesToml {

    private SourceTemplatesToml() {}

    static void render(StringBuilder sb, List<BuildBlock.SourceTemplate> templates) {
        if (templates.isEmpty()) return;
        sb.append("source-templates = [\n");
        for (BuildBlock.SourceTemplate t : templates) {
            sb.append("  { from = ").append(MinimalToml.quote(t.from()));
            if (t.to() != null) sb.append(", to = ").append(MinimalToml.quote(t.to()));
            if (!t.replace().isEmpty()) {
                sb.append(", replace = {");
                String sep = " ";
                for (Map.Entry<String, String> r : t.replace().entrySet()) {
                    sb.append(sep)
                            .append(MinimalToml.quote(r.getKey()))
                            .append(" = ")
                            .append(MinimalToml.quote(r.getValue()));
                    sep = ", ";
                }
                sb.append(" }");
            }
            sb.append(" },\n");
        }
        sb.append("]\n");
    }

    static void renderFromClasses(StringBuilder sb, List<BuildBlock.ClassResource> copies) {
        if (copies.isEmpty()) return;
        sb.append("from-classes = [\n");
        for (BuildBlock.ClassResource c : copies) {
            sb.append("  { from = ")
                    .append(MinimalToml.quote(c.from()))
                    .append(", to = ")
                    .append(MinimalToml.quote(c.to()))
                    .append(" },\n");
        }
        sb.append("]\n");
    }
}
