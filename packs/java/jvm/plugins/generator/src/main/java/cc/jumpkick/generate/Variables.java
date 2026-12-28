// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Function;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The {@code ${…}} of a tool's arguments, whatever the step's vocabulary is. An argument that is
 * exactly {@code ${inputs}} becomes one argument per input; a name the vocabulary has no value for
 * is the tool's own and passes through untouched.
 */
public final class Variables {

    /** The variable that alone in an argument splices. */
    public static final String INPUTS = "inputs";

    private static final Pattern VAR = Pattern.compile("\\$\\{([A-Za-z][A-Za-z0-9.]*(?::[A-Za-z0-9._-]+)?)}");

    private Variables() {}

    /** {@code args} with each variable replaced by what {@code value} says of its name; null keeps it. */
    public static List<String> expand(List<String> args, List<Path> inputs, Function<String, @Nullable String> value) {
        List<String> out = new ArrayList<>(args.size());
        for (String arg : args) {
            if (arg.equals("${" + INPUTS + "}")) {
                for (Path input : inputs) out.add(input.toString());
                continue;
            }
            Matcher m = VAR.matcher(arg);
            StringBuilder expanded = new StringBuilder();
            while (m.find()) {
                @Nullable String is = value.apply(m.group(1));
                m.appendReplacement(expanded, Matcher.quoteReplacement(is == null ? m.group() : is));
            }
            m.appendTail(expanded);
            out.add(expanded.toString());
        }
        return out;
    }
}
