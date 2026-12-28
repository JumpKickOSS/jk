// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.kotlin.compiler;

import cc.jumpkick.plugin.protocol.CompilerProtocol;
import java.util.ArrayList;
import java.util.List;

/**
 * What is wrong with a compile's arguments that the Build Tools API keeps to itself: it parses them
 * into its own model and drops a word that is no argument, and Kotlin 2.4's drops an {@code -X} flag
 * the compiler does not know, which kotlinc and the later API name. The compiler's own parser is
 * asked, by name: it is on the compile's class path and in no API, so a Kotlin that moved it is said
 * to be unread, not failed.
 */
final class ArgumentProblems {

    private ArgumentProblems() {}

    private static final String PACKAGE = "org.jetbrains.kotlin.cli.common.arguments.";

    /** What kotlinc's parser takes for a source, and the {@code -X} flags it does not know. */
    record Found(List<String> words, List<String> flags) {}

    /**
     * Reports what is wrong with {@code args} and {@code kotlin}'s Build Tools API does not say; false
     * when there is nothing to compile with: a stray word, or an unknown flag where warnings are errors.
     */
    static boolean report(List<String> args, String kotlin, ClassLoader compiler, CompilerProtocol proto) {
        Found found;
        try {
            found = parse(args, compiler);
        } catch (ReflectiveOperationException | LinkageError moved) {
            proto.diagnostic(
                    "INFO",
                    "kotlinc's argument parser is not where jk looks for it (" + moved + "): an argument that Kotlin "
                            + kotlin + " does not take may go unsaid");
            return true;
        }
        return report(found, args.contains("-Werror"), !kotlin.startsWith("2.4."), proto);
    }

    /** {@code flagsSaid}: the API names an unknown flag itself. */
    static boolean report(Found found, boolean werror, boolean flagsSaid, CompilerProtocol proto) {
        for (String word : found.words()) {
            proto.diagnostic("ERROR", "`" + word + "` is no kotlinc argument, nor the value of the one before it");
        }
        List<String> flags = flagsSaid ? List.of() : found.flags();
        for (String flag : flags) {
            proto.diagnostic(
                    werror ? "ERROR" : "WARNING", "Flag is not supported by this version of the compiler: " + flag);
        }
        return found.words().isEmpty() && (flags.isEmpty() || !werror);
    }

    private static Found parse(List<String> args, ClassLoader compiler) throws ReflectiveOperationException {
        Class<?> common = Class.forName(PACKAGE + "CommonToolArguments", true, compiler);
        Object parsed = Class.forName(PACKAGE + "K2JVMCompilerArguments", true, compiler)
                .getConstructor()
                .newInstance();
        Class.forName(PACKAGE + "ParseCommandLineArgumentsKt", true, compiler)
                .getMethod("parseCommandLineArguments", List.class, common, boolean.class)
                .invoke(null, args, parsed, false);
        Object errors = common.getMethod("getErrors").invoke(parsed);
        return new Found(
                strings(common.getMethod("getFreeArgs").invoke(parsed)),
                errors == null
                        ? List.of()
                        : strings(errors.getClass()
                                .getMethod("getUnknownExtraFlags")
                                .invoke(errors)));
    }

    private static List<String> strings(Object list) {
        List<String> out = new ArrayList<>();
        for (Object o : (List<?>) list) out.add(String.valueOf(o));
        return out;
    }
}
