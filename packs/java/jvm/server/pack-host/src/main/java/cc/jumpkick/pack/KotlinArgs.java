// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.KotlincArgs;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.Profile;
import cc.jumpkick.version.Versions;
import java.nio.file.Path;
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

    static KotlinArgs of(JkBuild b, @Nullable Profile profile, Part part) {
        List<String> own = new ArrayList<>(profile == null ? List.of() : profile.kotlincArgs());
        KotlincConfig kotlinc = b.build().kotlinc();
        own.addAll((part == Part.TESTS ? kotlinc.forTests() : kotlinc).args());
        return new KotlinArgs(List.copyOf(own));
    }

    /**
     * What is wrong with the library {@code b}, at {@code dir}, has for its Kotlin, or null. {@code
     * stdlib} is the one the lock puts on its class path. With none the classes compile, against the
     * compiler's own, and fail where they run. Code for an API newer than the library's may call what
     * it lacks, and the compiler takes no older one. {@code jk lock} gives a member that names {@code
     * kotlin} the compiler's library, so that is the answer to both.
     */
    static @Nullable String libraryProblem(JkBuild b, Path dir, String compiler, @Nullable String stdlib) {
        boolean named = b.project().kotlin() != null;
        String add = "Add kotlin = \"" + compiler + "\" to [java] and run jk lock";
        if (stdlib == null) {
            // An IDE's own library is among the jars its plugin puts there, which are no rows of the lock.
            if (named || PluginProvided.compiles(b, dir)) return null;
            return "the Kotlin sources have no kotlin-stdlib on the class path. " + add
                    + ": it adds the compiler's library";
        }
        if (!KotlinResolver.belowOldest(compiler, stdlib)) return null;
        return "kotlin-stdlib " + stdlib + " on the class path is older than "
                + KotlinResolver.oldestLanguage(compiler) + ", the oldest library Kotlin " + compiler
                + " compiles for. " + (named ? "Run jk lock" : add)
                + ": it takes the library to the compiler's version";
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
            // kotlinc warns of an old version, and nobody but jk chose this one.
            args.add("-Xsuppress-version-warnings");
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
