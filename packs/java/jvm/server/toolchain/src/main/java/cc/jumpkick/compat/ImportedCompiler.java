// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.VersionFloors;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The {@code kotlin}, {@code groovy} or {@code scala} an import writes for the compiler a build
 * uses: the build's own version, or the one jk advises in place of one it does not drive, with a
 * Tier-2 row naming both. A manifest with the build's older version would be refused.
 */
public final class ImportedCompiler {

    private ImportedCompiler() {}

    /** Groovy before 4, whose artifacts were released again under {@link #GROOVY} with the names they had. */
    private static final String CODEHAUS_GROOVY = "org.codehaus.groovy:";

    private static final String GROOVY = "org.apache.groovy:";

    /** The Scala standard library: what 3.8 and later release with the compiler, and the stub over it. */
    private static final Set<String> SCALA_LIBRARIES =
            Set.of("org.scala-lang:scala-library", "org.scala-lang:scala3-library_3");

    /** {@code declared} itself, or the version jk advises with a row in {@code report} when jk drives nothing that old. */
    public static VersionSelector accepted(
            LanguageCompiler compiler, VersionSelector declared, ImportReport.Builder report) {
        if (!VersionFloors.below(declared, compiler.floor())) return declared;
        String version = declared instanceof VersionSelector.Exact exact ? exact.version() : declared.raw();
        report.warning(name(compiler) + " " + version + " is below JumpKick's minimum " + compiler.floor()
                + "; wrote " + compiler.key() + " = \"" + compiler.advised()
                + "\". Check for new compiler warnings and errors");
        return VersionSelector.parse(compiler.advised());
    }

    /** The version written for a module whose compiler plugin runs a compiler no file of the build names. */
    public static VersionSelector unnamed(LanguageCompiler compiler, ImportReport.Builder report) {
        report.warning(compiler.key() + ": no version found; wrote " + compiler.key() + " = \"" + compiler.standard()
                + "\". Set the version the build uses");
        return VersionSelector.parse(compiler.standard());
    }

    /**
     * Moves the Groovy or Scala libraries {@code deps} pins below jk's floor to {@code wrote}, the
     * compiler {@link #accepted} put in place of theirs: classes run on a runtime no older than the
     * compiler that wrote them. Kotlin's compiler targets an older stdlib, so its pins have a rule
     * of their own ({@link ImportedKotlin#raisePins}). The test frameworks released once for each
     * Groovy or Scala move to the release for {@code wrote}: Spock refuses another Groovy than its own.
     */
    public static void raiseLibraries(
            LanguageCompiler compiler,
            Map<Scope, List<Dependency>> deps,
            VersionSelector wrote,
            ImportReport.Builder report) {
        raised(compiler, deps, wrote, name(compiler) + " that compiles the module", report);
    }

    /**
     * As {@link #raiseLibraries} for a language only the tests are written in, whose compiler is the
     * one of the library on their class path, {@code tests}; the manifest names no compiler.
     */
    public static void raiseTestLibraries(
            LanguageCompiler compiler,
            Map<Scope, List<Dependency>> deps,
            VersionSelector tests,
            ImportReport.Builder report) {
        if (!VersionFloors.below(tests, compiler.floor())) return;
        VersionSelector wrote = VersionSelector.parse(compiler.advised());
        String name = name(compiler);
        if (raised(compiler, deps, wrote, name + " that compiles the tests", report)) return;
        report.warning("the tests compile with " + name + " " + tests.raw() + ", below JumpKick's minimum "
                + compiler.floor() + ", and no dependency of the build names it: add " + runtime(compiler) + " "
                + compiler.advised() + " to [java.test-dependencies]");
    }

    /** The Groovy that the Spock of {@code deps} brings, which runs the tests when no dependency names Groovy; else null. */
    public static @Nullable String testLibraryFor(LanguageCompiler compiler, Map<Scope, List<Dependency>> deps) {
        VersionSelector advised = VersionSelector.parse(compiler.advised());
        return deps.values().stream()
                .flatMap(List::stream)
                .map(d -> compiler == LanguageCompiler.GROOVY ? builtFor(compiler, d, advised) : null)
                .filter(Objects::nonNull)
                .findFirst()
                .orElse(null);
    }

    private static boolean raised(
            LanguageCompiler compiler,
            Map<Scope, List<Dependency>> deps,
            VersionSelector wrote,
            String as,
            ImportReport.Builder report) {
        Set<String> raised = new TreeSet<>();
        Set<String> moved = new TreeSet<>();
        Set<String> kept = new TreeSet<>();
        for (Map.Entry<Scope, List<Dependency>> e : deps.entrySet()) {
            List<Dependency> out = new ArrayList<>(e.getValue().size());
            for (Dependency d : e.getValue()) {
                String built = builtFor(compiler, d, wrote);
                if (built != null) {
                    Dependency next = compiler == LanguageCompiler.GROOVY ? spock(d, wrote) : scala3(d);
                    if (next == null) kept.add(d.module() + " (" + name(compiler) + " " + built + ")");
                    else
                        moved.add(d.module() + " " + d.version().raw() + " -> " + next.module() + " "
                                + next.version().raw());
                    out.add(next == null ? d : next);
                    continue;
                }
                String module = library(compiler, d.module());
                if (module == null
                        || !(d.version() instanceof VersionSelector.Exact pin)
                        || !compiler.belowFloor(pin.version())) {
                    out.add(d);
                    continue;
                }
                out.add(d.withModule(module).withVersion(wrote));
                raised.add(d.module() + " " + pin.version());
            }
            e.setValue(out);
        }
        if (!raised.isEmpty()) report.warning(String.join(", ", raised) + " raised to " + wrote.raw() + ", the " + as);
        if (!moved.isEmpty())
            report.warning(String.join(", ", moved) + ": the release for " + name(compiler) + " " + wrote.raw());
        if (!kept.isEmpty())
            report.warning(String.join(", ", kept) + ": built for an older " + name(compiler) + " than the "
                    + wrote.raw() + " written, and kept; replace each with its release for that one");
        if (compiler == LanguageCompiler.GROOVY && !moved.isEmpty())
            ImportedJUnit.raise(deps, SPOCK_JUNIT, "the Spock written needs", report);
        return !raised.isEmpty() || !moved.isEmpty();
    }

    /** A version of Spock: its own, and the Groovy it is released for. */
    private static final Pattern SPOCK = Pattern.compile("(.+)-groovy-(\\d+(?:\\.\\d+)?)");

    /** The Spock that has a release for each Groovy jk drives. */
    private static final String SPOCK_FOR_EACH = "2.5";

    /** The JUnit that release is built on: its engine fails every test under an older launcher. */
    private static final String SPOCK_JUNIT = "5.14.4";

    /** The modules that release has; Tapestry's stopped before it. */
    private static final Set<String> SPOCK_MODULES =
            Set.of("spock-bom", "spock-core", "spock-spring", "spock-guice", "spock-junit4", "spock-unitils");

    private static final Pattern SCALA_2 = Pattern.compile("(.+)_(2\\.1\\d)");

    /** The Scala test libraries released for Scala 3 under the same version, and the first that is. */
    private static final Map<String, String> SCALA_3 = Map.of(
            "org.scalatest", "3.2.9",
            "org.scalatestplus", "3.2.9",
            "org.scalacheck", "1.15.4",
            "org.scalameta:munit", "0.7.26");

    /** The older Groovy or Scala than jk drives that {@code d} is released for, null when it is for none. */
    private static @Nullable String builtFor(LanguageCompiler compiler, Dependency d, VersionSelector wrote) {
        if (compiler == LanguageCompiler.SCALA) {
            // A Scala 3 build may use a library of 2.13 as it is: only one the import moved to Scala 3 changes.
            if (!wrote.raw().equals(compiler.advised())) return null;
            Matcher m = SCALA_2.matcher(d.module());
            return m.matches() ? m.group(2) : null;
        }
        if (compiler != LanguageCompiler.GROOVY || !d.module().startsWith("org.spockframework:")) return null;
        Matcher m = SPOCK.matcher(d.version() == null ? "" : d.version().raw());
        return m.matches() && compiler.belowFloor(m.group(2)) ? m.group(2) : null;
    }

    private static @Nullable Dependency spock(Dependency d, VersionSelector groovy) {
        String artifact = d.module().substring(d.module().indexOf(':') + 1);
        Matcher major = Pattern.compile("[^\\d]*(\\d+).*").matcher(groovy.raw());
        if (!SPOCK_MODULES.contains(artifact) || !major.matches()) return null;
        return d.withVersion(VersionSelector.parse(SPOCK_FOR_EACH + "-groovy-" + major.group(1) + ".0"));
    }

    private static @Nullable Dependency scala3(Dependency d) {
        Matcher m = SCALA_2.matcher(d.module());
        if (!m.matches()) return null;
        for (Map.Entry<String, String> e : SCALA_3.entrySet()) {
            boolean ours = m.group(1).startsWith(e.getKey() + (e.getKey().indexOf(':') < 0 ? ":" : ""));
            if (!ours) continue;
            if (d.version() instanceof VersionSelector.Exact pin && Versions.compare(pin.version(), e.getValue()) < 0)
                return null;
            Dependency moved = d.withModule(m.group(1) + "_3");
            return moved.library().endsWith("_" + m.group(2))
                    ? moved.withLibrary(moved.library().replaceFirst("_2\\.1\\d$", "_3"))
                    : moved;
        }
        return null;
    }

    private static String runtime(LanguageCompiler compiler) {
        return compiler == LanguageCompiler.GROOVY ? GROOVY + "groovy" : "org.scala-lang:scala3-library_3";
    }

    /** The coordinate {@code module} has at the versions jk drives when {@code compiler}'s release carries it; else null. */
    private static @Nullable String library(LanguageCompiler compiler, String module) {
        return switch (compiler) {
            case KOTLIN -> null;
            case GROOVY ->
                module.startsWith(CODEHAUS_GROOVY)
                        ? GROOVY + module.substring(CODEHAUS_GROOVY.length())
                        : module.startsWith(GROOVY) ? module : null;
            case SCALA -> SCALA_LIBRARIES.contains(module) ? module : null;
        };
    }

    private static String name(LanguageCompiler compiler) {
        return Character.toUpperCase(compiler.key().charAt(0)) + compiler.key().substring(1);
    }
}
