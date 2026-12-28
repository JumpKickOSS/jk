// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.KotlincArgs;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.Profile;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The arguments a member gives one of its Kotlin compiles ({@code own}: the active profile's {@code
 * kotlinc}, then {@code [java.kotlinc] args}, or {@code [java.kotlinc.test]}'s for the tests), and
 * the list kotlinc gets with jk's beside them. All of it is in the compile's key.
 */
record KotlinArgs(List<String> own) {

    private static final String LANGUAGE = "-language-version";
    private static final String API = "-api-version";
    private static final String WERROR = "-Werror";

    static KotlinArgs of(JkBuild b, @Nullable Profile profile, Part part) {
        List<String> own = new ArrayList<>(profile == null ? List.of() : profile.kotlincArgs());
        KotlincConfig kotlinc = b.build().kotlinc();
        own.addAll((part == Part.TESTS ? kotlinc.forTests() : kotlinc).args());
        return new KotlinArgs(List.copyOf(own));
    }

    /**
     * The compile's arguments: {@code -no-stdlib}; when {@code stdlib}, the member's, is older than
     * the compiler, the {@code -api-version} of that library ({@link KotlinResolver#apiVersionFor}),
     * unless the member says one or a language version older still; what the carried build plugins
     * {@code contribute}, less what the member says itself; then the member's.
     */
    List<String> compile(String compiler, @Nullable String stdlib, List<String> contributed) {
        List<String> args = new ArrayList<>();
        // The in-process compiler has no Kotlin home to supply the stdlib: it rides the classpath.
        args.add("-no-stdlib");
        String api = stdlib == null ? null : KotlinResolver.apiVersionFor(compiler, stdlib);
        String language = KotlincArgs.value(own, LANGUAGE);
        boolean older = language != null && api != null && Versions.compare(language, api) <= 0;
        if (api != null && !older && KotlincArgs.value(own, API) == null) {
            args.add(API);
            args.add(api);
            // kotlinc warns of an old version: one that jk chose is no error of the member's.
            if (own.contains(WERROR)) args.add("-Xsuppress-version-warnings");
        }
        for (String a : contributed) {
            String name = KotlincArgs.name(a);
            if (!args.contains(a)
                    && own.stream().noneMatch(o -> KotlincArgs.name(o).equals(name))) args.add(a);
        }
        args.addAll(own);
        return args;
    }
}
