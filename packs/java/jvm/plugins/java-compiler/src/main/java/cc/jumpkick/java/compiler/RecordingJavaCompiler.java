// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Classpaths;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.function.BiConsumer;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;
import xsbti.FileConverter;
import xsbti.Logger;
import xsbti.Reporter;
import xsbti.VirtualFile;
import xsbti.compile.IncToolOptions;
import xsbti.compile.JavaCompiler;
import xsbti.compile.Output;

/**
 * Records which sources javac was actually handed. Zinc decides the set per cycle and does not
 * report it, so the only place to observe it is at the tool boundary — hence a decorator rather
 * than a query.
 */
final class RecordingJavaCompiler implements JavaCompiler {

    private final JavaCompiler delegate;
    private final FileConverter converter;
    private final List<Path> compiledSources = new ArrayList<>();
    private final HashSet<Path> seen = new HashSet<>(); // O(1) dedup instead of O(n) contains

    /** The module's {@code module-info.java}, handed to javac with every subset; null when it has none. */
    private @Nullable VirtualFile descriptor;

    /** What stands in for types the libraries name and nobody has, seen by the analysis and not by javac. */
    private @Nullable MissingTypes missing;

    /** What to do with the classes javac wrote, before the analysis reads them. */
    private @Nullable Runnable beforeAnalysis;

    /** Told of the sources of each javac run before it starts. */
    private Consumer<List<Path>> compiling = sources -> {};

    /** Told of the sources of each javac run after it, and whether it passed. */
    private BiConsumer<List<Path>, Boolean> compiled = (sources, passed) -> {};

    RecordingJavaCompiler(JavaCompiler delegate, FileConverter converter) {
        this.delegate = delegate;
        this.converter = converter;
    }

    /**
     * Compile {@code descriptor} with every set of sources Zinc hands over. An incremental cycle
     * passes only the sources it invalidated, and Zinc deletes the classes it holds stale before
     * javac runs, {@code module-info.class} among them; without the descriptor in the set nothing
     * writes it back, and the jar, and every module that requires this one, lose the module. With
     * it, the subset also compiles as part of the named module, as a full compile does.
     */
    void alwaysCompiling(@Nullable VirtualFile descriptor) {
        this.descriptor = descriptor;
    }

    /** Take the stand-ins of {@code types} off the classpath Zinc hands javac, which would compile against them. */
    void hiding(MissingTypes types) {
        this.missing = types;
    }

    /** Run {@code step} after each javac run that succeeded. */
    void beforeAnalysis(Runnable step) {
        this.beforeAnalysis = step;
    }

    /** Tell {@code listener} the sources of each javac run before it starts. */
    void compiling(Consumer<List<Path>> listener) {
        this.compiling = listener;
    }

    /** Tell {@code listener} the sources of each javac run once it ended, and whether it passed. */
    void compiled(BiConsumer<List<Path>, Boolean> listener) {
        this.compiled = listener;
    }

    List<Path> compiledSources() {
        return compiledSources;
    }

    @Override
    public boolean run(
            VirtualFile[] sources,
            String[] options,
            Output output,
            IncToolOptions incToolOptions,
            Reporter reporter,
            Logger log) {
        VirtualFile[] handed = withDescriptor(sources);
        List<Path> paths = new ArrayList<>();
        for (VirtualFile vf : handed) {
            Path path = converter.toPath(vf);
            paths.add(path);
            if (seen.add(path)) compiledSources.add(path);
        }
        compiling.accept(paths);
        boolean ok = delegate.run(handed, withoutStandIns(options), output, incToolOptions, reporter, log);
        compiled.accept(paths, ok);
        if (ok && beforeAnalysis != null) beforeAnalysis.run();
        return ok;
    }

    private String[] withoutStandIns(String[] options) {
        if (missing == null) return options;
        Path standIns = missing.directory().toAbsolutePath().normalize();
        String[] out = options.clone();
        for (int i = 1; i < out.length; i++) {
            if (!out[i - 1].equals("-classpath") && !out[i - 1].equals("-cp")) continue;
            out[i] = Classpaths.join(Classpaths.split(out[i]).stream()
                    .filter(entry -> !entry.toAbsolutePath().normalize().equals(standIns))
                    .toList());
        }
        return out;
    }

    private VirtualFile[] withDescriptor(VirtualFile[] sources) {
        VirtualFile mine = descriptor;
        if (mine == null || sources.length == 0) return sources;
        Path path = converter.toPath(mine);
        for (VirtualFile vf : sources) {
            if (converter.toPath(vf).equals(path)) return sources;
        }
        VirtualFile[] out = Arrays.copyOf(sources, sources.length + 1);
        out[sources.length] = mine;
        return out;
    }
}
