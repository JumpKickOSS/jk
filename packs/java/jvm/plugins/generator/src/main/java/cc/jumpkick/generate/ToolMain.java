// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import org.jspecify.annotations.Nullable;

/**
 * What the {@code main} classes the presets run beside their tools share. Such a main runs in the
 * step's forked JVM from its plugin's own jar, which carries this class, and reaches the tool by
 * reflection.
 */
public final class ToolMain {

    private ToolMain() {}

    /** The value at {@code at}, of the option before it. */
    public static String value(String[] args, int at) {
        if (at >= args.length) throw new IllegalArgumentException(args[at - 1] + " needs a value");
        return args[at];
    }

    /** {@code method} on {@code target} (null for a static one), the tool's own exception unwrapped. */
    public static @Nullable Object invoke(Method method, @Nullable Object target, @Nullable Object... args)
            throws Exception {
        try {
            return method.invoke(target, args);
        } catch (InvocationTargetException e) {
            if (e.getCause() instanceof Exception cause) throw cause;
            throw e;
        }
    }
}
