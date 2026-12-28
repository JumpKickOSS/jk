// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.config.KotlincArgs;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The arguments another build gives one of its Kotlin compiles: {@code args} as {@code [java.kotlinc]}
 * takes them, and {@code refused}, those it cannot, each with why.
 */
public record ImportedKotlinc(List<String> args, Map<String, String> refused) {

    public static final String WERROR = "-Werror";

    /**
     * {@code given}, of a build whose compiler is {@code declared}, for the compiler the import {@code
     * wrote} (null: none, and the module compiles with jk's own).
     */
    public static ImportedKotlinc of(List<String> given, @Nullable String declared, @Nullable VersionSelector wrote) {
        KotlincArgs.Split split = KotlincArgs.split(given);
        Map<String, String> refused = new LinkedHashMap<>(split.refused());
        String compiler = wrote == null
                ? LanguageCompiler.KOTLIN.standard()
                : wrote instanceof VersionSelector.Exact exact ? exact.version() : wrote.raw();
        List<String> kept = new ArrayList<>();
        List<String> all = split.kept();
        for (int i = 0; i < all.size(); i++) {
            String arg = all.get(i);
            String name = KotlincArgs.name(arg);
            boolean pair = i + 1 < all.size() && !all.get(i + 1).startsWith("-");
            if (!arg.startsWith("-")) {
                if (!arg.isBlank()) refused.put(arg, "it is no kotlinc argument");
                continue;
            }
            List<String> option = pair ? List.of(arg, all.get(++i)) : List.of(arg);
            if (name.equals("-language-version") || name.equals("-api-version")) {
                String version = KotlincArgs.value(option, name);
                String oldest = KotlinResolver.oldestLanguage(compiler);
                if (version != null && Versions.compare(version, oldest) < 0) {
                    refused.put(name + " " + version, "Kotlin " + compiler + " takes " + oldest + " or later");
                } else if (KotlincArgs.value(kept, name) == null) {
                    kept.addAll(option);
                }
            } else if (arg.equals(WERROR) && declared != null && !declared.equals(compiler)) {
                refused.put(
                        WERROR,
                        "jk compiles with Kotlin " + compiler + ", not " + declared + ", whose warnings differ");
            } else if (Collections.indexOfSubList(kept, option) < 0) {
                kept.addAll(option);
            }
        }
        return new ImportedKotlinc(List.copyOf(kept), refused);
    }

    /** This with {@code more} refused as well. */
    public ImportedKotlinc refusing(Collection<String> more, String why) {
        Map<String, String> all = new LinkedHashMap<>(refused);
        for (String arg : more) all.put(arg, why);
        return new ImportedKotlinc(args, all);
    }

    public ImportedKotlinc without(String arg) {
        return new ImportedKotlinc(args.stream().filter(a -> !a.equals(arg)).toList(), refused);
    }

    /** The arguments of both compiles as {@code [java.kotlinc]}, and a row of {@code what} for each reason one was refused. */
    public static KotlincConfig table(
            String what, ImportedKotlinc main, ImportedKotlinc test, ImportReport.Builder report) {
        Map<String, String> refused = new LinkedHashMap<>(main.refused());
        refused.putAll(test.refused());
        Map<String, List<String>> byReason = new LinkedHashMap<>();
        refused.forEach((arg, why) ->
                byReason.computeIfAbsent(why, w -> new ArrayList<>()).add(arg));
        byReason.forEach((why, args) -> report.warning(what + " " + String.join(" ", args) + ": not imported; " + why));
        return KotlincConfig.of(main.args(), test.args());
    }
}
