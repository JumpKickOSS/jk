// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathProcessors;
import cc.jumpkick.compile.GroovycRequest;
import cc.jumpkick.compile.GroovycSpec;
import cc.jumpkick.compile.KotlincInputs;
import cc.jumpkick.compile.KotlincRequest;
import cc.jumpkick.compile.KotlincSpec;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.task.JavaSourceApi;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * A Kotlin or Groovy compile ({@link Langs#OP_KOTLINC}, {@link Langs#OP_GROOVYC}) on the {@link
 * Langs#POOL} worker: the compiler's request built from the facts {@link Langs#ahead} planned,
 * Kotlin's incremental state kept in the action's state directory, the classes then copied to the
 * declared output.
 */
final class LangCompile {

    private LangCompile() {}

    static List<Path> pathsOf(Map<String, Object> spec, String key) {
        List<Path> out = new ArrayList<>();
        for (String s : J.strs(spec, key)) out.add(Path.of(s));
        return out;
    }

    /** The processor path javac runs on the member's Java: declared, else the classpath when it registers one, as the javac compile finds them. */
    private static List<Path> processors(PackWorkerMain.Exec x, Map<String, Object> spec, List<Path> classpath)
            throws IOException {
        List<Path> declared = x.inputs("processorpath");
        if (!declared.isEmpty() || !J.bool(spec, "discoverProcessors")) return declared;
        return ClasspathProcessors.discoveredPath(classpath);
    }

    private static List<KotlincRequest.Plugin> kotlinPluginsOf(Map<String, Object> spec) {
        List<KotlincRequest.Plugin> out = new ArrayList<>();
        for (Map<String, Object> p : J.maps(spec, "plugins")) {
            out.add(new KotlincRequest.Plugin(J.str(p, "id", ""), Path.of(J.str(p, "jar", "")), J.strs(p, "options")));
        }
        return out;
    }

    /** The declarations a Kotlin state was compiled against, in its incremental directory. */
    private static final String READS_FILE = "jk-reads";

    /** Each Java source kotlinc reads, with jk's digest of its declarations, one per line, sorted. */
    static String javaApi(KotlincRequest req) throws IOException {
        List<Path> javaSources = KotlincInputs.javaSources(req);
        if (javaSources.isEmpty()) return "";
        List<String> lines = new ArrayList<>();
        for (Map.Entry<Path, String> e : JavaSourceApi.digests(javaSources).entrySet()) {
            lines.add(e.getKey().toAbsolutePath() + "=" + e.getValue());
        }
        Collections.sort(lines);
        return String.join("\n", lines);
    }

    private static String readOrEmpty(Path file) throws IOException {
        return Files.isRegularFile(file) ? Files.readString(file, StandardCharsets.UTF_8) : "";
    }

    /** Where a Kotlin or Groovy compile keeps its classes between runs, in its state directory. */
    static final String STATE_CLASSES = "classes";

    /**
     * Runs a {@link Langs#OP_KOTLINC} or {@link Langs#OP_GROOVYC} execution: jk's compiler plugin over the
     * sources, its classes into the state directory (where Kotlin's incremental compile keeps them
     * beside its caches) and then the declared output. The request's facts are the action's key
     * material, which {@link Langs#ahead} wrote; this builds the compiler's request from them.
     */
    static PackWorkerMain.Outcome compile(PackWorkerMain.Exec x, Map<String, Object> spec, boolean kotlin)
            throws Exception {
        List<Path> sources = sources(x);
        Path out = x.output("classes");
        Path report = x.optionalOutput("diagnostics");
        Path state = x.stateDir();
        Path scratch = null;
        Path work;
        if (state != null) {
            ProcessorFiles.startOver(spec, state);
            work = state.resolve(STATE_CLASSES);
        } else {
            scratch = HostTemp.directory("lang");
            work = scratch.resolve(STATE_CLASSES);
        }
        Files.createDirectories(work);
        Request req = request(x, spec);
        if (!kotlin) ExtensionHelpers.report(x, spec, true);
        LangCompilers.Said said;
        boolean ok = false;
        try {
            if (sources.isEmpty()) {
                said = new LangCompilers.Said(0, "COMPILATION_SUCCESS", List.of(), 0, List.of());
                PathUtil.deleteRecursively(work);
                Files.createDirectories(work);
            } else if (kotlin) {
                said = kotlinc(x, spec, req, sources, state, work);
            } else {
                said = groovyc(x, spec, req, sources, state != null ? state : scratch, work);
            }
            ok = true;
        } finally {
            if (!ok && state != null) PathUtil.deleteRecursively(state); // unknown state: the next compile is full
        }
        if (report != null) {
            Files.createDirectories(report.getParent());
            Files.write(report, said.diagnostics(), StandardCharsets.UTF_8);
        }
        boolean success = said.exit() == 0 && "COMPILATION_SUCCESS".equals(said.status());
        x.event("label", J.obj("text", label(spec, kotlin, sources, said)));
        try {
            if (!success) return failed(x, kotlin, state, said);
            PathUtil.deleteRecursively(out);
            Files.createDirectories(out);
            PathUtil.copyTree(work, out);
        } finally {
            if (scratch != null) PathUtil.deleteRecursively(scratch);
        }
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0, ProcessorFiles.moved(spec, state));
    }

    /**
     * The member's sources of the language, then the Kotlin a KSP round or a plugin step ahead
     * wrote (compiled with them).
     */
    private static List<Path> sources(PackWorkerMain.Exec x) throws IOException {
        List<Path> sources = new ArrayList<>(x.inputs("source"));
        List<Path> trees = new ArrayList<>(x.inputs(Langs.ROLE_KSP_KOTLIN));
        trees.addAll(x.inputs(Langs.ROLE_GENERATED));
        for (Path dir : trees) {
            if (!Files.isDirectory(dir)) continue;
            List<Path> generated = new ArrayList<>();
            PathUtil.forEachRegularFile(dir, (f, attrs) -> {
                if (f.toString().endsWith(".kt")) generated.add(f);
            });
            generated.sort(null);
            sources.addAll(generated);
        }
        return sources;
    }

    /** What either compiler is handed from the spec and the inputs. */
    private record Request(
            List<Path> classpath, List<Path> closure, List<Path> javaRoots, List<String> args, int target) {}

    private static Request request(PackWorkerMain.Exec x, Map<String, Object> spec) {
        List<Path> classpath = PluginProvided.compileClasspath(x, spec);
        for (Path lib : pathsOf(spec, "library")) if (!classpath.contains(lib)) classpath.add(lib);
        classpath.removeIf(p -> !Files.exists(p));
        List<Path> javaRoots = new ArrayList<>(pathsOf(spec, "javaRoots"));
        // The Java a KSP round ahead wrote is read for its declarations.
        for (Path dir : x.inputs(Langs.ROLE_KSP_JAVA)) if (Files.isDirectory(dir)) javaRoots.add(dir);
        for (Path dir : x.inputs(Langs.ROLE_GENERATED)) if (Files.isDirectory(dir)) javaRoots.add(dir);
        return new Request(classpath, pathsOf(spec, "closure"), javaRoots, new ArrayList<>(J.strs(spec, "args")), (int)
                J.num(spec, "jvmTarget", 21));
    }

    /**
     * kotlinc through jk's Kotlin compiler plugin, incremental in {@code state}'s {@code ic-<config>}
     * directory, which starts over when the configuration moved, or a declaration it read whose uses
     * Kotlin's incremental compiler does not find ({@link KotlinReads}).
     */
    private static LangCompilers.Said kotlinc(
            PackWorkerMain.Exec x,
            Map<String, Object> spec,
            Request in,
            List<Path> sources,
            @Nullable Path state,
            Path work)
            throws Exception {
        List<String> args = in.args();
        List<Path> friends = x.inputs("friend");
        if (!friends.isEmpty()) {
            StringBuilder f = new StringBuilder();
            for (Path p : friends) f.append(f.isEmpty() ? "" : ",").append(p.toAbsolutePath());
            args.add("-Xfriend-paths=" + f);
        }
        if (!in.javaRoots().isEmpty()) {
            StringBuilder roots = new StringBuilder();
            for (Path p : in.javaRoots())
                roots.append(roots.isEmpty() ? "" : ",").append(p.toAbsolutePath());
            args.add("-Xjava-source-roots=" + roots);
        }
        Path ic = state == null ? null : incrementalDir(state, work, in, spec, args);
        KotlincRequest req = new KotlincRequest(
                sources,
                in.classpath(),
                work,
                in.target(),
                in.closure(),
                Path.of(J.str(spec, "javaHome", System.getProperty("java.home"))),
                ic,
                ic == null ? null : CacheTree.KOTLIN_CP_SNAPSHOTS.under(JkDirs.cache()),
                args,
                kotlinPluginsOf(spec),
                J.str(spec, "moduleName"),
                in.javaRoots(),
                List.of());
        // Kotlin's incremental compiler tracks its own sources, not a Java declaration it read from
        // source, and misses uses of a class of the class path: where one moved it would leave
        // classes linked against a signature that is gone, so the state starts over.
        String reads = ic == null ? "" : javaApi(req) + "\n\n" + KotlinReads.classpath(readByKotlin(in, friends));
        boolean kept = ic != null && Files.isDirectory(ic) && reads.equals(readOrEmpty(ic.resolve(READS_FILE)));
        if (ic != null && !kept) startOver(ic, work);
        Map<String, String> own = kept ? KotlinReads.own(work) : Map.of();
        LangCompilers.Said said = kotlinc(req, ic, reads);
        if (kept && said.exit() == 0 && KotlinReads.moved(own, KotlinReads.own(work))) {
            startOver(ic, work);
            said = kotlinc(req, ic, reads);
        }
        return said;
    }

    /** The class path and the friends', whose {@code internal} declarations are read too. */
    private static List<Path> readByKotlin(Request in, List<Path> friends) {
        List<Path> out = new ArrayList<>(in.classpath());
        for (Path friend : friends) if (!out.contains(friend) && Files.exists(friend)) out.add(friend);
        return out;
    }

    private static void startOver(Path ic, Path work) throws IOException {
        PathUtil.deleteRecursively(ic);
        PathUtil.deleteRecursively(work);
        Files.createDirectories(work);
    }

    /**
     * One run of kotlinc on {@code req}. What its state was compiled against is noted once it
     * succeeded, and not before: a state whose compile was cut off is no state.
     */
    private static LangCompilers.Said kotlinc(KotlincRequest req, @Nullable Path ic, String reads) throws Exception {
        if (ic != null) Files.deleteIfExists(ic.resolve(READS_FILE));
        LangCompilers.Said said;
        Path specFile = KotlincSpec.write(req);
        try {
            said = LangCompilers.compile(
                    "jk-kotlin-compiler",
                    "cc.jumpkick.kotlin.compiler.KotlinCompiler",
                    req.workerClasspath(),
                    specFile);
        } finally {
            Files.deleteIfExists(specFile);
        }
        if (ic != null && said.exit() == 0 && Files.isDirectory(ic)) {
            Files.writeString(ic.resolve(READS_FILE), reads, StandardCharsets.UTF_8);
        }
        return said;
    }

    /**
     * The incremental directory for this configuration in {@code state}: valid only for the
     * configuration and the compiler that wrote it (another Kotlin version cannot read it), so
     * another's directory goes, and with it the classes it compiled.
     */
    private static Path incrementalDir(Path state, Path work, Request in, Map<String, Object> spec, List<String> args)
            throws IOException {
        String config = Hashing.sha256Hex(
                        in.target() + "|" + jarNames(in.closure()) + "|" + J.str(spec, "moduleName", "") + "|"
                                + String.join(",", args) + "|" + J.str(spec, "javaHome", "") + "|"
                                + MiniJson.write(new ArrayList<Object>(J.maps(spec, "plugins"))))
                .substring(0, 12);
        Path ic = state.resolve("ic-" + config);
        for (Path d : PathUtil.childDirectories(state)) {
            String n = d.getFileName().toString();
            if (n.startsWith("ic-") && !d.equals(ic)) {
                PathUtil.deleteRecursively(d);
                PathUtil.deleteRecursively(work); // classes of another configuration
                Files.createDirectories(work);
            }
        }
        return ic;
    }

    /** The names of a compiler's jars, its version in them. */
    private static String jarNames(List<Path> closure) {
        return closure.stream().map(p -> p.getFileName().toString()).collect(Collectors.joining(","));
    }

    /** groovyc through jk's Groovy compiler plugin: a full joint compile into a clean tree (Groovy keeps no state). */
    private static LangCompilers.Said groovyc(
            PackWorkerMain.Exec x, Map<String, Object> spec, Request in, List<Path> sources, Path dir, Path work)
            throws Exception {
        PathUtil.deleteRecursively(work);
        Files.createDirectories(work);
        Path groovyWork = dir.resolve("joint");
        PathUtil.deleteRecursively(groovyWork);
        GroovycRequest req = new GroovycRequest(
                sources,
                in.javaRoots(),
                in.classpath(),
                processors(x, spec, in.classpath()),
                work,
                null,
                in.target(),
                in.closure(),
                groovyWork,
                in.args(),
                List.of());
        Path specFile = GroovycSpec.write(req);
        try {
            return LangCompilers.compile(
                    "jk-groovy-compiler", "cc.jumpkick.groovy.compiler.GroovyCompiler", in.closure(), specFile);
        } finally {
            Files.deleteIfExists(specFile);
        }
    }

    /** The compile's label: the compiler, its version, and how many files it compiled. */
    private static String label(Map<String, Object> spec, boolean kotlin, List<Path> sources, LangCompilers.Said said) {
        return (kotlin ? "kotlinc " : "groovyc ") + J.str(spec, "version", "")
                + ": "
                + (sources.isEmpty()
                        ? "no sources"
                        : (kotlin
                                        && !said.compiled().isEmpty()
                                        && said.compiled().size() < sources.size()
                                ? "compiled " + said.compiled().size() + " of " + sources.size()
                                        + " files (incremental)"
                                : "compiled " + sources.size() + (sources.size() == 1 ? " file" : " files")));
    }

    /** A failed compile: Kotlin's state goes (the next compile is full); a failure that said nothing says so. */
    private static PackWorkerMain.Outcome failed(
            PackWorkerMain.Exec x, boolean kotlin, @Nullable Path state, LangCompilers.Said said) {
        if (state != null && kotlin) PathUtil.deleteRecursively(state);
        if (said.errors() == 0) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "error",
                                    "message",
                                    (kotlin ? "kotlinc" : "groovyc") + " failed (" + said.status() + ", exit "
                                            + said.exit()
                                            + ") without a diagnostic; the worker's log has its output")));
        }
        return new PackWorkerMain.Outcome("failed", 1, List.of(), Math.max(said.errors(), 1));
    }
}
