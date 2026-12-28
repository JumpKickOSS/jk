// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Project;
import cc.jumpkick.resolver.LanguageRuntimeInject.ToolVersions;
import cc.jumpkick.resolver.pubgrub.Incompatibility;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Deque;
import java.util.IdentityHashMap;
import java.util.List;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A graph that does not resolve at the library of the compiler the module compiles with. That library
 * is in the graph at the compiler's version, which the project wrote as {@code kotlin}, {@code groovy}
 * or {@code scala} of {@code [java]} or left to jk: a conflict over it is answered there, and not by the
 * constraint on a library nobody wrote.
 */
public final class CompilerConflict {

    /** A solve of the same graph with other compilers, whose result is not kept. */
    @FunctionalInterface
    public interface Solve {
        void with(ToolVersions tools) throws IOException, InterruptedException;
    }

    /** How many dependencies are asked for the version they need, one solve each, before the last answer is taken. */
    private static final int ROUNDS = 6;

    private CompilerConflict() {}

    /** The version {@code dependent}, a coordinate, needs of a compiler's {@code library}. */
    private record Need(LanguageCompiler compiler, String library, String version, String dependent) {}

    /**
     * {@code failed}, or the error that names the key and the version to write when the graph resolves
     * with a newer compiler than {@code tools} has, or no repository has the compiler's library.
     * {@code again} finds that version: a dependency behind the first may need a newer one still.
     */
    public static RuntimeException explained(
            UnsatisfiableException failed, ToolVersions tools, Project project, Solve again)
            throws InterruptedException {
        List<Incompatibility.Cause> causes = facts(failed.rootCause());
        String absent = absent(causes, tools, project);
        if (absent != null) return new UnsatisfiableException(absent, failed.rootCause());
        Need need = need(causes, tools);
        if (need == null) return failed;
        LanguageCompiler compiler = need.compiler();
        String held = version(tools, compiler);
        ToolVersions raised = tools;
        for (int round = 0; round < ROUNDS; round++) {
            raised = with(raised, compiler, need.version());
            try {
                again.with(raised);
                break;
            } catch (UnsatisfiableException e) {
                Need next = need(facts(e.rootCause()), raised);
                // Another conflict: the version found is needed whatever is done about that one.
                if (next == null || next.compiler() != compiler) break;
                need = next;
            } catch (IOException | RuntimeException e) {
                break;
            }
        }
        String name = name(compiler);
        return new UnsatisfiableException(
                name + " " + held + " is older than the dependencies need: " + need.dependent() + " needs "
                        + need.library() + " " + need.version() + " or later. "
                        + write(compiler, need.version(), project),
                failed.rootCause());
    }

    /** {@code Set kotlin = "2.5.0" in [java]}, or {@code Add} where the project names no version. */
    private static String write(LanguageCompiler compiler, String version, Project project) {
        String key = compiler.key() + " = \"" + version + "\"";
        Object declared = switch (compiler) {
            case KOTLIN -> project.kotlin();
            case GROOVY -> project.groovy();
            case SCALA -> project.scala();
        };
        return declared == null ? "Add " + key + " to [java]" : "Set " + key + " in [java]";
    }

    /** What to say when no repository has the library at the compiler's version; else null. */
    private static @Nullable String absent(List<Incompatibility.Cause> causes, ToolVersions tools, Project project) {
        for (Incompatibility.Cause cause : causes) {
            if (!(cause instanceof Incompatibility.Cause.NoVersions none)
                    || none.unasked()
                    || none.available().isEmpty()) continue;
            LanguageCompiler compiler = compilerOf(none.pkg());
            String held = compiler == null ? null : version(tools, compiler);
            if (compiler == null || held == null || !none.requested().contains(held)) continue;
            String newest = none.available().stream()
                    .filter(Versions::isStable)
                    .findFirst()
                    .orElse(none.available().getFirst());
            return "no repository has " + name(compiler) + " " + held + " (" + ga(none.pkg()) + "); the newest is "
                    + newest + ". " + write(compiler, newest, project);
        }
        return null;
    }

    /** The newest version a dependency's own edge asks of a compiler's library, where {@code tools} has an older one. */
    private static @Nullable Need need(List<Incompatibility.Cause> causes, ToolVersions tools) {
        Need newest = null;
        for (Incompatibility.Cause cause : causes) {
            if (!(cause instanceof Incompatibility.Cause.Dependency edge)
                    || !edge.to().positive()
                    || !PackageId.isMavenPackageKey(edge.from().pkg())) continue;
            LanguageCompiler compiler = compilerOf(edge.to().pkg());
            String held = compiler == null ? null : version(tools, compiler);
            if (compiler == null || held == null || edge.to().versions().contains(held)) continue;
            String from = lowestAbove(edge.to().versions(), held);
            if (from == null || newest != null && Versions.compare(from, newest.version()) <= 0) continue;
            newest = new Need(
                    compiler,
                    ga(edge.to().pkg()),
                    from,
                    ga(edge.from().pkg()) + only(edge.from().versions()));
        }
        return newest;
    }

    /** The lowest version of {@code set} past {@code held}, where a part of it starts there; else null. */
    private static @Nullable String lowestAbove(VersionSet set, String held) {
        List<VersionSet.Range> parts = switch (set) {
            case VersionSet.Range range -> List.of(range);
            case VersionSet.Union union -> union.parts();
            default -> List.of();
        };
        for (VersionSet.Range part : parts) {
            if (part.min() != null && part.minInclusive() && Versions.compare(part.min(), held) > 0) return part.min();
        }
        return null;
    }

    private static String only(VersionSet versions) {
        return versions instanceof VersionSet.Range range
                ? range.asExactSingleton().map(v -> " " + v).orElse("")
                : "";
    }

    /** The compiler whose release has the library {@code pkg}, a package key; null for any other package. */
    private static @Nullable LanguageCompiler compilerOf(String pkg) {
        if (!PackageId.isMavenPackageKey(pkg)) return null;
        String module = ga(pkg);
        if (!LanguageRuntimeInject.followsCompiler(module)) return null;
        if (module.equals(LanguageRuntimes.GROOVY)) return LanguageCompiler.GROOVY;
        return module.startsWith("org.scala-lang:") ? LanguageCompiler.SCALA : LanguageCompiler.KOTLIN;
    }

    private static String ga(String pkg) {
        return PackageId.parse(pkg).ga();
    }

    private static @Nullable String version(ToolVersions tools, LanguageCompiler compiler) {
        return switch (compiler) {
            case KOTLIN -> tools.kotlin();
            case GROOVY -> tools.groovy();
            case SCALA -> tools.scala();
        };
    }

    private static ToolVersions with(ToolVersions tools, LanguageCompiler compiler, String version) {
        return switch (compiler) {
            case KOTLIN -> new ToolVersions(version, tools.scala(), tools.groovy());
            case GROOVY -> new ToolVersions(tools.kotlin(), tools.scala(), version);
            case SCALA -> new ToolVersions(tools.kotlin(), version, tools.groovy());
        };
    }

    private static String name(LanguageCompiler compiler) {
        return Character.toUpperCase(compiler.key().charAt(0)) + compiler.key().substring(1);
    }

    /** What the derivation under {@code root} rests on, each once. */
    private static List<Incompatibility.Cause> facts(Incompatibility root) {
        Set<Incompatibility> visited = Collections.newSetFromMap(new IdentityHashMap<>());
        List<Incompatibility.Cause> facts = new ArrayList<>();
        Deque<Incompatibility> stack = new ArrayDeque<>(List.of(root));
        while (!stack.isEmpty()) {
            Incompatibility at = stack.pop();
            if (!visited.add(at)) continue;
            if (at.cause() instanceof Incompatibility.Cause.Derived derived) {
                stack.push(derived.b());
                stack.push(derived.a());
            } else {
                facts.add(at.cause());
            }
        }
        return facts;
    }
}
