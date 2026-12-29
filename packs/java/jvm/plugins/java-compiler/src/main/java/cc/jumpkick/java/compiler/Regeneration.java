// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.java.compiler.GeneratedProvenance.Canon;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Deque;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;
import sbt.internal.inc.Analysis;
import scala.jdk.javaapi.CollectionConverters;
import xsbti.FileConverter;
import xsbti.VirtualFileRef;

/**
 * Which sources an incremental compile must take beside those Zinc finds, for what annotation
 * processors generate to be what a whole compile would generate. Zinc knows no generated source, and
 * no more than the class files say of who depends on what; a processor reads the model of a type
 * from anywhere its origin leads to: a mapper's {@code Order} has an {@code Item}, and a field added
 * to that belongs in the mapper's code.
 *
 * <p>What a source's declarations lead to is found through the simple names they spell ({@link
 * Declared}), and so on through the declarations of each of those, with the names in what was
 * generated from it. When a declaration changes, comes or goes, every origin that leads to it is
 * compiled again, with all that it leads to, since a class file says less than a source (the names of
 * parameters, doc comments, annotations kept in source); and with the sources that use what was
 * generated from it, which Zinc would find out one compile late. When the class path changed,
 * that is every origin. An edit within a method's body changes no declaration.
 *
 * <p>What Zinc compiles for its own reasons may hold an origin without what it leads to. That is right
 * when it generates the classes it had, and the check after each javac run ({@link #finished}) says
 * so; when it does not, and when files come from sources nobody can name, the compile is run whole
 * ({@link NotEnough}). So a processor that says a file came from one source, and reads others by a
 * name it makes up, is all that can go unseen; Gradle asks the same of an isolating one.
 */
final class Regeneration {

    /** The compile cannot go on with the sources it was given: more of them, or all, are needed. */
    static final class NotEnough extends RuntimeException {
        /** Why every source is needed; empty when {@link #more} will do. */
        final String whole;

        final transient Set<Path> more;

        private NotEnough(String whole, Set<Path> more) {
            super(whole, null, false, false);
            this.whole = whole;
            this.more = more;
        }

        static NotEnough whole(String why) {
            return new NotEnough(why, Set.of());
        }

        static NotEnough without(Set<Path> more) {
            return new NotEnough("", more);
        }
    }

    /** What a compile made whole for this reason says. */
    static final String WHOLE = "annotation processors need every source";

    private static final String PACKAGE_INFO = "package-info.java";

    private final Canon canon;
    private final @Nullable Path srcRoot;
    private final Path classRoot;
    private final Path workdir;
    private final List<String> javacOptions;
    private final JavaCompileJob job;
    private @Nullable String classpath;
    private final ApProvenance provenance;

    /** Every source of the module, by its canonical path as the job spells it. */
    private final Map<Path, Path> present = new HashMap<>();

    /** What each present source declares now; null when no processor had generated anything. */
    private @Nullable Map<Path, Declared> declared;

    /** Whether {@link #declared} or the class path is not what the kept index holds. */
    private boolean moved;

    /** Last compile's generated files, by origin. */
    private final Map<Path, Set<Path>> generated = new HashMap<>();

    /** Last compile's origins of each generated file. */
    private Map<Path, Set<Path>> ledger = Map.of();

    /** The present sources that declare a type, or that a type was generated from, by its simple name. */
    private final Map<String, Set<Path>> declaring = new HashMap<>();

    /** The words of what was generated from each origin. */
    private final Map<Path, Set<String>> spelled = new HashMap<>();

    /** {@link #leads} of the sources as they are, as far as asked. */
    private final Map<Path, Set<Path>> leading = new HashMap<>();

    /** The origins whose generated files may have to change. */
    private final Set<Path> affected = new HashSet<>();

    private final Set<Path> forced = new LinkedHashSet<>();

    /**
     * What a whole compile would write from an origin, as far as it is shown: the digests of the files
     * the last compile left, when nothing it leads to moved, or those of a javac run that had all of it.
     */
    private final Map<Path, Map<Path, String>> right = new HashMap<>();

    private Regeneration(JavaCompileJob job, Path workdir, ApProvenance provenance) throws IOException {
        Path sourceOutput = job.sourceOutput();
        Path classOutput = job.classOutput();
        this.canon = new Canon(sourceOutput == null ? List.of(classOutput) : List.of(sourceOutput, classOutput));
        this.srcRoot = sourceOutput == null ? null : canon.canonical(sourceOutput);
        this.classRoot = canon.canonical(classOutput);
        this.workdir = workdir;
        this.javacOptions = job.extraOptions();
        this.provenance = provenance;
        for (Path source : job.sources()) present.put(canon.canonical(source), source);
        this.job = job;
    }

    /** Of a compile of every source, which has nothing to hold an edit against. */
    static Regeneration whole(JavaCompileJob job, Path workdir, ApProvenance provenance) throws IOException {
        return new Regeneration(job, workdir, provenance);
    }

    /** The digest of the class path the processors read types from, once it is asked for. */
    private String classpath() throws IOException {
        if (classpath == null) classpath = ZincWorkdir.classpathDigest(job.classpath(), null);
        return classpath;
    }

    /**
     * Over the outputs of the last compile and {@code analysis}, which is what it left; null when what
     * was generated cannot be held against the sources, and the compile must be whole.
     */
    static @Nullable Regeneration over(
            JavaCompileJob job, Path workdir, Analysis analysis, ApProvenance provenance, FileConverter converter)
            throws IOException {
        Regeneration r = new Regeneration(job, workdir, provenance);
        r.ledger = GeneratedProvenance.of(job.classOutput()).read(r.canon);
        if (r.ledger.isEmpty()) return r;
        DeclaredIndex index = DeclaredIndex.read(workdir);
        if (index == null) return null;
        r.ledger.forEach((file, origins) -> {
            for (Path o : origins)
                r.generated.computeIfAbsent(o, k -> new HashSet<>()).add(file);
        });
        return r.hold(index, analysis, converter) ? r : null;
    }

    /** Finds what the edits since {@code index} ask for; false when that is every source. */
    private boolean hold(DeclaredIndex index, Analysis analysis, FileConverter converter) throws IOException {
        Map<Path, Declared> before = index.sources();
        List<Path> edited = new ArrayList<>();
        for (Path source : present.keySet()) {
            Declared was = before.get(source);
            if (was == null || !was.content().equals(ContentHashes.of(source))) edited.add(source);
        }
        Map<Path, Declared> now = new HashMap<>(before);
        now.keySet().retainAll(present.keySet());
        now.putAll(Declared.read(edited, javacOptions));
        declared = now;
        boolean otherClasspath = !index.classpath().equals(classpath());
        Set<Path> redeclared = new HashSet<>(before.keySet());
        redeclared.removeAll(present.keySet());
        moved = otherClasspath || !edited.isEmpty() || !redeclared.isEmpty();
        for (Path source : edited) {
            Declared was = before.get(source);
            Declared is = Objects.requireNonNull(now.get(source));
            if (was == null || !was.declarations().equals(is.declarations())) redeclared.add(source);
        }
        for (Path source : redeclared) {
            if (ZincJavaCompiler.isDescriptorSource(source)) return false;
        }
        for (Map.Entry<Path, Declared> e : now.entrySet()) declares(e.getKey(), e.getValue());
        for (Map.Entry<Path, Set<Path>> e : generated.entrySet()) {
            for (Path file : e.getValue()) {
                String type = typeOf(file);
                if (type != null)
                    declaring.computeIfAbsent(type, k -> new HashSet<>()).add(e.getKey());
            }
        }
        if (redeclared.isEmpty() && !otherClasspath) return true;
        for (Map.Entry<Path, Set<Path>> e : generated.entrySet()) spell(e.getKey(), e.getValue());

        if (otherClasspath) affected.addAll(generated.keySet());
        else affected.addAll(leadingTo(redeclared, before, now));
        Set<String> onOrigins = new HashSet<>();
        for (Path origin : generated.keySet()) {
            Declared d = before.get(origin);
            if (d != null) onOrigins.addAll(d.annotations());
        }
        Set<Path> start = new HashSet<>(affected);
        for (Path source : redeclared) {
            // One that is annotated as an origin is will likely be one.
            Declared d = now.get(source);
            if (d != null && d.annotations().stream().anyMatch(onOrigins::contains)) start.add(source);
        }
        start.addAll(users(analysis, converter));
        for (Path source : start) {
            if (generated.containsKey(source) || redeclared.contains(source)) forced.addAll(ledTo(source));
            else if (present.containsKey(source)) forced.add(source);
        }
        return true;
    }

    private void declares(Path source, Declared d) {
        for (String type : d.types())
            declaring.computeIfAbsent(type, k -> new HashSet<>()).add(source);
    }

    /** The simple name of the type {@code generated} holds or declares; null for a resource. */
    private static @Nullable String typeOf(Path generated) {
        String name = generated.getFileName().toString();
        int dot = name.lastIndexOf('.');
        String ext = dot < 0 ? "" : name.substring(dot);
        return ext.equals(".java") || ext.equals(".class") ? name.substring(0, dot) : null;
    }

    private void spell(Path origin, Collection<Path> files) throws IOException {
        leading.remove(origin);
        Set<String> words = spelled.computeIfAbsent(origin, k -> new HashSet<>());
        for (Path file : files) {
            if (Files.exists(file)) words.addAll(Declared.words(text(file)));
        }
    }

    private static String text(Path file) throws IOException {
        return new String(Files.readAllBytes(file), StandardCharsets.UTF_8);
    }

    /** The origins whose declarations lead to one of {@code redeclared}, as they were or as they are. */
    private Set<Path> leadingTo(Set<Path> redeclared, Map<Path, Declared> before, Map<Path, Declared> now) {
        Map<String, Set<Path>> either = new HashMap<>();
        declaring.forEach((type, sources) -> either.put(type, new HashSet<>(sources)));
        for (Path source : redeclared) {
            Declared was = before.get(source);
            if (was == null) continue;
            for (String type : was.types())
                either.computeIfAbsent(type, k -> new HashSet<>()).add(source);
        }
        Map<Path, Set<Path>> back = new HashMap<>();
        now.forEach((source, d) -> {
            Set<Path> to = leads(source, d, either);
            Path described = source.resolveSibling(PACKAGE_INFO);
            if (redeclared.contains(described)) to.add(described);
            Declared was = redeclared.contains(source) ? before.get(source) : null;
            if (was != null) to.addAll(leads(source, was, either));
            for (Path t : to) back.computeIfAbsent(t, k -> new HashSet<>()).add(source);
        });
        Set<Path> seen = new HashSet<>(redeclared);
        Deque<Path> todo = new ArrayDeque<>(redeclared);
        while (!todo.isEmpty()) {
            for (Path from : back.getOrDefault(todo.remove(), Set.of())) {
                if (seen.add(from)) todo.add(from);
            }
        }
        seen.retainAll(generated.keySet());
        return seen;
    }

    private Set<Path> leadsNow(Path source) {
        Map<Path, Declared> now = Objects.requireNonNull(declared);
        return leading.computeIfAbsent(source, s -> leads(s, Objects.requireNonNull(now.get(s)), declaring));
    }

    /** The sources that declare what {@code d}, or what was generated from {@code source}, names. */
    private Set<Path> leads(Path source, Declared d, Map<String, Set<Path>> declaring) {
        Set<Path> to = new HashSet<>();
        for (String name : d.names()) to.addAll(declaring.getOrDefault(name, Set.of()));
        for (String word : spelled.getOrDefault(source, Set.of())) {
            to.addAll(declaring.getOrDefault(word, Set.of()));
        }
        Path described = source.resolveSibling(PACKAGE_INFO);
        if (present.containsKey(described)) to.add(described);
        return to;
    }

    /** {@code source} and every present source its declarations lead to, near or far. */
    private Set<Path> ledTo(Path source) {
        Map<Path, Declared> now = Objects.requireNonNull(declared);
        Set<Path> seen = new HashSet<>();
        Deque<Path> todo = new ArrayDeque<>();
        if (now.containsKey(source)) {
            seen.add(source);
            todo.add(source);
        }
        while (!todo.isEmpty()) {
            Path at = todo.remove();
            for (Path to : leadsNow(at)) {
                if (now.containsKey(to) && seen.add(to)) todo.add(to);
            }
        }
        return seen;
    }

    /**
     * The sources that use what was generated from the {@link #affected} origins: those whose classes
     * the analysis has using a generated class, and those that spell the name of a generated type,
     * since a constant javac copied leaves no trace in a class file.
     */
    private Set<Path> users(Analysis analysis, FileConverter converter) throws IOException {
        Set<Path> classes = new HashSet<>();
        Set<String> types = new HashSet<>();
        for (Path origin : affected) {
            for (Path file : generated.getOrDefault(origin, Set.of())) {
                String type = typeOf(file);
                if (type == null) continue;
                types.add(type);
                classes.addAll(GeneratedProvenance.outputs(file, srcRoot, classRoot));
            }
        }
        Set<Path> users = new HashSet<>();
        if (types.isEmpty()) return users;
        for (VirtualFileRef library :
                CollectionConverters.asJava(analysis.relations().allLibraryDeps())) {
            Path file = ZincJavaCompiler.pathOf(library, converter);
            if (file == null || !file.toString().endsWith(".class") || !classes.contains(canon.canonical(file)))
                continue;
            for (VirtualFileRef user :
                    CollectionConverters.asJava(analysis.relations().usesLibrary(library))) {
                Path source = ZincJavaCompiler.pathOf(user, converter);
                if (source != null) users.add(canon.canonical(source));
            }
        }
        for (Path source : present.keySet()) {
            if (users.contains(source)) continue;
            String text = text(source);
            if (types.stream().anyMatch(text::contains)) users.add(source);
        }
        users.retainAll(present.keySet());
        return users;
    }

    /** The sources to compile beside those Zinc finds, as the job spells them. */
    Set<Path> forced() {
        Set<Path> out = new LinkedHashSet<>();
        for (Path source : forced) out.add(present.get(source));
        return out;
    }

    // ---- while it compiles -----------------------------------------------------------------------

    /** javac is about to compile {@code sources}, and what was generated from them is still there. */
    void starting(Collection<Path> sources) {
        provenance.beginRun();
        if (generated.isEmpty()) return;
        try {
            for (Path source : canon.all(sources)) {
                Set<Path> files = generated.get(source);
                if (files == null || affected.contains(source) || right.containsKey(source)) continue;
                right.put(source, digests(files));
            }
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /**
     * javac compiled {@code sources}, or failed to with what {@code reporter} holds. Throws {@link
     * NotEnough} when what it generated may not be what a whole compile generates.
     */
    void finished(Collection<Path> sources, boolean passed, CollectingReporter reporter) {
        try {
            check(canon.all(sources), passed, reporter);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private void check(Set<Path> compiled, boolean passed, CollectingReporter reporter) throws IOException {
        if (compiled.containsAll(present.keySet())) return;
        Map<Path, Set<Path>> wrote = new HashMap<>();
        provenance.ofRun().forEach((file, origins) -> wrote.put(canon.canonical(file), canon.all(origins)));
        if (wrote.isEmpty() && generated.isEmpty()) return;
        if (declared == null) throw NotEnough.whole(WHOLE); // the first files its processors generate
        Map<Path, Set<Path>> by = new HashMap<>();
        for (Map.Entry<Path, Set<Path>> e : wrote.entrySet()) {
            // Of several sources, or none named, or of another than it was: some may not be here.
            if (e.getValue().size() != 1) throw NotEnough.whole(WHOLE);
            Path origin = e.getValue().iterator().next();
            for (Path was : ledger.getOrDefault(e.getKey(), Set.of())) {
                if (!was.equals(origin) && present.containsKey(was) && !compiled.contains(was))
                    throw NotEnough.whole(WHOLE);
            }
            by.computeIfAbsent(origin, k -> new HashSet<>()).add(e.getKey());
        }
        for (Map.Entry<Path, Set<Path>> e : by.entrySet()) spell(e.getKey(), e.getValue());
        Set<String> doubtful = new HashSet<>();
        for (Path source : compiled) {
            Set<Path> files = by.getOrDefault(source, Set.of());
            if (files.isEmpty() && !generated.containsKey(source)) continue;
            if (passed) {
                Map<Path, String> digests = digests(files);
                if (digests.equals(right.get(source))) continue;
                if (!compiled.containsAll(ledTo(source))) throw NotEnough.whole(WHOLE);
                right.put(source, digests);
            } else if (!compiled.containsAll(ledTo(source))) {
                for (Path file : files) doubtful.add(String.valueOf(typeOf(file)));
                for (Path file : generated.getOrDefault(source, Set.of())) doubtful.add(String.valueOf(typeOf(file)));
            }
        }
        if (!doubtful.isEmpty() && concerns(reporter, doubtful)) throw NotEnough.whole(WHOLE);
    }

    /** Whether an error of {@code reporter} may come of {@code types}, generated from less than all they are of. */
    private boolean concerns(CollectingReporter reporter, Set<String> types) throws IOException {
        for (ZincJavaCompiler.Diag d : reporter.diagnostics()) {
            if (!d.kind().equals("ERROR")) continue;
            if (d.file() == null || d.key().isEmpty() || d.key().contains("proc.messager")) return true;
            Path file = Path.of(d.file());
            if (!present.containsKey(canon.canonical(file))) return true; // a generated one
            String text = text(file);
            if (types.stream().anyMatch(text::contains)) return true;
        }
        return false;
    }

    /** The digest of each class and resource {@code files} are there as; a source stands in its classes. */
    private Map<Path, String> digests(Collection<Path> files) throws IOException {
        Map<Path, String> out = new TreeMap<>();
        for (Path file : files) {
            for (Path output : GeneratedProvenance.outputs(file, srcRoot, classRoot)) {
                if (srcRoot != null
                        && output.startsWith(srcRoot)
                        && output.toString().endsWith(".java")) continue;
                if (Files.exists(output)) out.put(output, Hashing.sha256Hex(Files.readAllBytes(output)));
            }
        }
        return out;
    }

    // ---- when it passed --------------------------------------------------------------------------

    /** Keeps what the sources declare for the next compile, when their processors generate anything. */
    void passed() throws IOException {
        if (GeneratedProvenance.of(job.classOutput()).read(canon).isEmpty()) {
            DeclaredIndex.delete(workdir);
        } else if (declared == null) {
            new DeclaredIndex(classpath(), Declared.read(present.keySet(), javacOptions)).write(workdir);
        } else if (moved) {
            new DeclaredIndex(classpath(), declared).write(workdir);
        }
    }
}
