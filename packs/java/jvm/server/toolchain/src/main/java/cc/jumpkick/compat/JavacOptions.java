// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import java.lang.module.ModuleFinder;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;

/** javac's arguments as the options they are: one token, or an option and the value in the token after it. */
public final class JavacOptions {

    private JavacOptions() {}

    /** The options whose value is the next token. */
    private static final Set<String> WITH_VALUE = Set.of(
            "--add-exports",
            "--add-modules",
            "--add-opens",
            "--add-reads",
            "--limit-modules",
            "--patch-module",
            "--module-version",
            "--module-path",
            "-p",
            "--module-source-path",
            "--upgrade-module-path",
            "--system",
            "--class-path",
            "-classpath",
            "-cp",
            "--source-path",
            "-sourcepath",
            "--boot-class-path",
            "-bootclasspath",
            "-extdirs",
            "-endorseddirs",
            "--processor-path",
            "-processorpath",
            "--processor-module-path",
            "-processor",
            "-encoding",
            "-Xmaxerrs",
            "-Xmaxwarns",
            "-d",
            "-s",
            "-h",
            "--release",
            "--source",
            "-source",
            "--target",
            "-target");

    /** {@code args} option by option, each with its value. */
    public static List<List<String>> options(List<String> args) {
        List<List<String>> out = new ArrayList<>();
        for (int i = 0; i < args.size(); i++) {
            boolean pair = WITH_VALUE.contains(args.get(i)) && i + 1 < args.size();
            out.add(pair ? List.of(args.get(i), args.get(i + 1)) : List.of(args.get(i)));
            if (pair) i++;
        }
        return out;
    }

    /** Adds to {@code args} the options of {@code more} it has not, an option with another value being another. */
    public static void addMissing(List<String> args, List<String> more) {
        Set<List<String>> known = new LinkedHashSet<>(options(args));
        for (List<String> option : options(more)) if (known.add(option)) args.addAll(option);
    }

    /**
     * The arguments of a module's compile as a compile on the class path has them. There no module
     * but the JDK's has a name: javac warns of one it is told of, or stops, and with {@code -Werror}
     * always stops. Every class reads and sees every other, so an option about another module goes, and
     * what the JDK exports to one it exports to {@code ALL-UNNAMED}.
     */
    public static List<String> onClassPath(List<String> args) {
        List<String> out = new ArrayList<>();
        for (List<String> option : options(args)) {
            String first = option.getFirst();
            int eq = first.startsWith("--") ? first.indexOf('=') : -1;
            String name = eq < 0 ? first : first.substring(0, eq);
            String value = eq >= 0 ? first.substring(eq + 1) : option.size() > 1 ? option.get(1) : "";
            String kept = kept(name, value);
            if (kept.equals(value)) {
                out.addAll(option);
            } else if (!kept.isEmpty()) {
                if (eq >= 0) out.add(name + "=" + kept);
                else out.addAll(List.of(name, kept));
            }
        }
        return out;
    }

    /** What of an option's {@code value} holds on the class path, empty when nothing does. */
    private static String kept(String option, String value) {
        int eq = value.indexOf('=');
        String subject = eq < 0 ? value : value.substring(0, eq);
        List<String> named = List.of((eq < 0 ? value : value.substring(eq + 1)).split(","));
        return switch (option) {
            case "--add-reads" -> known(subject) && named.stream().allMatch(JavacOptions::known) ? value : "";
            case "--add-exports", "--add-opens" -> {
                if (!known(subject.replaceFirst("/.*", ""))) yield "";
                Set<String> to = new LinkedHashSet<>();
                for (String module : named) to.add(known(module) ? module : UNNAMED);
                yield subject + "=" + String.join(",", to);
            }
            case "--add-modules", "--limit-modules" ->
                String.join(",", named.stream().filter(JavacOptions::known).toList());
            case "--patch-module" -> known(subject) ? value : "";
            case "--module-version" -> "";
            default -> value;
        };
    }

    private static final String UNNAMED = "ALL-UNNAMED";

    private static boolean known(String module) {
        String name = module.strip();
        return name.startsWith("ALL-") || ModuleFinder.ofSystem().find(name).isPresent();
    }
}
