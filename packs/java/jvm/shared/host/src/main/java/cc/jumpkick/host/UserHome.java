// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * The user's home as an environment names it, and a child JVM's {@code user.home} from it. A JVM
 * takes {@code user.home} from the account and never from {@code HOME}, so a child whose environment
 * names a private home would still read the account's {@code ~/.m2} or {@code ~/.gradle} through the
 * property.
 */
public final class UserHome {

    private static final String PROPERTY = "-Duser.home=";

    /** The variables a JVM takes options from. */
    private static final List<String> JVM_OPTIONS = List.of("JDK_JAVA_OPTIONS", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS");

    private UserHome() {}

    /** The variable that names the user's home. */
    public static String variable(boolean windows) {
        return windows ? "USERPROFILE" : "HOME";
    }

    /** The user's home {@code env} names, or null when it names none. */
    public static @Nullable String of(Function<String, @Nullable String> env, boolean windows) {
        String home = env.apply(variable(windows));
        return home != null && !home.isBlank() && Path.of(home).isAbsolute() ? home : null;
    }

    /**
     * The flag that gives a JVM started with {@code env} that environment's home, none when it names
     * none or an options variable of it sets {@code user.home} already. It goes ahead of the
     * arguments the user wrote, so theirs win.
     */
    public static List<String> flags(Map<String, String> env) {
        return flags(env, Os.isWindows());
    }

    static List<String> flags(Map<String, String> env, boolean windows) {
        for (String name : JVM_OPTIONS) {
            String options = ChildEnv.get(env, name, windows);
            if (options != null && options.contains(PROPERTY)) return List.of();
        }
        String home = of(name -> ChildEnv.get(env, name, windows), windows);
        return home == null ? List.of() : List.of(PROPERTY + home);
    }
}
