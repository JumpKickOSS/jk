// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import java.util.List;
import java.util.Map;
import java.util.Objects;

/**
 * A step input no file holds — a live database's schema — measured before the step's key is
 * computed. jk runs {@code java <main> <args>} on the build's JDK with the plugin's own jar and the
 * named step-dependency closures on the classpath, as an action of its own ahead of the step; the
 * last line the probe prints on its standard output is an input of the step, so a change it sees is
 * a miss like a file edit. A probe that exits non-zero, or does not answer within two minutes, fails
 * with its output, and the step does not run. It runs on every build that reaches the step and never
 * in a forecast.
 *
 * @param main the class to run, in the plugin's jar or a named closure
 * @param tools step-dependency artifacts whose closures join the classpath
 * @param args the arguments, passed as written
 * @param secretEnv variable name to the plugin's secret key ({@code secret = true} in its schema)
 *     holding the variable's value: a password the probe connects with. Only the names travel in
 *     the step's declaration; no secret reaches a step or its probe yet, so the variable is unset
 */
public record KeyProbe(String main, List<String> tools, List<String> args, Map<String, String> secretEnv) {

    public KeyProbe {
        Objects.requireNonNull(main, "main");
        tools = List.copyOf(tools);
        args = List.copyOf(args);
        secretEnv = Map.copyOf(secretEnv);
    }

    /** A probe that needs nothing in its environment. */
    public KeyProbe(String main, List<String> tools, List<String> args) {
        this(main, tools, args, Map.of());
    }
}
