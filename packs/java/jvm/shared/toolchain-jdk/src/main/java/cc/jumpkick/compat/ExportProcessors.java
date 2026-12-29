// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.util.List;
import java.util.Set;
import java.util.stream.Stream;

/**
 * The annotation processors of a module's two Java compiles, for an export to write. jk runs what
 * the processor tables declare, and where they declare nothing what the compile's class path
 * registers, on every JDK. Gradle never searches the class path, and javac does not since JDK 23.
 *
 * @param own whether the module itself registers a processor, which its own compile must not look for
 */
public record ExportProcessors(Runs main, Runs tests, boolean own, Found found) {

    /** What a compile runs. */
    public enum Runs {
        /** {@code -proc:none}. */
        OFF,
        /** What the tables declare. */
        DECLARED,
        /** What its class path registers. */
        CLASS_PATH,
        /** Nothing: no table declares a processor, and the class path has none. */
        NOTHING
    }

    /**
     * What the jars of a lock and the sources of a workspace say.
     *
     * @param main whether the main compile's class path registers a processor
     * @param tests the same of the tests' compile
     * @param own whether the module's own files register one
     * @param ksp the declared processors, by {@code group:artifact}, that KSP runs
     * @param kspVersion the KSP that runs them
     */
    public record Found(boolean main, boolean tests, boolean own, Set<String> ksp, String kspVersion) {
        public static final Found NOTHING = new Found(false, false, false, Set.of(), "");
    }

    /** The first JDK whose javac searches the class path only when it is told to. */
    public static final int ASKS = 23;

    private static final String PROC = "-proc:";

    public static ExportProcessors of(JkBuild jk, Found found) {
        JkBuild.Dependencies deps = jk.dependencies();
        JavacConfig javac = jk.build().javac();
        boolean main = !deps.of(Scope.PROCESSOR).isEmpty();
        boolean tests = !testPath(jk).isEmpty();
        return new ExportProcessors(
                runs(javac.args(), main, found.main()),
                runs(javac.forTests().args(), tests, found.tests()),
                found.own(),
                found);
    }

    private static Runs runs(List<String> args, boolean declared, boolean found) {
        if (proc(args).equals("none")) return Runs.OFF;
        if (declared) return Runs.DECLARED;
        return found || args.contains("-processor") ? Runs.CLASS_PATH : Runs.NOTHING;
    }

    /** What the tests' compile declares: its own table, after the main one unless that is not inherited. */
    public static List<Dependency> testPath(JkBuild jk) {
        JkBuild.Dependencies deps = jk.dependencies();
        List<Dependency> own = deps.of(Scope.TEST_PROCESSOR);
        return deps.testProcessorsInherit()
                ? Stream.concat(deps.of(Scope.PROCESSOR).stream(), own.stream()).toList()
                : own;
    }

    /** The mode the last {@code -proc:} of {@code args} sets, which is the one javac takes; empty for none. */
    public static String proc(List<String> args) {
        String mode = "";
        for (String arg : args) if (arg.startsWith(PROC)) mode = arg.substring(PROC.length());
        return mode;
    }

    /** {@code args} less what {@link #proc} reads. */
    public static List<String> withoutProc(List<String> args) {
        return args.stream().filter(arg -> !arg.startsWith(PROC)).toList();
    }

    /** Whether KSP runs {@code d}, which it does in a Kotlin module alone. */
    public boolean ksp(JkBuild jk, Dependency d) {
        return jk.project().kotlin() != null && found.ksp().contains(d.module());
    }

    /** Whether KSP runs any of {@code path}. */
    public boolean ksp(JkBuild jk, List<Dependency> path) {
        return path.stream().anyMatch(d -> ksp(jk, d));
    }
}
