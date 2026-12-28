// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.VersionFloors;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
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
     * of their own ({@link ImportedKotlin#raisePins}).
     */
    public static void raiseLibraries(
            LanguageCompiler compiler,
            Map<Scope, List<Dependency>> deps,
            VersionSelector wrote,
            ImportReport.Builder report) {
        Set<String> raised = new TreeSet<>();
        for (Map.Entry<Scope, List<Dependency>> e : deps.entrySet()) {
            List<Dependency> out = new ArrayList<>(e.getValue().size());
            for (Dependency d : e.getValue()) {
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
        if (raised.isEmpty()) return;
        report.warning(String.join(", ", raised) + " raised to " + wrote.raw() + ", the " + name(compiler)
                + " that compiles the module");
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
