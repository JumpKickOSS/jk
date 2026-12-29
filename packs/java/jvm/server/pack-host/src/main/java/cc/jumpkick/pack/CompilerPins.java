// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.resolver.PubGrubResolver;
import cc.jumpkick.resolver.Resolution;
import cc.jumpkick.runtime.ScalaCompile;
import cc.jumpkick.runtime.base.CompileToolchain;
import cc.jumpkick.runtime.base.GroovyToolResolver;
import cc.jumpkick.runtime.base.KotlinBtaResolver;
import cc.jumpkick.runtime.base.KspResolver;
import cc.jumpkick.scala.ScalaResolver;
import cc.jumpkick.version.LanguageCompiler;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Comparator;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The lock rows of the code a member's compile runs beside the JDK, each jar pinned by the sha256 of
 * its bytes. Its Kotlin compiler plugins (Spring's all-open, kotlinx.serialization) are {@code
 * plugin} rows, as jk lock pinned them, and a compile fetches each jar with the digest its row
 * names ({@link Langs#kotlinPlugins}). The compilers themselves (Kotlin's build-tools closure,
 * KSP's, Groovy, Scala's compiler and bridge) are {@code tool} closure rows, each jar a row of its own,
 * and the closure a compile loads is held to them before it is planned ({@link #check}). A row the
 * previous lock holds for the same coordinate and version is kept as it is.
 */
final class CompilerPins {

    private CompilerPins() {}

    /**
     * Every compiler pin of a member, taking closures {@code warm} started; refused when its Kotlin has
     * no library, or one its compiler no longer takes ({@link KotlinArgs#libraryProblem}).
     */
    static Lockfile pinAll(
            Lockfile lock,
            @Nullable Lockfile previous,
            Members.Member m,
            RepoGroup repos,
            CompilerWarm warm,
            Consumer<String> warn)
            throws IOException, InterruptedException {
        if (Arrays.stream(Part.values()).anyMatch(p -> Langs.mix(m, p).kotlin())) {
            String problem = KotlinArgs.libraryProblem(
                    m.build(), m.dir(), kotlinVersion(lock, m), CompileToolchain.kotlinLibrary(lock));
            if (problem != null) throw new IOException(problem);
        }
        return pinCompilers(pin(lock, previous, m, repos), previous, m, repos, warm, warn);
    }

    /** The Kotlin {@code m} compiles with over {@code lock}. */
    static String kotlinVersion(Lockfile lock, Members.Member m) {
        String v = CompileToolchain.kotlinVersionFor(lock, m.build());
        return v == null || v.isBlank() ? LanguageCompiler.KOTLIN.standard() : v;
    }

    /** The digest (hex) {@code lock}'s {@code plugin} row pins for {@code c}, or null when none does. */
    static @Nullable String pinned(Lockfile lock, Coordinate c) {
        for (Lockfile.PluginEntry row : lock.plugins()) {
            if (row.coordinate().equals(c.module()) && row.version().equals(c.version())) {
                return row.sha256Hex();
            }
        }
        return null;
    }

    /**
     * {@code lock} with a {@code plugin} row for every Kotlin compiler plugin {@code m} compiles
     * with (none when it compiles no Kotlin): the {@code previous} lock's row for the same jar, else
     * the jar fetched through {@code repos} and pinned by its bytes.
     */
    static Lockfile pin(Lockfile lock, @Nullable Lockfile previous, Members.Member m, RepoGroup repos)
            throws IOException, InterruptedException {
        if (Arrays.stream(Part.values()).noneMatch(p -> Langs.mix(m, p).kotlin())) return lock;
        String version = kotlinVersion(lock, m);
        // Each plugin the lock does not pin: the previous lock's row, else its jar fetched. The jars
        // come down at once and are answered in order, so the rows, and the plugin a missing jar
        // names, are what one fetch after another gave.
        List<Coordinate> uses = new ArrayList<>();
        List<Lockfile.@Nullable PluginEntry> keptRows = new ArrayList<>();
        List<Coordinate> toFetch = new ArrayList<>();
        for (Langs.KotlinPluginUse use : Langs.kotlinPluginUses(m, lock, version)) {
            Coordinate c = use.coordinate();
            if (pinned(lock, c) != null) continue;
            Lockfile.PluginEntry kept = previous == null ? null : row(previous, c);
            uses.add(c);
            keptRows.add(kept);
            if (kept == null) toFetch.add(c);
        }
        if (uses.isEmpty()) return lock;
        List<Optional<RepoGroup.RepoFetched>> hits = ArtifactFanOut.artifacts(repos, toFetch);
        List<Lockfile.PluginEntry> rows = new ArrayList<>(lock.plugins());
        int next = 0;
        for (int i = 0; i < uses.size(); i++) {
            Coordinate c = uses.get(i);
            Lockfile.PluginEntry row = keptRows.get(i);
            if (row == null) {
                var hit = hits.get(next++)
                        .orElseThrow(() -> new IOException("the Kotlin compiler plugin " + c.toGav()
                                + " is in no repository the member declares"));
                row = Lockfile.PluginEntry.fetched(
                        c.module(),
                        c.version(),
                        "sha256:" + hit.fetched().sha256(),
                        hit.repo().name() + "+" + hit.repo().baseUrl());
            }
            rows.add(row);
        }
        return lock.withPlugins(rows);
    }

    /** A compiler a member's compile loads: its closure's roots (the first names it) and its name. */
    record Compiler(String name, List<Coordinate> roots) {
        Coordinate root() {
            return roots.getFirst();
        }

        List<String> withSpecs() {
            List<String> out = new ArrayList<>();
            for (Coordinate c : roots.subList(1, roots.size())) out.add(c.toString());
            return out;
        }
    }

    /** The compilers {@code m}'s main, fixtures and test compiles load, at the versions {@code lock} gives them. */
    static List<Compiler> compilers(Members.Member m, Lockfile lock) {
        // The fixtures are production code: they run what the main compile runs.
        Langs.Mix own = Langs.mix(m, Part.MAIN);
        Langs.Mix fixtures = Langs.mix(m, Part.FIXTURES);
        Langs.Mix main = new Langs.Mix(
                own.kotlin() || fixtures.kotlin(), own.groovy() || fixtures.groovy(), own.scala() || fixtures.scala());
        Langs.Mix test = Langs.mix(m, Part.TESTS);
        JkBuild b = m.build();
        List<Compiler> out = new ArrayList<>();
        if (main.kotlin() || test.kotlin()) {
            out.add(new Compiler(
                    "Kotlin", List.of(coordinate(KotlinBtaResolver.BTA_IMPL_MODULE, kotlinVersion(lock, m)))));
        }
        // KSP's round runs ahead of a Kotlin compile whose member has processors (Langs.ksp).
        if (main.kotlin() && ProcessorTables.any(b, false) || test.kotlin() && ProcessorTables.any(b, true)) {
            out.add(new Compiler("KSP", List.of(coordinate(KspResolver.KSP_AA_MODULE, KspResolver.versionFor(b)))));
        }
        if (main.groovy() || test.groovy()) {
            String v = CompileToolchain.groovyVersionFor(lock, b);
            String version = v == null || v.isBlank() ? LanguageCompiler.GROOVY.standard() : v;
            out.add(new Compiler("Groovy", List.of(coordinate(GroovyToolResolver.GROOVY_MODULE, version))));
        }
        if (main.scala() || test.scala()) {
            String version = ScalaCompile.version(b, lock);
            out.add(new Compiler(
                    "Scala",
                    List.of(
                            coordinate(ScalaResolver.COMPILER_MODULE, version),
                            coordinate(ScalaResolver.BRIDGE_MODULE, version))));
        }
        return out;
    }

    private static Coordinate coordinate(String module, String version) {
        int colon = module.indexOf(':');
        return Coordinate.of(module.substring(0, colon), module.substring(colon + 1), version);
    }

    /**
     * {@code lock} with a closure row for every compiler {@code m} compiles with ({@link
     * #compilers}) and a row pinning each jar of it: the {@code previous} lock's rows for the same
     * roots, else the closure resolved through {@code repos} as the compile resolves it, each jar
     * fetched and pinned by its bytes (taking closures {@code warm} started). A closure that cannot be
     * solved now (offline, without its POMs) is left out and {@code warn} told which compiler that
     * leaves unpinned; one that is solved and lacks a jar fails ({@link Unfetched}).
     */
    static Lockfile pinCompilers(
            Lockfile lock,
            @Nullable Lockfile previous,
            Members.Member m,
            RepoGroup repos,
            CompilerWarm warm,
            Consumer<String> warn)
            throws IOException, InterruptedException {
        List<Compiler> compilers = compilers(m, lock);
        List<ToolEntry> pinnedBefore = lock.tools();
        // Every compiler's closure at once (a Kotlin and a Groovy compile in one member are two
        // solves and two sets of jars), merged in the compilers' order as one after another did.
        List<ArtifactFanOut.Fetch<Optional<List<ToolEntry>>>> closures = new ArrayList<>(compilers.size());
        for (Compiler c : compilers) {
            closures.add(() -> {
                if (ToolEntry.closureIn(pinnedBefore, c.root().toString(), c.withSpecs(), null) != null)
                    return Optional.empty();
                return Optional.ofNullable(warm.closure(m.id(), c, () -> closure(c, previous, repos)));
            });
        }
        List<Optional<List<ToolEntry>>> answers = new ArrayList<>(closures.size());
        if (closures.size() == 1) answers.add(closures.getFirst().fetch());
        else if (closures.size() > 1) answers = ArtifactFanOut.concurrently(closures);
        List<ToolEntry> rows = new ArrayList<>(pinnedBefore);
        boolean added = false;
        for (int i = 0; i < compilers.size(); i++) {
            Compiler c = compilers.get(i);
            if (ToolEntry.closureIn(rows, c.root().toString(), c.withSpecs(), null) != null) continue;
            if (answers.get(i).isEmpty()) {
                warn.accept(
                        m.name() + ": the " + c.name() + " compiler " + c.root().version()
                                + " is left unpinned in jk-lock.toml: its closure could not be resolved now;"
                                + " run `jk lock` with the network to pin it");
                continue;
            }
            for (ToolEntry row : answers.get(i).get()) {
                if (!rows.contains(row)) rows.add(row);
            }
            added = true;
        }
        return added ? lock.withTools(rows) : lock;
    }

    /**
     * The compilers of {@code m} whose versions its tool versions give before its graph is solved
     * (Kotlin's and Scala's, as {@link #compilers} names them over a lock stamped with {@code
     * tools}): those a resolve may start ahead ({@link CompilerWarm}). Groovy's follows the solved
     * graph, so it is not among them.
     */
    static List<Compiler> beforeSolve(Members.Member m, LanguageRuntimeInject.ToolVersions tools) {
        Lockfile stamped = MemberSolve.stamped(Lockfile.EMPTY, tools);
        List<Compiler> out = new ArrayList<>();
        for (Compiler c : compilers(m, stamped)) {
            if (c.name().equals("Kotlin") && tools.kotlin() != null) out.add(c);
            if (c.name().equals("Scala") && tools.scala() != null) out.add(c);
        }
        return out;
    }

    /**
     * {@code c}'s closure rows: the {@code previous} lock's when it holds them all, else resolved
     * through {@code repos}; none when it cannot be solved. A closure solved short of a jar is an
     * {@link Unfetched}: pinned without it, the compiler would run without it.
     */
    static @Nullable List<ToolEntry> closure(Compiler c, @Nullable Lockfile previous, RepoGroup repos)
            throws InterruptedException {
        ToolEntry kept = previous == null
                ? null
                : ToolEntry.closureIn(previous.tools(), c.root().toString(), c.withSpecs(), null);
        List<ToolEntry> rows = kept != null ? rowsOf(kept, previous) : null;
        if (rows != null) return rows;
        try {
            return resolve(c, repos);
        } catch (Unfetched missing) {
            throw missing;
        } catch (IOException | RuntimeException unresolved) {
            // Offline, or a repository without the compiler: the lock goes without its rows,
            // and the compile says so (check) rather than the resolve failing.
            Log.info("pack-host: the " + c.name() + " compiler " + c.root().toGav() + " is not pinned: "
                    + unresolved.getMessage());
            return null;
        }
    }

    /** {@code closure}'s row and the row pinning each of its jars in {@code lock}; null when one is missing. */
    private static @Nullable List<ToolEntry> rowsOf(ToolEntry closure, Lockfile lock) {
        List<ToolEntry> out = new ArrayList<>(List.of(closure));
        for (ClosureJar jar : closure.closureJars()) {
            Coordinate c = jar.jar();
            ToolEntry pin = null;
            for (ToolEntry row : lock.tools()) if (row.pins(c)) pin = row;
            if (pin == null) return null;
            out.add(pin);
        }
        return out;
    }

    /** A jar of a compiler's solved closure that could not be fetched: the lock is not written. */
    static final class Unfetched extends RuntimeException {
        Unfetched(Compiler c, IOException why) {
            super(
                    "the " + c.name() + " compiler " + c.root().toGav() + " cannot be pinned whole: "
                            + why.getMessage(),
                    why);
        }
    }

    /** {@code c}'s closure resolved and fetched: its closure row, then a row per jar. */
    private static List<ToolEntry> resolve(Compiler c, RepoGroup repos) throws IOException, InterruptedException {
        List<Dependency> roots = new ArrayList<>();
        for (Coordinate r : c.roots()) roots.add(new Dependency(r.module(), VersionSelector.parse("=" + r.version())));
        Resolution resolution = new PubGrubResolver(repos).resolve(roots);
        List<Coordinate> modules = new ArrayList<>();
        for (Resolution.ResolvedModule mod : resolution.modules().values()) modules.add(mod.coordinate());
        // The closure's jars at once, answered in resolution order (Kotlin's is a dozen jars, one
        // of them the compiler at about 60 MB): one after another they took the sum of their waits.
        List<Optional<RepoGroup.RepoFetched>> hits;
        try {
            hits = ArtifactFanOut.artifacts(repos, modules);
        } catch (IOException unfetched) {
            throw new Unfetched(c, unfetched);
        }
        List<Coordinate> jars = new ArrayList<>();
        List<ToolEntry> pins = new ArrayList<>();
        for (int i = 0; i < modules.size(); i++) {
            Coordinate coord = modules.get(i);
            // A POM-only module (a BOM, a parent) carries no jar, as the compile's own closure omits it.
            if (hits.get(i).isEmpty()) continue;
            jars.add(coord);
            pins.add(ToolEntry.single(coord, hits.get(i).get().fetched().sha256()));
        }
        if (jars.isEmpty())
            throw new IOException("the " + c.name() + " compiler " + c.root().toGav() + " resolved to no jars");
        jars.sort(Comparator.comparing(Coordinate::toString));
        List<ToolEntry> out = new ArrayList<>();
        out.add(ToolEntry.closureOf(
                c.root(),
                c.roots().subList(1, c.roots().size()),
                null,
                jars.stream().map(ClosureJar::everywhere).toList()));
        out.addAll(pins);
        return out;
    }

    /**
     * Holds the compilers {@code m} compiles with to the lock before they are planned: every jar of
     * the closure each loads ({@code tools}, as {@link Langs} resolved it) must have a digest the
     * lock's closure row for it pins, else the compile is refused naming the jar. A lock with no
     * closure row for a compiler (written before compilers were pinned, or read frozen from a jk
     * workspace's own lock) is said, one warning per compiler, and the compile goes on.
     */
    static List<String> check(Members.Member m, Lockfile lock, Map<String, Langs.Tool> tools) throws IOException {
        List<String> warnings = new ArrayList<>();
        for (Compiler c : compilers(m, lock)) {
            Langs.Tool tool = tools.get(c.name());
            if (tool == null) continue;
            ToolEntry row = ToolEntry.closureIn(lock.tools(), c.root().toString(), c.withSpecs(), null);
            if (row == null) {
                warnings.add(m.name() + ": jk-lock.toml does not pin the " + c.name() + " compiler "
                        + c.root().version() + " by digest; run `jk lock` to pin it");
                continue;
            }
            Set<String> pinned = new HashSet<>();
            for (ClosureJar jar : row.closureJars()) {
                Coordinate jc = jar.jar();
                for (ToolEntry pin : lock.tools()) {
                    if (pin.pins(jc)) pinned.add(pin.sha256Hex(jc.classifier()));
                }
            }
            for (Path jar : tool.closure()) {
                String sha = tool.shas().get(jar);
                if (sha == null || !pinned.contains(sha)) {
                    throw new Unpinned(
                            c.name(),
                            "the " + c.name() + " compiler's " + jar.getFileName() + " (sha256 " + sha
                                    + ") is not a jar jk-lock.toml pins for "
                                    + c.root().toGav() + "; run `jk lock`");
                }
            }
        }
        return warnings;
    }

    /** A compiler jar the lock pins other bytes for. */
    static final class Unpinned extends IOException {
        private final String compiler;

        Unpinned(String compiler, String message) {
            super(message);
            this.compiler = compiler;
        }

        /** The compiler's name ({@link Compiler#name}). */
        String compiler() {
            return compiler;
        }
    }

    private static Lockfile.@Nullable PluginEntry row(Lockfile lock, Coordinate c) {
        for (Lockfile.PluginEntry row : lock.plugins()) {
            if (row.coordinate().equals(c.module()) && row.version().equals(c.version())) {
                return row;
            }
        }
        return null;
    }
}
