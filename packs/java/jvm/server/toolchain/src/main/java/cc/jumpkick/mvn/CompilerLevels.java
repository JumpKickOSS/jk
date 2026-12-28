// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import java.util.List;
import java.util.Optional;
import org.apache.maven.model.Model;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The Java level a POM compiles at, chosen as maven-compiler-plugin chooses it: a value of the
 * configuration before the property of that parameter, the tests' own parameter before the one of
 * both, and a {@code release} before {@code target} and {@code source}. A level the POM gives javac
 * itself ({@code <arg>--release</arg>}) counts where no parameter names one.
 */
final class CompilerLevels {

    private CompilerLevels() {}

    /** A declared compiler level and what declared it ({@code maven.compiler.source}, {@code <release>}). */
    record Level(int release, String origin) {}

    /** The highest level the shipped classes compile at ({@link CompilerRuns#shipping}). */
    static Optional<Level> main(Model model) {
        return highest(model, false);
    }

    /** The highest level the tests compile at: the module's where nothing says otherwise. */
    static Optional<Level> tests(Model model) {
        return highest(model, true);
    }

    /**
     * Whether Maven compiles the module with {@code -source}/{@code -target} against the build JDK's
     * API: its level comes from those and nothing names a {@code release}.
     */
    static boolean againstJdk(Model model) {
        return main(model).map(l -> !l.origin().contains("release")).orElse(false);
    }

    private static Optional<Level> highest(Model model, boolean test) {
        List<CompilerRuns.Run> runs = CompilerRuns.shipping(model, test);
        if (runs.isEmpty()) return of(null, model, test);
        Level highest = null;
        for (CompilerRuns.Run run : runs) {
            Optional<Level> level = of(run.config(), model, test);
            if (level.isPresent() && (highest == null || level.get().release() > highest.release()))
                highest = level.get();
        }
        return Optional.ofNullable(highest);
    }

    /** The level a compile configured by {@code config} has. */
    static Optional<Level> of(@Nullable Xpp3Dom config, Model model, boolean test) {
        for (String parameter : PluginFacts.COMPILER_CONFIG) {
            Optional<Level> level = parameter(config, model, test, parameter);
            if (level.isPresent()) return level;
        }
        return argument(config);
    }

    /**
     * What {@code [java] version} cannot hold of the main compile: a {@code source} below its {@code
     * target}, as a row says it; null when they agree or a {@code release} decides.
     */
    static @Nullable String apart(Model model) {
        for (CompilerRuns.Run run : CompilerRuns.shipping(model, false)) {
            if (parameter(run.config(), model, false, "release").isPresent()) continue;
            Optional<Level> source = parameter(run.config(), model, false, "source");
            Optional<Level> target = parameter(run.config(), model, false, PluginFacts.COMPILER_TARGET);
            if (source.isEmpty()
                    || target.isEmpty()
                    || source.get().release() == target.get().release()) continue;
            return source.get().origin() + " " + source.get().release() + " and "
                    + target.get().origin() + " " + target.get().release();
        }
        return null;
    }

    private static Optional<Level> parameter(@Nullable Xpp3Dom config, Model model, boolean test, String parameter) {
        if (test) {
            String own = "test" + Character.toUpperCase(parameter.charAt(0)) + parameter.substring(1);
            Optional<Level> level = named(config, model, own);
            if (level.isPresent()) return level;
        }
        return named(config, model, parameter);
    }

    private static Optional<Level> named(@Nullable Xpp3Dom config, Model model, String parameter) {
        String property = "maven.compiler." + parameter;
        Optional<Integer> shared = PluginFacts.javaLevel(model.getProperties().getProperty(property));
        Optional<Integer> own = PluginFacts.javaLevel(PluginFacts.child(config, parameter));
        if (own.isPresent() && !own.equals(shared)) return own.map(l -> new Level(l, "<" + parameter + ">"));
        return shared.map(l -> new Level(l, property));
    }

    private static Optional<Level> argument(@Nullable Xpp3Dom config) {
        Xpp3Dom list = config == null ? null : config.getChild("compilerArgs");
        if (list == null) return Optional.empty();
        Xpp3Dom[] args = list.getChildren();
        Level found = null;
        for (int i = 0; i < args.length; i++) {
            String arg = PluginFacts.usable(PluginFacts.text(args[i]));
            if (arg == null || !PluginFacts.levelOption(arg)) continue;
            int eq = arg.indexOf('=');
            String value = eq >= 0 ? arg.substring(eq + 1) : i + 1 < args.length ? args[i + 1].getValue() : null;
            String option = eq < 0 ? arg : arg.substring(0, eq);
            Optional<Integer> level = PluginFacts.javaLevel(value);
            if (level.isPresent() && (found == null || !option.endsWith("source")))
                found = new Level(level.get(), option);
        }
        return Optional.ofNullable(found);
    }
}
