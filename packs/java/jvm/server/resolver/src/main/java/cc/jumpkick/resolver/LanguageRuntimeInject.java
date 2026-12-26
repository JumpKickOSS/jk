// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Puts language runtimes into the main lock graph so packaging can nest them. Engine classpath
 * injection covers {@code jk run}/tests; boot-jar nesting only sees lock artifacts.
 *
 * <p>{@code putIfAbsent}: an explicit user/Grails BOM dep wins. Version follows the project's
 * {@code kotlin}/{@code groovy}/{@code scala} pin when it has a literal; otherwise a floating major
 * of the current jk default so PubGrub still picks a concrete release at lock time.
 */
public final class LanguageRuntimeInject {

    private LanguageRuntimeInject() {}

    /**
     * The compiler versions the lock is pinning, resolved before the solve. A stdlib is the
     * compiler's stdlib: injected with an exact selector equal to the compiler's version rather
     * than the manifest's floating one, so {@code scala = "3.8.4"} cannot lock a 3.8.4 compiler
     * beside a 3.9.0 library (or the reverse skew, which is a worker crash). {@code null} means
     * the language is not pinned here and the manifest selector is used as written.
     */
    public record ToolVersions(
            @Nullable String kotlin,
            @Nullable String scala,
            @Nullable String groovy) {
        public static final ToolVersions NONE = new ToolVersions(null, null, null);

        static @Nullable VersionSelector exactOr(@Nullable String version, @Nullable VersionSelector declared) {
            return version == null || version.isBlank() ? declared : new VersionSelector.Exact("=" + version, version);
        }
    }

    /**
     * What one inject did: the module keys it added (the skip-list for the exact-root BOM strip)
     * and the notes the lock carries for what it moved.
     */
    record Injected(Set<String> runtimes, List<String> notes) {}

    /** The Kotlin coordinates published at the compiler's version, one family with {@code kotlin-stdlib}. */
    private static final List<String> KOTLIN_FAMILY = List.of(
            "org.jetbrains.kotlin:kotlin-stdlib",
            "org.jetbrains.kotlin:kotlin-reflect",
            "org.jetbrains.kotlin:kotlin-test");

    /** The major a runtime floats in when nothing names its version. */
    private static final String GROOVY_MAJOR = "5";

    private static final String KOTLIN_MAJOR = "2";
    private static final String SCALA_MAJOR = "3";

    /** The selectors of runtimes nothing names a version for. */
    private static final Set<VersionSelector> UNNAMED = Set.of(
            VersionSelector.parse("^" + GROOVY_MAJOR),
            VersionSelector.parse("^" + KOTLIN_MAJOR),
            VersionSelector.parse("^" + SCALA_MAJOR));

    /**
     * {@code sibling} as the members that depend on it fold it: with the runtimes of {@code langs},
     * the languages of the classes it hands out, among its main dependencies. javac reads a class's
     * supertypes and annotations, so a Java consumer of a Groovy member cannot compile without
     * {@code groovy.lang.GroovyObject}. A runtime the sibling declares itself stays as declared;
     * one it does not is the version {@code tools} gives, else its manifest's, else its major.
     */
    public static JkBuild withRuntimes(JkBuild sibling, LanguageRuntimes langs, ToolVersions tools) {
        Project p = sibling.project();
        List<Dependency> added = new ArrayList<>();
        if (langs.groovy()) {
            added.add(handedOut(LanguageRuntimes.GROOVY, tools.groovy(), p.groovy(), GROOVY_MAJOR));
        }
        if (langs.kotlin()) {
            added.add(handedOut(LanguageRuntimes.KOTLIN, tools.kotlin(), p.kotlin(), KOTLIN_MAJOR));
        }
        // Scala's stub brings the library itself.
        if (langs.scala()) added.add(handedOut(LanguageRuntimes.SCALA, tools.scala(), p.scala(), SCALA_MAJOR));
        for (Scope scope : LockRoots.MAIN_SCOPES) {
            for (Dependency d : sibling.dependencies().of(scope)) {
                added.removeIf(a -> a.packageKey().equals(d.packageKey()));
            }
        }
        if (added.isEmpty()) return sibling;
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(sibling.dependencies().byScope());
        List<Dependency> main = new ArrayList<>(sibling.dependencies().of(Scope.MAIN));
        main.addAll(added);
        byScope.put(Scope.MAIN, main);
        return sibling.withDependencyScopes(byScope);
    }

    private static Dependency handedOut(
            String module, @Nullable String tool, @Nullable VersionSelector declared, String major) {
        VersionSelector selector = ToolVersions.exactOr(tool, declared);
        return new Dependency(module, selector != null ? selector : VersionSelector.parse("^" + major));
    }

    /**
     * Settles a runtime a member holds only through a sibling ({@code carried}) against a platform
     * that manages it outside the range the sibling gives, which no solve could satisfy: a sibling
     * that names no version follows the platform, as a member's own runtime does; one that names a
     * range compiled with it, and the platform's entry goes, as it goes for an exact pin.
     *
     * @return the module keys moved to the platform's version, which join {@link Injected#runtimes}
     */
    static Set<String> followPlatform(
            LinkedHashMap<String, Dependency> declared, Map<String, String> bomConstraints, Predicate<String> carried) {
        Set<String> moved = new LinkedHashSet<>();
        for (Map.Entry<String, Dependency> e : declared.entrySet()) {
            Dependency d = e.getValue();
            String managed = bomConstraints.get(d.module());
            if (managed == null || !followsCompiler(d.module()) || !carried.test(d.module())) continue;
            if (d.isPlatformManaged() || d.version() instanceof VersionSelector.Exact) continue;
            if (VersionSelectors.toVersionSet(d.version()).contains(managed)) continue;
            if (UNNAMED.contains(d.version())) {
                e.setValue(d.withVersion(VersionSelector.parse("=" + managed)));
                moved.add(d.module());
            } else {
                bomConstraints.remove(d.module());
            }
        }
        return moved;
    }

    /**
     * Inject Groovy/Kotlin/Scala runtimes when the project has sources of that language.
     *
     * @return the module keys this call added (skip-list for the exact-root BOM strip) and its notes
     */
    static Injected inject(
            JkBuild project,
            @Nullable Path projectDir,
            Map<String, String> bomConstraints,
            LinkedHashMap<String, Dependency> mainDeduped,
            ToolVersions tools) {
        Set<String> added = new LinkedHashSet<>();
        List<String> notes = new ArrayList<>();
        Project p = project.project();
        // Same inference the engine uses to enable lanes: an unpinned project with
        // src/main/groovy compiles the groovy lane, so its runtime must land in the lock too —
        // jk run and packaging read the lock only.
        LanguageRuntimes langs = LanguageRuntimes.of(project, projectDir);
        if (langs.groovy()) {
            VersionSelector groovy = ToolVersions.exactOr(tools.groovy(), p.groovy());
            addRuntime(bomConstraints, mainDeduped, added, LanguageRuntimes.GROOVY, groovy, GROOVY_MAJOR);
        }
        if (langs.kotlin()) {
            if (tools.kotlin() != null) alignKotlinFamily(bomConstraints, mainDeduped, tools.kotlin(), notes);
            VersionSelector kotlin = ToolVersions.exactOr(tools.kotlin(), p.kotlin());
            addRuntime(bomConstraints, mainDeduped, added, LanguageRuntimes.KOTLIN, kotlin, KOTLIN_MAJOR);
        }
        if (langs.scala()) {
            VersionSelector scala = ToolVersions.exactOr(tools.scala(), p.scala());
            addRuntime(bomConstraints, mainDeduped, added, LanguageRuntimes.SCALA, scala, SCALA_MAJOR);
            // On 3.8+ the stub's own `scala-library` edge is the real stdlib, declared as a Maven soft
            // version that a higher floor elsewhere in the graph would lift past the compiler (3.8.4 stub, 3.9.0
            // library).
            // Root it exactly too, so the lock carries one Scala version.
            if (tools.scala() != null && ScalaVersions.stdlibIsScalaLibrary(tools.scala())) {
                addRuntime(bomConstraints, mainDeduped, added, LanguageRuntimes.SCALA_LIBRARY, scala, SCALA_MAJOR);
            }
        }
        return new Injected(added, notes);
    }

    /**
     * The compiler's stdlib family is the compiler's: every {@link #KOTLIN_FAMILY} coordinate the
     * platform table manages at another version, and every declared root pinned at one, follows
     * {@code compiler} — the version the module compiles with — so one stdlib reaches the compile
     * classpath and the suite runs the classes the compiler wrote against the library it wrote them
     * for. A coordinate nothing manages is left to the solve; one note names what moved.
     */
    private static void alignKotlinFamily(
            Map<String, String> bomConstraints,
            LinkedHashMap<String, Dependency> mainDeduped,
            String compiler,
            List<String> notes) {
        Map<String, String> moved = new LinkedHashMap<>();
        for (Map.Entry<String, String> e : bomConstraints.entrySet()) {
            if (kotlinFamily(e.getKey()) && !compiler.equals(e.getValue())) {
                moved.put(e.getKey(), e.getValue());
                e.setValue(compiler);
            }
        }
        for (Map.Entry<String, Dependency> e : mainDeduped.entrySet()) {
            Dependency d = e.getValue();
            if (!kotlinFamily(d.module()) || d.isPlatformManaged()) continue;
            String lit = versionLiteral(d.version());
            if (lit == null || lit.isBlank() || compiler.equals(lit)) continue;
            moved.put(d.module(), lit);
            e.setValue(d.withVersion(new VersionSelector.Exact("=" + compiler, compiler)));
        }
        if (moved.isEmpty()) return;
        StringBuilder note = new StringBuilder("Kotlin stdlib set to the compiler's ")
                .append(compiler)
                .append(": ");
        boolean first = true;
        for (Map.Entry<String, String> e : moved.entrySet()) {
            if (!first) note.append(", ");
            first = false;
            note.append(e.getKey()).append(" (was ").append(e.getValue()).append(')');
        }
        notes.add(note.toString());
    }

    /**
     * True for a language runtime coordinate the compiler's version decides — the Kotlin stdlib
     * family, Groovy, the Scala library — which is the workspace's toolchain's for every member.
     */
    static boolean followsCompiler(String module) {
        return kotlinFamily(module)
                || module.equals(LanguageRuntimes.GROOVY)
                || module.equals(LanguageRuntimes.SCALA)
                || module.equals(LanguageRuntimes.SCALA_LIBRARY);
    }

    private static boolean kotlinFamily(String module) {
        for (String family : KOTLIN_FAMILY) {
            if (module.equals(family) || module.startsWith(family + "-")) return true;
        }
        return false;
    }

    /** Where the Scala 3 stdlib lives, by compiler version. */
    static final class ScalaVersions {
        private ScalaVersions() {}

        /**
         * From 3.8 the stdlib ships as {@code org.scala-lang:scala-library} at the compiler's own
         * version and {@code scala3-library_3} is an empty stub over it; before 3.8 the library was
         * the 2.13 {@code scala-library}, whose version has nothing to do with the compiler's.
         */
        static boolean stdlibIsScalaLibrary(String scalaVersion) {
            String[] parts = scalaVersion.split("[.-]");
            if (parts.length < 2) return false;
            try {
                int major = Integer.parseInt(parts[0]);
                int minor = Integer.parseInt(parts[1]);
                return major > 3 || (major == 3 && minor >= 8);
            } catch (NumberFormatException e) {
                return false;
            }
        }
    }

    /** Inject one runtime; BOM-following injects (no exact pin) join the strip skip-list. */
    private static void addRuntime(
            Map<String, String> bomConstraints,
            LinkedHashMap<String, Dependency> mainDeduped,
            Set<String> added,
            String module,
            @Nullable VersionSelector declared,
            String fallbackMajor) {
        String pinLit = declared != null ? versionLiteral(declared) : null;
        boolean pinned = (pinLit != null && !pinLit.isBlank())
                || declared instanceof VersionSelector.Latest
                || declared instanceof VersionSelector.Snapshot;
        Dependency dep = new Dependency(module, runtimeSelector(bomConstraints, module, declared, fallbackMajor));
        // mainDeduped is keyed by packageKey (so a jar and a test-jar of one GA can both root), so
        // probe with the same key — a bare-GA probe never sees the user's own dep and injects a
        // second root for the same solver package. `added` stays GA-keyed: stripBomForExactRoots
        // matches it against Dependency.module().
        if (mainDeduped.putIfAbsent(dep.packageKey(), dep) == null && !pinned) {
            added.add(module);
        }
    }

    /**
     * An explicit exact pin literal wins (the user's — or a framework scaffold's — deliberate
     * choice; it strips the BOM entry via the normal exact-root rule, which Grails needs: its
     * M4 bom manages a groovy OLDER than grails-core requires). Without a literal, a platform
     * that manages the GA owns the version (Maven parity — the inject then skips the strip so
     * every edge agrees); else floating major.
     */
    private static VersionSelector runtimeSelector(
            Map<String, String> bomConstraints,
            String module,
            @Nullable VersionSelector declared,
            String fallbackMajor) {
        if (declared instanceof VersionSelector.Latest || declared instanceof VersionSelector.Snapshot) {
            // Floating keywords are a deliberate choice, same as an exact pin: they override a
            // platform that manages this GA (Grails' bom pins an older groovy than latest).
            return declared;
        }
        String lit = declared != null ? versionLiteral(declared) : null;
        if (lit != null && !lit.isBlank()) {
            return VersionSelector.parse("=" + lit);
        }
        String managed = bomConstraints.get(module);
        if (managed != null && !managed.isBlank()) {
            return VersionSelector.parse("=" + managed);
        }
        return languageRuntimeSelector(declared, fallbackMajor);
    }

    /** Exact pin when the project declared a version literal; else floating major of {@code fallbackMajor}. */
    private static VersionSelector languageRuntimeSelector(@Nullable VersionSelector declared, String fallbackMajor) {
        if (declared != null) {
            String lit = versionLiteral(declared);
            if (lit != null && !lit.isBlank()) {
                return VersionSelector.parse("=" + lit);
            }
        }
        return VersionSelector.parse("^" + fallbackMajor);
    }

    /** Concrete version literal, or {@code null} for range / latest / snapshot. */
    private static @Nullable String versionLiteral(VersionSelector v) {
        return switch (v) {
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Caret c -> c.version();
            case VersionSelector.Tilde t -> t.version();
            case VersionSelector.Range ignored -> null;
            case VersionSelector.Latest ignored -> null;
            case VersionSelector.Snapshot ignored -> null;
        };
    }
}
