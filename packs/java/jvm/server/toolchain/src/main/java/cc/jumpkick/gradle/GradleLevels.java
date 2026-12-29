// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The level each source set of a Gradle project compiles at. Gradle has one compile task for each,
 * with a release, a source and a target of its own ({@code compileJava { options.release = 8 }} says
 * nothing of the tests); jk has the module's level and, above it, the tests'.
 */
final class GradleLevels {

    private GradleLevels() {}

    /**
     * The language level the project's main sources compile to: {@code --release}, else Kotlin's
     * {@code jvmTarget}, else source, else target, else its toolchain.
     */
    static int main(GradleModel.Project p) {
        GradleModel.Java java = p.java();
        if (java == null) return p.kotlinJvmTarget();
        GradleModel.Compile compile = compileOf(p, "main");
        if (compile != null && release(compile) > 0) return release(compile);
        if (p.kotlinJvmTarget() > 0) return p.kotlinJvmTarget();
        int own = compile == null ? 0 : level(compile);
        if (own > 0) return own;
        if (java.source() > 0) return java.source();
        if (java.target() > 0) return java.target();
        return java.toolchain();
    }

    /** {@link #main} as {@code [java] version} takes it: the oldest level a current javac has for one below it. */
    static int written(GradleModel.Project p, ImportReport.Builder report) {
        int level = main(p);
        if (level == raised(level)) return level;
        report.warning("the main sources' level " + level + " raised to [java] version = " + JavaRelease.OLDEST
                + ", the oldest --release a current javac has");
        return raised(level);
    }

    /** {@code level}, or the oldest a current javac has for one below it; 0 stays the level that nothing names. */
    static int raised(int level) {
        return level <= 0 ? level : Math.max(level, JavaRelease.OLDEST);
    }

    /**
     * {@code build}, whose main sources compile at {@code main}, with {@code [java.javac.test]
     * release} where the tests compile above it, and {@code [java.javac] source-target} where Gradle
     * compiles with {@code -source} and {@code -target} on a newer JDK. {@code tests} are the source
     * sets with sources that jk compiles as the module's tests, {@code fixtures} whether it has test
     * fixtures. What of a set's own compile jk's one test compile cannot keep is a row.
     */
    static JkBuild apply(
            GradleModel.Project p,
            JkBuild build,
            int main,
            List<GradleModel.SourceSet> tests,
            boolean fixtures,
            ImportReport.Builder report) {
        if (main <= 0 || p.java() == null) return build;
        GradleModel.Compile own = compileOf(p, "main");
        if (own != null && release(own) == 0 && p.kotlinJvmTarget() == 0) {
            if (own.source() > 0 && own.target() > 0 && own.source() != own.target()) {
                report.warning(own.task() + "'s sourceCompatibility " + own.source() + " and targetCompatibility "
                        + own.target() + ": [java] version holds one level, " + main + " for both");
            }
            int jdk = p.java().toolchain() > 0 ? p.java().toolchain() : p.java().runs();
            if (main < jdk) build = withJavac(build, javac(build).withSourceTarget(true));
        }
        Map<String, Integer> levels = new LinkedHashMap<>();
        for (GradleModel.SourceSet s : tests) {
            GradleModel.Compile c = s.compile();
            if (c != null && level(c) > 0) levels.put(c.task(), level(c));
            if (s.kotlinJvmTarget() > 0) {
                String set = s.name().substring(0, 1).toUpperCase(Locale.ROOT)
                        + s.name().substring(1);
                levels.put("compile" + set + "Kotlin", s.kotlinJvmTarget());
            }
        }
        if (Set.copyOf(levels.values()).size() > 1) {
            report.warning(shown(levels) + ": JumpKick compiles the test source sets at once, at the highest level");
        }
        // Raised with the module's own.
        levels.replaceAll((task, level) -> raised(level));
        int highest = levels.values().stream().mapToInt(Integer::intValue).max().orElse(main);
        if (highest < main) {
            report.warning(shown(levels) + ", below the main sources' " + main
                    + ": not imported; JumpKick compiles the tests at the module's level");
        }
        if (highest > main) {
            JavacConfig javac = javac(build);
            JavacConfig test = javac.forTests();
            build = withJavac(
                    build,
                    new JavacConfig(
                            javac.plugins(),
                            javac.args(),
                            new JavacConfig(test.plugins(), test.args(), null, highest),
                            null,
                            javac.sourceTarget()));
        }
        reportArguments(p, tests, report);
        GradleModel.Compile fixture = fixtures ? compileOf(p, "testFixtures") : null;
        if (fixture != null && level(fixture) > 0 && level(fixture) != main) {
            report.warning(fixture.task() + " compiles at " + level(fixture)
                    + ": not imported; JumpKick compiles the fixtures at the module's " + main);
        }
        if (fixture != null) reportArguments(fixture, p.mainCompilerArgs(), "the main sources'", report);
        return build;
    }

    /** A row for each source set jk compiles with the tests whose arguments are not the tests'. */
    private static void reportArguments(
            GradleModel.Project p, List<GradleModel.SourceSet> tests, ImportReport.Builder report) {
        for (GradleModel.SourceSet s : tests) {
            if (!s.name().equals("test") && s.compile() != null)
                reportArguments(s.compile(), p.testCompilerArgs(), "the tests'", report);
        }
    }

    private static void reportArguments(
            GradleModel.Compile compile, @Nullable List<String> with, String whose, ImportReport.Builder report) {
        List<String> theirs = GradleModuleSettings.ownedByJk(with == null ? List.of() : with, new LinkedHashSet<>());
        List<String> own = new ArrayList<>(GradleModuleSettings.ownedByJk(compile.args(), new LinkedHashSet<>()));
        if (Set.copyOf(own).equals(Set.copyOf(theirs))) return;
        report.warning(compile.task() + "'s javac arguments " + (own.isEmpty() ? "(none)" : String.join(" ", own))
                + ": not imported; JumpKick compiles that source set with " + whose + " arguments");
    }

    private static String shown(Map<String, Integer> levels) {
        return String.join(
                ", ",
                levels.entrySet().stream()
                        .map(e -> e.getKey() + " compiles at " + e.getValue())
                        .toList());
    }

    private static JavacConfig javac(JkBuild build) {
        return build.build().javac();
    }

    private static JkBuild withJavac(JkBuild build, JavacConfig javac) {
        return build.withBuild(build.build().withJavac(javac));
    }

    private static GradleModel.@Nullable Compile compileOf(GradleModel.Project p, String set) {
        return p.sourceSets().stream()
                .filter(s -> s.name().equals(set))
                .flatMap(s -> Stream.ofNullable(s.compile()))
                .findFirst()
                .orElse(null);
    }

    /** What the task compiles to: its release, else source, else target; {@code 0} when it says none. */
    private static int level(GradleModel.Compile c) {
        int release = release(c);
        return release > 0 ? release : c.source() > 0 ? c.source() : c.target();
    }

    /** {@code options.release}, else a {@code --release} among the arguments, for which Gradle leaves out the others. */
    private static int release(GradleModel.Compile c) {
        if (c.release() > 0) return c.release();
        for (int i = 0; i < c.args().size(); i++) {
            String arg = c.args().get(i);
            if (arg.startsWith("--release=")) return GradleModel.major(arg.substring("--release=".length()));
            if (arg.equals("--release") && i + 1 < c.args().size())
                return GradleModel.major(c.args().get(i + 1));
        }
        return 0;
    }
}
