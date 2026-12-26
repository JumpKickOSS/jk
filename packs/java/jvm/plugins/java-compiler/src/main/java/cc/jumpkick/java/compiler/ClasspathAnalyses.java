// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import org.jspecify.annotations.Nullable;
import sbt.internal.inc.APIs;
import sbt.internal.inc.Analysis;
import sbt.internal.inc.Locate;
import sbt.internal.inc.PlainVirtualFileConverter;
import sbt.internal.inc.Stamps;
import scala.Option;
import xsbti.VirtualFileRef;
import xsbti.api.AnalyzedClass;
import xsbti.compile.DefinesClass;
import xsbti.compile.analysis.ReadStamps;

/**
 * The Zinc analyses of compile-classpath entries other jk compiles produced, keyed by the entry: a
 * sibling's jar or classes dir, or this module's own main classes under a test compile. Zinc's
 * per-entry lookup answers from here. That turns a dependency on such an entry from a
 * <em>library</em> dependency — one stamp for the whole jar, so any rewrite of it invalidates every
 * class that touched the jar — into an <em>external</em> dependency whose API Zinc compares one
 * producer class at a time: a consumer class that never referenced the changed class stays
 * compiled.
 *
 * <p>An analysis is trusted only while it describes the classes on disk: every product it records
 * must carry the stamp the file has now. A producer whose classes the action cache restored keeps
 * the analysis of some earlier compile, and comparing APIs against that would let a consumer skip
 * a recompile it needs. A missing, unreadable or stale analysis is "no analysis" — the consumer
 * then treats the entry as it treats every Maven jar — and is never deleted here: it is the
 * producer's file, and the producer's own compile is what repairs it.
 *
 * <p>Entries are read on first use and once per instance: an instance lives for one compile or
 * forecast, and Zinc asks for the whole classpath's analyses in one pass. The decode itself comes
 * from the worker's {@link ProducerAnalysisCache}, shared by every compile; the check against the
 * classes on disk is this instance's own.
 */
final class ClasspathAnalyses {

    /** The compile classpath: of two entries that define one class, the first is compiled against. */
    private final List<Path> classpath;

    private final Map<Path, Path> files;
    private final Map<Path, Path> roots;
    private final ReadStamps current;
    private final ProducerAnalysisCache cache;
    private final Map<Path, Optional<Analysis>> loaded = new HashMap<>();
    private @Nullable Map<Path, Analysis> all;
    private final Map<Path, DefinesClass> definers = new HashMap<>();

    private ClasspathAnalyses(
            List<Path> classpath,
            Map<Path, Path> files,
            Map<Path, Path> roots,
            ReadStamps current,
            ProducerAnalysisCache cache) {
        this.classpath = classpath;
        this.files = files;
        this.roots = roots;
        this.current = current;
        this.cache = cache;
    }

    /**
     * @param files each classpath entry with its producer's analysis file
     * @param current the stamper the compile itself uses, so a product is judged by the same
     *     (mtime-cached) hash the compile would read for it
     * @param cache the worker's decoded analyses, which this instance reads through
     */
    static ClasspathAnalyses of(Map<Path, Path> files, ReadStamps current, ProducerAnalysisCache cache) {
        return of(List.copyOf(files.keySet()), files, Map.of(), current, cache);
    }

    /**
     * {@code job}'s, where an entry in its {@code producerRoots} is a copy of its producer's class
     * output: its analysis recorded its products under the root, and each is checked at the same
     * relative path in the entry. The analysis is then trusted only when it describes the copy the
     * consumer is given, wherever the producer compiled.
     */
    static ClasspathAnalyses of(JavaCompileJob job, ReadStamps current, ProducerAnalysisCache cache) {
        return of(job.classpath(), job.classpathAnalyses(), job.producerRoots(), current, cache);
    }

    private static ClasspathAnalyses of(
            List<Path> classpath,
            Map<Path, Path> files,
            Map<Path, Path> roots,
            ReadStamps current,
            ProducerAnalysisCache cache) {
        Map<Path, Path> normalized = new LinkedHashMap<>();
        for (Map.Entry<Path, Path> e : files.entrySet()) {
            normalized.put(e.getKey().toAbsolutePath().normalize(), e.getValue());
        }
        Map<Path, Path> rooted = new HashMap<>();
        for (Map.Entry<Path, Path> e : roots.entrySet()) {
            rooted.put(
                    e.getKey().toAbsolutePath().normalize(),
                    e.getValue().toAbsolutePath().normalize());
        }
        List<Path> entries = new ArrayList<>(classpath.size());
        for (Path entry : classpath) entries.add(entry.toAbsolutePath().normalize());
        return new ClasspathAnalyses(entries, normalized, rooted, current, cache);
    }

    boolean isEmpty() {
        return files.isEmpty();
    }

    /** The producer's analysis for {@code entry}, when it has one that describes the entry's classes now. */
    Optional<Analysis> analysis(Path entry) {
        Path key = entry.toAbsolutePath().normalize();
        Path file = files.get(key);
        if (file == null) return Optional.empty();
        return loaded.computeIfAbsent(key, k -> read(file, cache, current, k, roots.get(k)));
    }

    /**
     * The producer's view of the class named {@code binaryClassName}, from the analysis of the entry
     * the compile reads it from: the first on the classpath that defines it. Empty when that entry
     * has no trusted analysis, or no entry's knows the class — Zinc then treats the class as a
     * library class and compares stamps. Another entry's answer would record a class the compile
     * never read, and miss the edits of the one it did.
     */
    Option<AnalyzedClass> analyzedClass(String binaryClassName) {
        for (Map.Entry<Path, Analysis> producer : all().entrySet()) {
            Analysis analysis = producer.getValue();
            var classNames = analysis.relations()
                    .productClassName()
                    .reverse(binaryClassName)
                    .iterator();
            while (classNames.hasNext()) {
                Option<AnalyzedClass> api = analysis.apis().internal().get(classNames.next());
                if (api.isDefined()) return shadowed(binaryClassName, producer.getKey()) ? Option.empty() : api;
            }
        }
        return Option.empty();
    }

    /** Whether an entry with no trusted analysis, ahead of {@code entry} on the classpath, defines the class. */
    private boolean shadowed(String binaryClassName, Path entry) {
        for (Path ahead : classpath) {
            if (ahead.equals(entry)) return false;
            if (!all().containsKey(ahead)
                    && definers.computeIfAbsent(ahead, ClasspathAnalyses::definer)
                            .apply(binaryClassName)) return true;
        }
        return false;
    }

    private static DefinesClass definer(Path entry) {
        try {
            return Locate.definesClass(PlainVirtualFileConverter.converter().toVirtualFile(entry));
        } catch (RuntimeException unreadable) {
            return name -> false;
        }
    }

    private static boolean definedOnlyByJava(Analysis analysis, String className) {
        var sources = analysis.relations().definesClass(className).iterator();
        if (!sources.hasNext()) return false;
        while (sources.hasNext()) {
            if (!sources.next().id().endsWith(".java")) return false;
        }
        return true;
    }

    /**
     * Whether the producer's current view of {@code binaryClassName} still has the hashes {@code
     * recorded} — the comparison Zinc makes to decide an external class changed, over the same
     * answer {@link #analyzedClass} gives Zinc. A class no producer analysis knows any more compares
     * as changed, as it does inside Zinc.
     */
    boolean sameApi(String binaryClassName, AnalyzedClass recorded) {
        Option<AnalyzedClass> now = analyzedClass(binaryClassName);
        if (now.isEmpty()) return false;
        AnalyzedClass c = now.get();
        return c.apiHash() == recorded.apiHash()
                && c.extraHash() == recorded.extraHash()
                && c.bytecodeHash() == recorded.bytecodeHash();
    }

    /** The trusted analyses, in the classpath's order. */
    private Map<Path, Analysis> all() {
        Map<Path, Analysis> got = all;
        if (got == null) {
            got = new LinkedHashMap<>();
            for (Path entry : classpath) {
                Optional<Analysis> analysis = analysis(entry);
                if (analysis.isPresent()) got.put(entry, analysis.get());
            }
            all = got;
        }
        return got;
    }

    /**
     * One producer analysis, decoded or taken from the worker's cache, and trusted only when it
     * describes the classes on disk now: the cache keys the file's bytes, not the classes.
     */
    private static Optional<Analysis> read(
            Path file, ProducerAnalysisCache cache, ReadStamps current, Path entry, @Nullable Path root) {
        return cache.load(file).filter(analysis -> describesDisk(analysis, current, entry, root));
    }

    /**
     * {@code analysis} with the bytecode hashes of every class defined only by Java sources cleared.
     * Java has no inline bodies, so a Java class's API and extra hashes are the whole of what a
     * consumer depends on, and a body-only edit to it must not invalidate the consumer. Zinc both
     * records an external class and compares it later from this analysis, and the forecast reads it
     * too, so every side carries the same cleared hashes.
     */
    static Analysis apiOnlyForJava(Analysis analysis) {
        APIs apis = analysis.apis();
        var internal = apis.internal().iterator();
        while (internal.hasNext()) {
            var entry = internal.next();
            if (!definedOnlyByJava(analysis, entry._1())) continue;
            AnalyzedClass c = entry._2();
            apis = apis.markInternalAPI(entry._1(), c.withBytecodeHash(0L).withTransitiveBytecodeHash(0L));
        }
        return (Analysis)
                analysis.copy(analysis.stamps(), apis, analysis.relations(), analysis.infos(), analysis.compilations());
    }

    /**
     * True when every product the analysis recorded still has the stamp it recorded. An analysis
     * that recorded no products describes nothing a consumer could depend on.
     */
    private static boolean describesDisk(Analysis analysis, ReadStamps current, Path entry, @Nullable Path root) {
        Stamps recorded = analysis.stamps();
        var products = recorded.allProducts().iterator();
        if (!products.hasNext()) return false;
        while (products.hasNext()) {
            VirtualFileRef product = products.next();
            VirtualFileRef onDisk = product;
            if (root != null) {
                // A copy of the producer's output: the product's file at its place in the copy.
                Path at = PlainVirtualFileConverter.converter()
                        .toPath(product)
                        .toAbsolutePath()
                        .normalize();
                if (!at.startsWith(root)) return false;
                onDisk = PlainVirtualFileConverter.converter().toVirtualFile(entry.resolve(root.relativize(at)));
            }
            if (ZincSetup.stampChanged(recorded.product(product), current.product(onDisk))) return false;
        }
        return true;
    }
}
