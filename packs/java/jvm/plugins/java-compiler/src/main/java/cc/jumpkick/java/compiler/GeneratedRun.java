// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.java.compiler.GeneratedProvenance.Canon;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.Collection;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The generated files of one compile while it runs. Before each javac run the files generated from
 * the sources it compiles are taken away, with their classes, so that a processor meets what it meets
 * in a clean compile: the class output is on the class path, and Dagger writes no factory it finds
 * there already. A compile that fails gets them back and loses what its processors wrote, as Zinc
 * does with the classes it knows of: the ledger and the analysis stay last compile's, and an edit
 * that is undone compiles nothing.
 */
final class GeneratedRun implements AutoCloseable {

    private final Canon canon;
    private final @Nullable Path srcRoot;
    private final Path classRoot;
    private final Set<Path> present;
    private final Map<Path, Path> copies;
    private final ApProvenance provenance;

    /** Last compile's generated files with their origins, less those taken away. */
    private final Map<Path, Set<Path>> previous;

    /** Where the files taken away wait for the compile to pass. */
    private final Path aside;

    private final Map<Path, Path> taken = new HashMap<>();
    private boolean passed;

    /** Over {@code job}'s outputs; {@code whole} when the compile continues from nothing, its outputs cleared. */
    static GeneratedRun of(JavaCompileJob job, ApProvenance provenance, boolean whole) throws IOException {
        Path workdir = Objects.requireNonNull(job.workdir(), "a compile has a workdir");
        return new GeneratedRun(
                job.sourceOutput(),
                job.classOutput(),
                job.sources(),
                provenance,
                workdir.resolve("generated-aside"),
                whole);
    }

    private GeneratedRun(
            @Nullable Path sourceOutput,
            Path classOutput,
            List<Path> sources,
            ApProvenance provenance,
            Path aside,
            boolean whole)
            throws IOException {
        GeneratedProvenance ledger = GeneratedProvenance.of(classOutput);
        this.canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        this.srcRoot = sourceOutput == null ? null : canon.canonical(sourceOutput);
        this.classRoot = canon.canonical(classOutput);
        this.present = canon.all(sources);
        this.copies = ledger.copies(canon);
        this.provenance = provenance;
        this.previous = whole ? new LinkedHashMap<>() : ledger.read(canon);
        this.aside = aside;
        PathUtil.deleteRecursively(aside);
    }

    /** javac is about to compile {@code sources}: what came from them alone goes. */
    void compiling(Collection<Path> sources) {
        if (previous.isEmpty() && provenance.generated.isEmpty()) return;
        Set<Path> compiled = canon.all(sources);
        try {
            take(previous, compiled, true);
            take(provenance.generated, compiled, false);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** {@code last}: they are last compile's, to be put back if this one fails; else an earlier javac run's of this one. */
    private void take(Map<Path, Set<Path>> generated, Set<Path> compiled, boolean last) throws IOException {
        for (var it = generated.entrySet().iterator(); it.hasNext(); ) {
            Map.Entry<Path, Set<Path>> e = it.next();
            Set<Path> origins = canon.all(e.getValue());
            if (origins.isEmpty() || !origins.stream().allMatch(o -> compiled.contains(o) || !present.contains(o)))
                continue;
            it.remove();
            Path gen = canon.canonical(e.getKey());
            if (last) keep(gen);
            GeneratedProvenance.remove(gen, srcRoot, classRoot, copies);
        }
    }

    private void keep(Path gen) throws IOException {
        for (Path file : GeneratedProvenance.outputs(gen, srcRoot, classRoot)) {
            if (!Files.exists(file)) continue;
            Files.createDirectories(aside);
            Path kept = aside.resolve(Integer.toString(taken.size()));
            Files.copy(file, kept, StandardCopyOption.COPY_ATTRIBUTES);
            taken.put(file, kept);
        }
    }

    /** The compile passed: what it wrote stays. */
    void passed() {
        passed = true;
    }

    @Override
    public void close() throws IOException {
        if (!passed) {
            for (Path gen : provenance.generated.keySet()) {
                GeneratedProvenance.remove(canon.canonical(gen), srcRoot, classRoot, copies);
            }
            for (Map.Entry<Path, Path> e : taken.entrySet()) {
                Files.createDirectories(e.getKey().getParent());
                Files.move(e.getValue(), e.getKey(), StandardCopyOption.REPLACE_EXISTING);
            }
        }
        if (!taken.isEmpty()) PathUtil.deleteRecursively(aside);
    }
}
