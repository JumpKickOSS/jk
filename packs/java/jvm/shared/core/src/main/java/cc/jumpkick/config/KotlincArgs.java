// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What jk reads of a list of kotlinc arguments: those it sets itself, which {@code [java.kotlinc]
 * args} may not hold, and the value one is given. Whether kotlinc knows an argument is kotlinc's to
 * say: that differs from release to release.
 */
public final class KotlincArgs {

    private KotlincArgs() {}

    private static final String PLUGIN = "write the compiler plugin as a [[java.kotlin-plugins]] entry";
    private static final String OTHER = "it has kotlinc do something else than compile the module";

    /** What {@code -opt-in} and the like are not: the arguments jk sets, and what to write in their place. */
    private static final Map<String, String> OWNED = Map.ofEntries(
            Map.entry("-jvm-target", "set the Java level, [java] version = N"),
            Map.entry("-jdk-home", "set [java] jdk"),
            Map.entry("-classpath", "declare it in [java.dependencies]"),
            Map.entry("-cp", "declare it in [java.dependencies]"),
            Map.entry("-d", "jk says where the classes go"),
            Map.entry("-module-name", "it is the module's `name`"),
            Map.entry("-no-stdlib", "jk sets it: the library is on the class path, at the version of [java] kotlin"),
            Map.entry("-kotlin-home", "set the compiler's version, [java] kotlin"),
            Map.entry("-Xplugin", PLUGIN),
            Map.entry("-Xcompiler-plugin", PLUGIN),
            Map.entry("-P", PLUGIN),
            Map.entry("-Xfriend-paths", "jk sets it: the tests see the module's internal declarations"),
            Map.entry("-Xjava-source-roots", "write the source root in [java.build] extra-src"),
            Map.entry("-include-runtime", "set [java.application] assembly = true"),
            Map.entry("-script", OTHER),
            Map.entry("-expression", OTHER),
            Map.entry("-e", OTHER),
            Map.entry("-Xrepl", OTHER),
            Map.entry("-Xbuild-file", OTHER),
            Map.entry("-version", OTHER),
            Map.entry("-help", OTHER),
            Map.entry("-h", OTHER),
            Map.entry("-X", OTHER));

    /** Of {@link #OWNED}, those whose value may be the next argument. */
    private static final Set<String> WITH_VALUE = Set.of(
            "-jvm-target",
            "-jdk-home",
            "-classpath",
            "-cp",
            "-d",
            "-module-name",
            "-kotlin-home",
            "-P",
            "-expression",
            "-e");

    /** The name of an argument: {@code -opt-in=X} is {@code -opt-in}. */
    public static String name(String arg) {
        int eq = arg.indexOf('=');
        return eq < 0 ? arg : arg.substring(0, eq);
    }

    /** Refuses in {@code args}, the list {@code where} names, what jk sets itself and what is no argument. */
    static void check(List<String> args, String where) {
        for (int i = 0; i < args.size(); i++) {
            String arg = args.get(i);
            String instead = OWNED.get(name(arg));
            if (instead != null) {
                throw new JkBuildParseException(where + " does not take `" + name(arg) + "`: " + instead);
            }
            if (arg.startsWith("@")) {
                throw new JkBuildParseException(
                        where + " does not take the file of arguments `" + arg + "`: write the arguments themselves");
            }
            if (arg.isBlank() || i == 0 && !arg.startsWith("-")) {
                throw new JkBuildParseException(where + ": `" + arg
                        + "` is no kotlinc argument; one starts with `-`, as in \"-opt-in=<class>\"");
            }
        }
    }

    /**
     * The arguments {@code [java.kotlinc] args} can hold, and those it refuses, each with its value
     * and mapped to what to write in its place.
     */
    public record Split(List<String> kept, Map<String, String> refused) {}

    /** Another build tool's arguments, parted. */
    public static Split split(List<String> args) {
        List<String> kept = new ArrayList<>();
        Map<String, String> refused = new LinkedHashMap<>();
        for (int i = 0; i < args.size(); i++) {
            String arg = args.get(i);
            String instead = OWNED.get(name(arg));
            if (instead == null && !arg.startsWith("@")) {
                kept.add(arg);
                continue;
            }
            boolean pair = WITH_VALUE.contains(arg) && i + 1 < args.size();
            refused.put(
                    pair ? arg + " " + args.get(++i) : arg,
                    instead == null ? "write the arguments of the file themselves" : instead);
        }
        return new Split(List.copyOf(kept), refused);
    }

    /** The value {@code args} give {@code name}, joined to it by {@code =} or the argument after it; the last one counts. */
    public static @Nullable String value(List<String> args, String name) {
        String value = null;
        for (int i = 0; i < args.size(); i++) {
            String arg = args.get(i);
            if (arg.startsWith(name + "=")) value = arg.substring(name.length() + 1);
            else if (arg.equals(name) && i + 1 < args.size()) value = args.get(++i);
        }
        return value;
    }
}
