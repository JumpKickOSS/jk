// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Classpaths;
import com.sun.source.util.JavacTask;
import java.io.IOException;
import java.io.StringWriter;
import java.io.UncheckedIOException;
import java.net.URLClassLoader;
import java.nio.charset.Charset;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.EnumSet;
import java.util.List;
import java.util.Set;
import javax.annotation.processing.Processor;
import javax.tools.Diagnostic;
import javax.tools.JavaFileManager;
import javax.tools.JavaFileObject;
import javax.tools.StandardJavaFileManager;
import javax.tools.StandardLocation;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import sbt.internal.inc.javac.DiagnosticsReporter;
import xsbti.Logger;
import xsbti.PathBasedFile;
import xsbti.Reporter;
import xsbti.VirtualFile;
import xsbti.compile.IncToolOptions;
import xsbti.compile.JavaCompiler;
import xsbti.compile.Output;

/**
 * ToolProvider javac for every in-process compile this worker runs, recording generated-file
 * provenance through its file manager when processors may run: there are processors to install,
 * or the options turn processing on and javac finds them on the classpath.
 *
 * <p>This is used instead of Zinc's {@code JavaCompiler.local} whether or not a processor path is
 * present, because the file manager it compiles through is pooled across compiles rather than opened
 * per compile — see {@link ReusedJavacFileManager} for what that is worth. Zinc's own compiler opens
 * one per compile, so a build that used it for its processor-free modules would pay full classpath
 * indexing on most of its compiles.
 */
final class ProvenanceJavac implements JavaCompiler {

    /** The processor path each run loads its processors from ({@link TaskProcessors}); empty for none. */
    private final List<Path> processorPath;

    /**
     * Whether javac's own processor-path lookups (its {@code -Xplugin} plugins) are of {@link
     * #processorPath}, and so go through a loader of this compile ({@link SharedProcessorPath});
     * else javac builds its own for the task.
     */
    private final boolean javacReadsPath;

    /**
     * The loader kept between compiles that those lookups go through ({@link PluginLoaders}); null:
     * they go through the task's own, the one its processors are on.
     */
    private final @Nullable URLClassLoader plugins;

    private final ApProvenance provenance;
    private final Charset encoding;

    /** Collects the inlined-constant edges javac's bytecode erases; see {@link ConstantDeps}. */
    private final @Nullable ConstantDeps constants;

    /**
     * The worker's reporter, which keeps javac's key beside each diagnostic; null hands the
     * diagnostics to whatever reporter Zinc passes, through its bridge, and the keys are lost.
     */
    private final @Nullable CollectingReporter keyed;

    ProvenanceJavac(
            List<Path> processorPath,
            boolean javacReadsPath,
            @Nullable URLClassLoader plugins,
            ApProvenance provenance,
            Charset encoding,
            @Nullable ConstantDeps constants,
            @Nullable CollectingReporter keyed) {
        this.processorPath = processorPath;
        this.javacReadsPath = javacReadsPath;
        this.plugins = plugins;
        this.provenance = provenance;
        this.encoding = encoding;
        this.constants = constants;
        this.keyed = keyed;
    }

    @Override
    public boolean run(
            VirtualFile[] sources,
            String[] options,
            Output output,
            IncToolOptions incToolOptions,
            Reporter reporter,
            Logger log) {
        var javac = ToolProvider.getSystemJavaCompiler();
        if (javac == null) throw new IllegalStateException("no system javac (run under a JDK)");
        CollectedDiagnostics diags = new CollectedDiagnostics();
        Path classOut = output.getSingleOutputAsPath().orElseThrow();
        List<Path> srcPaths = new ArrayList<>();
        for (VirtualFile vf : sources) {
            // Every source this worker compiles is a real file, because the converter Zinc is set
            // up with is PlainVirtualFileConverter. Refusing anything else is deliberate: this
            // path can only compile what it can name as a path, and dropping a source silently
            // would ship a jar with a class missing and no diagnostic to explain it.
            if (!(vf instanceof PathBasedFile pathFile)) {
                throw new IllegalStateException("source is not a file on disk: " + vf.id());
            }
            srcPaths.add(pathFile.toPath());
        }
        // A compile given no source path takes the class path for one, and javac compiles the newer of a
        // class and a source it finds there: a dependency's jar that carries its sources would put its
        // classes into this output. So the source path is there and empty. In a named module javac
        // refuses a source outside the source path it was given, so there it stays unset, on a manager
        // no compile set it on, and the class path answers for classes alone.
        Set<StandardLocation> locations = declaredLocations(options);
        boolean named = inNamedModule(srcPaths, locations, classOut);
        boolean emptySourcePath = !named && locations.add(StandardLocation.SOURCE_PATH);
        // This path reads sources through the file manager, and the charset given here is what
        // decides: it outranks -encoding, which BaseFileManager.getDecoder only falls back to.
        // Same constant as the flag, so the two spellings of the charset cannot drift apart.
        try (TaskProcessors own = processorPath.isEmpty() ? null : TaskProcessors.load(processorPath, options);
                ReusedJavacFileManager.Lease lease = ReusedJavacFileManager.acquire(
                        javac, encoding, diags, locations, pathEntriesNamed(options), releaseOf(options))) {
            StandardJavaFileManager fm = lease.manager();
            Files.createDirectories(classOut);
            fm.setLocationFromPaths(StandardLocation.CLASS_OUTPUT, List.of(classOut));
            // Every location this compile depends on is set on every compile, never left to whatever
            // the last one set: the manager is reused, so a module compiled without -s must clear the
            // previous module's generated-source directory instead of inheriting it and writing its
            // generated sources there. Clearing goes through setLocation, the only one of the two
            // that documents null as "reset to the default" — setLocationFromPaths throws on it.
            Path srcOut = sourceOutput(options);
            if (srcOut == null) {
                fm.setLocation(StandardLocation.SOURCE_OUTPUT, null);
            } else {
                Files.createDirectories(srcOut);
                fm.setLocationFromPaths(StandardLocation.SOURCE_OUTPUT, List.of(srcOut));
            }
            if (emptySourcePath) fm.setLocationFromPaths(StandardLocation.SOURCE_PATH, List.of());
            FileOps fileOps = FileOps.open();
            Iterable<? extends JavaFileObject> units = fileOps.wrapUnits(fm.getJavaFileObjectsFromPaths(srcPaths));
            // javac's own writer: what a plugin or javac itself prints rather than reports lands
            // here, and a compile that fails without a diagnostic is explained by it.
            StringWriter written = new StringWriter();
            // Processors get javac's own environment; what they write is recorded where the Filer
            // meets the file manager instead, see ProvenanceFileManager. With processing turned on
            // and no processor path, javac finds the processors on the classpath itself.
            List<Processor> processors = own == null ? List.of() : own.processors();
            if (!processors.isEmpty()) provenance.processorsRun();
            boolean processorsMayRun = !processors.isEmpty() || ZincWorkdir.processingAsked(Arrays.asList(options));
            JavaFileManager manager = named ? new ClassesOnlyPath(fileOps.wrap(fm)) : fileOps.wrap(fm);
            if (processorsMayRun) {
                manager = provenance.manager(
                        manager,
                        descriptorRoot(srcPaths),
                        path -> fm.getJavaFileObjects(path).iterator().next());
            }
            if (own != null && javacReadsPath) {
                manager = new SharedProcessorPath(manager, plugins != null ? plugins : own.loader());
            }
            JavacTask task = (JavacTask) javac.getTask(written, manager, diags, Arrays.asList(options), null, units);
            // With none to install it stays unset, which is not the same as an empty list: that turns
            // annotation processing off outright, while unset lets javac decide. A compile without a
            // -processorpath that asks for -proc:full is entitled to run a processor from its own
            // compile classpath.
            if (!processors.isEmpty()) {
                FilerOrigins origins = new FilerOrigins(task, provenance, processors);
                task.addTaskListener(origins);
                task.setProcessors(origins);
            }
            if (constants != null) constants.listen(task);
            References refs = References.ENABLED ? new References(task, References.namesFor(task, classOut)) : null;
            if (refs != null) task.addTaskListener(refs);
            boolean ok = call(task, processors);
            fileOps.write(classOut);
            if (ok && refs != null) writeReferences(refs, classOut);
            if (refs != null && !refs.unread().isEmpty()) System.err.println("jk: " + refs.unread());
            if (!ok) explainFailure(diags, written.toString());
            if (keyed != null) {
                diags.drainTo(keyed::report);
                return ok && !keyed.hasErrors();
            }
            DiagnosticsReporter bridge = new DiagnosticsReporter(reporter);
            diags.drainTo(bridge);
            return ok && !bridge.hasErrors();
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** Run {@code task}; what one of {@code processors} throws is said to be its ({@link ProcessorFailure}). */
    private static boolean call(JavacTask task, List<Processor> processors) {
        try {
            return task.call();
        } catch (RuntimeException e) {
            throw ProcessorFailure.of(e, processors);
        }
    }

    /**
     * The compile's reference index, beside its classes: {@code <module>/target/classes} is the class
     * output, so the module is two levels up. An index that cannot be written is logged and the
     * compile still passes; a reader checks each file's hash and passes over what is missing.
     */
    private static void writeReferences(References refs, Path classOut) {
        Path target = classOut.toAbsolutePath().normalize().getParent();
        Path module = target == null ? null : target.getParent();
        if (module == null) return;
        try {
            refs.write(classOut, module);
        } catch (IOException | RuntimeException failed) {
            System.err.println("jk: the reference index was not written: " + failed);
        }
    }

    /**
     * Whether javac compiles {@code sources} into a named module: one they declare, one a {@code
     * --patch-module} names, or one the output already holds the descriptor of.
     */
    private static boolean inNamedModule(List<Path> sources, Set<StandardLocation> declared, Path classOut) {
        return descriptorRoot(sources) != null
                || declared.contains(StandardLocation.PATCH_MODULE_PATH)
                || declared.contains(StandardLocation.MODULE_SOURCE_PATH)
                || Files.exists(classOut.resolve("module-info.class"));
    }

    /** The directory of the compile's {@code module-info.java}, its main source root; null without one. */
    private static @Nullable Path descriptorRoot(List<Path> sources) {
        for (Path source : sources) {
            Path name = source.getFileName();
            if (name != null && name.toString().equals(ZincJavaCompiler.MODULE_INFO)) {
                return source.toAbsolutePath().normalize().getParent();
            }
        }
        return null;
    }

    /** What a failed compile that reported no diagnostic and wrote no text has to say. */
    static final String SILENT_FAILURE = "javac failed with no output; check its plugins and annotation processors";

    /** The lead of the diagnostic made from javac's own output when it reported no error. */
    static final String TEXT_FAILURE = "javac reported failure without a diagnostic; it wrote:\n";

    /**
     * A compile javac judged failed gets a diagnostic saying why: the text javac wrote to its output
     * writer when no error was reported, as the error; when errors were reported, that text as a
     * note beside them, since a crashing plugin prints its report there.
     */
    static void explainFailure(CollectedDiagnostics diags, String written) {
        String text = written.strip();
        if (!diags.hasErrors()) {
            diags.report(
                    new TextDiagnostic(Diagnostic.Kind.ERROR, text.isEmpty() ? SILENT_FAILURE : TEXT_FAILURE + text));
        } else if (!text.isEmpty()) {
            diags.report(new TextDiagnostic(Diagnostic.Kind.NOTE, text));
        }
    }

    /**
     * The path locations this compile's options set on the file manager, other than the class
     * path and the two outputs, which every compile sets.
     */
    static Set<StandardLocation> declaredLocations(String[] options) {
        Set<StandardLocation> declared = EnumSet.noneOf(StandardLocation.class);
        for (String option : options) {
            int eq = option.indexOf('=');
            String flag = eq > 0 && option.startsWith("--") ? option.substring(0, eq) : option;
            switch (flag) {
                case "-sourcepath", "--source-path" -> declared.add(StandardLocation.SOURCE_PATH);
                case "--module-source-path" -> declared.add(StandardLocation.MODULE_SOURCE_PATH);
                case "-processorpath", "--processor-path" -> declared.add(StandardLocation.ANNOTATION_PROCESSOR_PATH);
                case "--processor-module-path" -> declared.add(StandardLocation.ANNOTATION_PROCESSOR_MODULE_PATH);
                case "--module-path", "-p" -> declared.add(StandardLocation.MODULE_PATH);
                case "--upgrade-module-path" -> declared.add(StandardLocation.UPGRADE_MODULE_PATH);
                case "--patch-module" -> declared.add(StandardLocation.PATCH_MODULE_PATH);
                case "--system" -> declared.add(StandardLocation.SYSTEM_MODULES);
                case "-h" -> declared.add(StandardLocation.NATIVE_HEADER_OUTPUT);
                default -> {}
            }
        }
        return declared;
    }

    /**
     * The entries the path options of {@code options} name, jars and directories alike: what a held
     * file manager may have opened, or found missing, during an earlier compile.
     */
    /**
     * The options that pick the target release ({@code --release}, {@code -source}, {@code -target}
     * in every spelling) with their values, in order: what decides the multi-release view of every
     * archive javac opens.
     */
    static String releaseOf(String[] options) {
        StringBuilder out = new StringBuilder();
        for (int i = 0; i < options.length; i++) {
            String opt = options[i];
            int eq = opt.indexOf('=');
            String name = eq < 0 ? opt : opt.substring(0, eq);
            if (!RELEASE_OPTIONS.contains(name)) continue;
            out.append(opt);
            if (eq < 0 && i + 1 < options.length) out.append('=').append(options[++i]);
            out.append(' ');
        }
        return out.toString();
    }

    private static final Set<String> RELEASE_OPTIONS =
            Set.of("--release", "-source", "--source", "-target", "--target");

    static List<Path> pathEntriesNamed(String[] options) {
        List<Path> out = new ArrayList<>();
        for (int i = 0; i < options.length; i++) {
            String opt = options[i];
            int eq = opt.indexOf('=');
            if (eq > 0 && opt.startsWith("--")) {
                String flag = opt.substring(0, eq);
                String val = opt.substring(eq + 1);
                switch (flag) {
                    case "--class-path",
                            "--source-path",
                            "--processor-path",
                            "--module-path",
                            "--upgrade-module-path",
                            "--processor-module-path" -> out.addAll(Classpaths.split(val));
                    case "--patch-module" -> {
                        int modEq = val.indexOf('=');
                        if (modEq > 0) out.addAll(Classpaths.split(val.substring(modEq + 1)));
                    }
                    default -> {}
                }
                continue;
            }
            if (i + 1 >= options.length) continue;
            switch (opt) {
                case "-classpath",
                        "-cp",
                        "--class-path",
                        "-sourcepath",
                        "--source-path",
                        "-processorpath",
                        "--processor-path",
                        "--module-path",
                        "-p",
                        "--upgrade-module-path",
                        "--processor-module-path" -> out.addAll(Classpaths.split(options[i + 1]));
                case "--patch-module" -> {
                    String val = options[i + 1];
                    int modEq = val.indexOf('=');
                    if (modEq > 0) out.addAll(Classpaths.split(val.substring(modEq + 1)));
                }
                default -> {}
            }
        }
        return out;
    }

    /**
     * The {@code -s} generated-source directory, or null when this compile did not ask for one. The
     * last {@code -s} wins, which is both what javac does with a repeated option and what the loop
     * this replaced did by setting the location once per match.
     */
    private static @Nullable Path sourceOutput(String[] options) {
        Path srcOut = null;
        for (int i = 0; i < options.length - 1; i++) {
            if ("-s".equals(options[i])) srcOut = Path.of(options[i + 1]);
        }
        return srcOut;
    }
}
