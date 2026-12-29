// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.List;

/** The javac arguments an import writes for what the build's own tool does without saying so. */
public final class ImportedJavac {

    private ImportedJavac() {}

    /**
     * {@code build} with {@code -proc:none} for its {@code main} compile and its {@code tests}: the
     * build runs no processor there, and jk would search the class path for one. A compile that says
     * itself what to do of processors, names them or runs a javac plugin, which is loaded as they
     * are, stays as it is.
     */
    public static JkBuild withoutProcessors(JkBuild build, boolean main, boolean tests) {
        JavacConfig javac = build.build().javac();
        JavacConfig test = javac.forTests();
        List<String> mainArgs = main ? off(javac.args()) : javac.args();
        List<String> testArgs = tests ? off(test.args()) : test.args();
        if (mainArgs.equals(javac.args()) && testArgs.equals(test.args())) return build;
        boolean one = javac.test() == null && mainArgs.equals(testArgs);
        return build.withBuild(build.build()
                .withJavac(new JavacConfig(
                        javac.plugins(),
                        mainArgs,
                        one
                                ? null
                                : new JavacConfig(
                                        test.plugins(), testArgs, null, javac.test() == null ? null : test.release()),
                        javac.release(),
                        javac.sourceTarget())));
    }

    private static List<String> off(List<String> args) {
        if (args.stream().anyMatch(a -> a.startsWith("-proc:") || a.equals("-processor") || a.startsWith("-Xplugin:")))
            return args;
        List<String> out = new ArrayList<>(args);
        out.add("-proc:none");
        return out;
    }
}
