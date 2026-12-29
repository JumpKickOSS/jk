// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Which generated file came from which source, carried across builds in a ledger beside the class
 * output: {@code target/incremental/classes-generated.tsv} for {@code target/classes}.
 *
 * <p>Its own owner because it answers a question Zinc cannot: generated files are not in Zinc's
 * source set, so their class files are unattributed products it never prunes. Deciding that a
 * generated file is now stale needs last run's origin map, and that map is a fact about the workdir
 * with a lifetime longer than one compile — unrelated to the invalidation analysis {@link
 * ZincWorkdir} keeps in the compile-state directory.
 *
 * <p>The ledger lives with the files it names rather than in that directory, which is cache: an
 * idle prune takes the compile state whole and leaves {@code target/classes} as it was, and a full
 * compile that then found no ledger could not delete the files a processor reads back and merges
 * into, so Helidon's {@code service-registry.json} would keep the row of a source deleted since.
 * {@code rm -rf target} takes the ledger together with those files. The engine keeps a copy in the
 * compile state and lays it back on a hit of the compile that wrote it; a hit of any other lays the
 * classes back without it, and a class output with classes the analysis does not name and no
 * ledger to vouch for them is compiled whole ({@link ZincJavaCompiler}).
 *
 * <p>Paths are compared through {@link Canon}, which resolves links in directories only: a source
 * file that is itself a link never reaches this class, because jk's source walks do not follow file
 * links and the generated trees are written by javac and jk's own plugins.
 */
final class GeneratedProvenance {

    private final Path file;

    /** The resources copied into the class output: a generated file at one goes back to its resource. */
    private final CopiedResources copied;

    private GeneratedProvenance(Path file, CopiedResources copied) {
        this.file = file;
        this.copied = copied;
    }

    /** The ledger of what processors generated into {@code classOutput} and its source output. */
    static GeneratedProvenance of(Path classOutput) {
        return new GeneratedProvenance(ledgerFor(classOutput), CopiedResources.of(classOutput));
    }

    /** {@code target/incremental/classes-generated.tsv} for {@code target/classes}: beside the references. */
    static Path ledgerFor(Path classOutput) {
        Path classes = classOutput.toAbsolutePath().normalize();
        Path target = classes.getParent();
        if (target == null) throw new IllegalArgumentException("a class output has a parent: " + classOutput);
        return target.resolve("incremental").resolve(classes.getFileName() + "-generated.tsv");
    }

    /**
     * Reconcile annotation-processor outputs against the previous build's provenance, then persist
     * the merged map for the next build. A generated file recorded last time and not regenerated
     * this run is stale once none of its origins can still vouch for it: an origin that was
     * recompiled this run had its chance to regenerate the file, and an origin no longer in
     * {@code sources} was deleted. Its generated source and class files are deleted. A row with no
     * origins is dropped from the map, since nothing can attribute the file. A row whose origin
     * is present and was not recompiled is kept as is. After a {@code full} compile there is nothing
     * to prune: {@link #deletePrevious} took last run's files before it, so one that is there again
     * was written again.
     *
     * <p>Every path that takes part in a comparison below goes through one {@link Canon} first.
     * Each question asked here — is this source still present, was it recompiled, was this file
     * regenerated, is it under my own output root — is "are these two names the same file", and
     * only a link-resolved form answers it.
     */
    void reconcile(
            @Nullable Path sourceOutput,
            Path classOutput,
            List<Path> sources,
            List<Path> compiledSources,
            Map<Path, Set<Path>> newProv,
            boolean full)
            throws IOException {
        Canon canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        Path srcRoot = sourceOutput == null ? null : canon.canonical(sourceOutput);
        Path classRoot = canon.canonical(classOutput);
        Map<Path, Set<Path>> prev = full ? Map.of() : read(canon);
        Set<Path> present = canon.all(sources);
        Set<Path> recompiled = canon.all(compiledSources);
        Set<Path> regenerated = canon.all(newProv.keySet()); // this run's generated files
        Map<Path, Path> copies = copied.byCanonical(canon);

        Map<Path, Set<Path>> merged = new LinkedHashMap<>();
        for (Map.Entry<Path, Set<Path>> e : prev.entrySet()) {
            Path gen = e.getKey(); // canonical on read
            Set<Path> origins = e.getValue();
            if (regenerated.contains(gen)) continue; // regenerated this run — newProv is authoritative
            if (origins.isEmpty()) continue; // nothing attributes it — drop the row
            if (origins.stream().allMatch(o -> recompiled.contains(o) || !present.contains(o))) {
                remove(gen, srcRoot, classRoot, copies); // no origin can vouch for it any more → prune
            } else {
                merged.put(gen, origins); // owned by a present source that was not recompiled — keep
            }
        }
        for (Map.Entry<Path, Set<Path>> e : newProv.entrySet()) {
            Path gen = canon.canonical(e.getKey());
            // One its processor deleted again is not there to be missed (intact).
            if (Files.exists(gen)) merged.put(gen, canon.all(e.getValue()));
        }
        write(merged);
    }

    /**
     * Delete every file the previous build's processors generated under the two output roots, with
     * the classes of each generated source, before a compile of every source. Such a compile runs
     * every processor over every source, so each file that is still wanted is written again; one left
     * in place is a file a processor can read back through the {@code Filer} and merge this run's
     * rows into, which carries a deleted source's row into a full build and into the action cache
     * that stores it. A generated file at a copied resource's path goes back to the resource: that
     * is what the processor reads and merges into. The map itself is left for {@link #reconcile}
     * to rewrite.
     */
    void deletePrevious(@Nullable Path sourceOutput, Path classOutput) throws IOException {
        Canon canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        Path srcRoot = sourceOutput == null ? null : canon.canonical(sourceOutput);
        Path classRoot = canon.canonical(classOutput);
        Map<Path, Path> copies = copied.byCanonical(canon);
        for (Path gen : read(canon).keySet()) {
            boolean ours = gen.startsWith(classRoot) || (srcRoot != null && gen.startsWith(srcRoot));
            if (ours) remove(gen, srcRoot, classRoot, copies);
        }
    }

    /**
     * The files under {@code classOutput} a processor reads as resources this compile: every copied
     * resource after a compile of every source ({@link #deletePrevious} put each back), else those
     * no processor wrote in an earlier run, which still hold the resource's bytes. Reading one back
     * is not a merge into last run's output.
     */
    Predicate<Path> pristine(@Nullable Path sourceOutput, Path classOutput, boolean full) throws IOException {
        Canon canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        Set<Path> out = new HashSet<>(copied.byCanonical(canon).keySet());
        if (!full) out.removeAll(read(canon).keySet());
        if (out.isEmpty()) return p -> false;
        return p -> out.contains(canon.canonical(p));
    }

    /** The copied resources by {@code canon}'s spelling of each copy, with the resource of each. */
    Map<Path, Path> copies(Canon canon) {
        return copied.byCanonical(canon);
    }

    /** {@link #deleteOutputs}, except that a copied resource goes back to its resource's bytes. */
    static void remove(Path gen, @Nullable Path srcRoot, Path classRoot, Map<Path, Path> copies) throws IOException {
        Path source = copies.get(gen);
        if (source != null) CopiedResources.reset(gen, source);
        else deleteOutputs(gen, srcRoot, classRoot);
    }

    /**
     * The class files under {@code classOutput} the recorded generated files account for: a class
     * a processor wrote itself, and every class of a generated source under {@code sourceOutput} —
     * {@code Stem.class} and {@code Stem$*.class} in the package directory its path maps to.
     */
    Owned ownedClassFiles(@Nullable Path sourceOutput, Path classOutput) throws IOException {
        Canon canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        Path srcRoot = sourceOutput == null ? null : canon.canonical(sourceOutput);
        Path classRoot = canon.canonical(classOutput);
        Set<Path> files = new HashSet<>();
        Set<Path> stems = new HashSet<>();
        for (Path gen : read(canon).keySet()) {
            String name = gen.getFileName().toString();
            if (srcRoot != null && name.endsWith(".java") && gen.startsWith(srcRoot)) {
                Path pkgDir = classRoot.resolve(srcRoot.relativize(gen)).getParent();
                if (pkgDir != null) stems.add(pkgDir.resolve(name.substring(0, name.length() - ".java".length())));
            } else if (gen.startsWith(classRoot)) {
                files.add(gen);
            }
        }
        return new Owned(canon, files, stems);
    }

    /**
     * Whether every file the ledger names is there. Only its processor writes a generated file, and an
     * incremental compile runs that over the sources it recompiles alone, so one that is missing
     * stays missing until a whole compile.
     */
    boolean intact(@Nullable Path sourceOutput, Path classOutput) throws IOException {
        Canon canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        for (Path gen : read(canon).keySet()) {
            if (!Files.exists(gen)) return false;
        }
        return true;
    }

    /** Membership test over the class files under a class output; see {@link #ownedClassFiles}. */
    record Owned(Canon canon, Set<Path> files, Set<Path> stems) {
        boolean owns(Path classFile) {
            Path c = canon.canonical(classFile);
            if (files.contains(c)) return true;
            Path dir = c.getParent();
            String name = c.getFileName().toString();
            if (dir == null || !name.endsWith(".class")) return false;
            String whole = name.substring(0, name.length() - ".class".length());
            if (stems.contains(dir.resolve(whole))) return true;
            // A generated type's own name may hold a dollar ($AutoValue_Point), so each one may be
            // where a nested type's name begins.
            for (int at = whole.indexOf('$', 1); at > 0; at = whole.indexOf('$', at + 1)) {
                if (stems.contains(dir.resolve(whole.substring(0, at)))) return true;
            }
            return false;
        }
    }

    /** All three arguments are already {@link Canon#canonical}, which is what makes the containment test valid. */
    private static void deleteOutputs(Path gen, @Nullable Path srcRoot, @Nullable Path classRoot) throws IOException {
        for (Path file : outputs(gen, srcRoot, classRoot)) Files.deleteIfExists(file);
    }

    /** {@code gen} itself and, for a source under {@code srcRoot}, its class files under {@code classRoot}. */
    static List<Path> outputs(Path gen, @Nullable Path srcRoot, @Nullable Path classRoot) throws IOException {
        List<Path> outputs = new ArrayList<>();
        outputs.add(gen);
        String name = gen.getFileName().toString();
        if (srcRoot == null || classRoot == null || !name.endsWith(".java")) return outputs;
        if (!gen.startsWith(srcRoot)) return outputs; // a resource written somewhere else; not ours to map
        Path rel = srcRoot.relativize(gen);
        Path pkgDir = classRoot.resolve(rel).getParent();
        if (pkgDir == null || !Files.isDirectory(pkgDir)) return outputs;
        String stem = name.substring(0, name.length() - ".java".length());
        PathUtil.forEachChild(pkgDir, (c, attrs) -> {
            String cn = c.getFileName().toString();
            // <stem>.class plus nested/anonymous <stem>$Inner.class
            return !(cn.equals(stem + ".class") || cn.startsWith(stem + "$")) || outputs.add(c);
        });
        return outputs;
    }

    /**
     * One reconcile's answer to "which file is this": absolute, {@code ..}-free and with every link in
     * the directory prefix resolved, so that two names for one file compare equal.
     *
     * <p>The paths meeting here come from three sources that disagree about links, and none of them
     * says so: javac real-paths the URIs it returns from {@code Filer} and {@code Trees}, Zinc's
     * converter reports the path it was handed, and an output root arrives as the build wrote it.
     * {@code toAbsolutePath().normalize()} resolves {@code ..} and nothing else, so one link
     * anywhere in the prefix is enough to make a true containment test read false —
     * {@code /private/var/…/gen-src/app/WidgetGen.java} is not {@code startsWith}
     * {@code /var/…/gen-src}, and the stale class file survives the prune this class exists to
     * perform. macOS reaches that state with no help, because {@code $TMPDIR} lives under the
     * {@code /var} → {@code /private/var} link; a symlinked workspace, worktree or {@code $HOME}
     * reaches it anywhere.
     *
     * <p>Links live in directories, not in the files this class compares, so the filesystem is asked
     * once per root and once per other directory rather than once per file: a path beneath a root is
     * the root's real path plus the lexical remainder, and any other file is its directory's real
     * path plus its name. {@code toRealPath} costs two orders of magnitude more than the lexical
     * form on Windows, and a compile hands over thousands of files in a few hundred directories.
     *
     * <p>Real-pathing the deepest ancestor that exists and re-appending the rest is what lets this
     * be applied unconditionally, to a path that is not on disk: a {@code sourceOutput} the first
     * build has not created yet, and a generated file in the instant after it is deleted.
     */
    static final class Canon {

        /** Both spellings of each root — as given and as resolved — to the resolved one. */
        private final Map<Path, Path> roots = new LinkedHashMap<>();

        private final Map<Path, Path> dirs = new HashMap<>();
        private int realPathCalls;

        Canon(Collection<Path> roots) {
            for (Path root : roots) {
                Path abs = root.toAbsolutePath().normalize();
                Path real = realDir(abs);
                this.roots.put(abs, real);
                this.roots.put(real, real);
            }
        }

        Path canonical(Path p) {
            Path abs = p.toAbsolutePath().normalize();
            for (Map.Entry<Path, Path> root : roots.entrySet()) {
                if (abs.startsWith(root.getKey()))
                    return root.getValue().resolve(root.getKey().relativize(abs));
            }
            Path parent = abs.getParent();
            Path name = abs.getFileName();
            if (parent == null || name == null) return abs;
            return realDir(parent).resolve(name);
        }

        Set<Path> all(Collection<Path> paths) {
            Set<Path> out = new HashSet<>();
            for (Path p : paths) out.add(canonical(p));
            return out;
        }

        /** How many times the filesystem was asked; one per root and per distinct directory. */
        int realPathCalls() {
            return realPathCalls;
        }

        private Path realDir(Path dir) {
            Path known = dirs.get(dir);
            if (known != null) return known;
            Path real;
            try {
                realPathCalls++;
                real = dir.toRealPath();
            } catch (IOException notThere) {
                Path parent = dir.getParent();
                Path name = dir.getFileName();
                real = parent == null || name == null ? dir : realDir(parent).resolve(name);
            }
            dirs.put(dir, real);
            return real;
        }
    }

    /**
     * Canonicalized on the way in rather than trusted, because the file outlives the build that
     * wrote it: it may carry paths from before the workspace moved, or from before a link in its prefix was repointed. The alternative — trusting the file
     * because {@link #write} emits canonical paths — makes correctness depend on who wrote it.
     */
    Map<Path, Set<Path>> read(Canon canon) throws IOException {
        Map<Path, Set<Path>> out = new LinkedHashMap<>();
        if (!Files.isRegularFile(file)) return out;
        for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
            if (line.isBlank()) continue;
            // A row may name no origin: a file written with no originating elements, as Helidon writes
            // service-registry.json. It is still a generated file, and the one deletePrevious exists for.
            String[] parts = line.split("\t");
            try {
                Set<Path> origins = new HashSet<>();
                for (int i = 1; i < parts.length; i++) origins.add(canon.canonical(Path.of(unescape(parts[i]))));
                out.put(canon.canonical(Path.of(unescape(parts[0]))), origins);
            } catch (InvalidPathException malformed) {
                // A row this jk cannot read is a row it cannot prune for; the next write drops it.
            }
        }
        return out;
    }

    private void write(Map<Path, Set<Path>> prov) throws IOException {
        StringBuilder out = new StringBuilder();
        for (Map.Entry<Path, Set<Path>> e : prov.entrySet()) {
            out.append(escape(e.getKey().toString()));
            for (Path origin : e.getValue()) out.append('\t').append(escape(origin.toString()));
            out.append('\n');
        }
        // Written beside and renamed over: a compile killed mid-write leaves last run's map, not
        // a truncated one whose missing rows would read as classes nobody generated.
        AtomicWrites.replace(file, out.toString());
    }

    /**
     * TSV needs its delimiters out of the data: a tab or newline is legal in a POSIX path, and
     * unescaped it split the record into bogus columns (or across lines) — the row read as
     * malformed, was silently skipped, and the prune this class exists to perform stopped for
     * that file.
     */
    static String escape(String s) {
        StringBuilder out = new StringBuilder(s.length());
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '\\' -> out.append("\\\\");
                case '\t' -> out.append("\\t");
                case '\n' -> out.append("\\n");
                case '\r' -> out.append("\\r");
                default -> out.append(c);
            }
        }
        return out.toString();
    }

    static String unescape(String s) {
        StringBuilder out = new StringBuilder(s.length());
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c != '\\' || i + 1 == s.length()) {
                out.append(c);
                continue;
            }
            char next = s.charAt(++i);
            switch (next) {
                case '\\' -> out.append('\\');
                case 't' -> out.append('\t');
                case 'n' -> out.append('\n');
                case 'r' -> out.append('\r');
                default -> out.append(c).append(next); // unreachable for rows this class wrote
            }
        }
        return out.toString();
    }
}
