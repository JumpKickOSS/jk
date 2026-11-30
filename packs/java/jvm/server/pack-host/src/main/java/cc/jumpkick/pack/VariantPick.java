// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Variants;
import cc.jumpkick.plugin.manifest.VariantApply;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The build variants a request selects ({@code request.variants}: {@code jk build --variant
 * contentType=demo}), folded into a member's model as jk's engine folds them ({@link
 * VariantApply}: each selected value's {@code extra-src}, its dependencies, its plugin overlays).
 * The lock solves every value's dependencies at once ({@link Variants#unionDependencies}), so one
 * lock serves each variant, and the classpaths are the selected value's rows of it. A dimension
 * with no default must be selected, except under {@code jk guard}, which takes its first value as
 * jk's guard run did.
 */
final class VariantPick {

    private VariantPick() {}

    /**
     * jk's wire selection ({@code release|contentType=demo}) of the request's variants, each
     * {@code <dimension>=<value>} or a bare value (the one custom dimension's), comma-separated or
     * repeated; {@code build-type=<name>} picks the build type.
     */
    static String selector(List<String> variants) {
        String buildType = null;
        Map<String, String> dims = new LinkedHashMap<>();
        for (String raw : variants) {
            for (String part : raw.split(",")) {
                if (part.isBlank()) continue;
                int eq = part.indexOf('=');
                String dim = eq > 0 ? part.substring(0, eq).trim() : "*";
                String value = (eq > 0 ? part.substring(eq + 1) : part).trim();
                if ("build-type".equals(dim)) buildType = value;
                else dims.put(dim, value);
            }
        }
        StringBuilder sel = new StringBuilder(buildType == null ? "" : buildType);
        for (Map.Entry<String, String> e : dims.entrySet()) {
            if (sel.length() > 0) sel.append('|');
            sel.append(e.getKey()).append('=').append(e.getValue());
        }
        return sel.toString();
    }

    /**
     * {@code m} with the request's selection folded in; {@code m} itself when it declares no
     * variants. A selection that cannot build it (an unselected dimension with no default, a value
     * it does not declare) throws jk's {@code JkBuildParseException}, whose message names it.
     */
    static Members.Member apply(
            Members.Member m, String verb, Map<String, Object> request, @Nullable Map<String, String> env) {
        JkBuild b = m.build();
        if (b.variants().isEmpty()) return m;
        Variants.Selection selection = Variants.Selection.parse(selector(J.strs(request, "variants")))
                .withFirstUnselected("guard".equals(verb));
        JkBuild applied = VariantApply.apply(b, m.dir(), selection, env == null ? Map.of() : env);
        return new Members.Member(
                m.id(),
                m.dir(),
                applied,
                m.simpleLayout(),
                m.name(),
                m.version(),
                m.mainSiblings(),
                m.testSiblings(),
                m.assetSiblings(),
                m.testOutputSiblings(),
                m.fixtureSiblings(),
                m.rootGroup(),
                m.javaRoot());
    }
}
