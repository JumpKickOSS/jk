// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.extract;

import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.Descriptors;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.ModuleLayout;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * What the run compiled of the workspace's modules: each one's main facts, for the workspace lane
 * and for a rule whose owner lives in a module this lane's module does not depend on ({@code
 * vocabulary}: the ban list is the owner's constants, the scan is this module's text).
 *
 * <p>It holds what its maker was given and looks nowhere else: a classes tree another tool left in a
 * module is not what this run compiled. An index that cannot be read, or is not the one that was
 * made ({@link FactsIndexing#load}), fails the rule that asked.
 *
 * <p>Thirty module lanes asking at once must not each deserialise thirty indexes: an index is
 * read once per content and only its class <em>names</em> are kept, and the owner's facts are then
 * read from the one index that holds them and memoised by name. The whole memo is a few thousand
 * strings and a handful of classes, never an index.
 */
public final class WorkspaceFacts {

    /**
     * One module's main classes as this run compiled them.
     *
     * @param main their index
     * @param generated the directories of the sources the build generated for that compile
     */
    public record Compiled(FactsIndexing.Ensured main, List<Path> generated) {
        public Compiled {
            generated = List.copyOf(generated);
        }
    }

    /** A run that compiled nothing: every lookup is empty. */
    public static final WorkspaceFacts NONE = new WorkspaceFacts(Map.of());

    /** An index's class names, while its content holds. */
    private static final StampedMemo<Path, String, Set<String>> NAMES = StampedMemo.bounded(512);

    /** One class's facts in one index, while the index's content holds. */
    private static final StampedMemo<OwnerKey, String, Optional<ClassFacts>> OWNERS = StampedMemo.bounded(4_096);

    private record OwnerKey(Path index, String internalName) {}

    private final Map<Path, Compiled> byModule = new HashMap<>();

    /** The modules compiled, by directory; one without classes is not among them. */
    public WorkspaceFacts(Map<Path, Compiled> modules) {
        modules.forEach((dir, c) -> {
            if (c.main().tier() != FactsIndexing.Ensured.Tier.ABSENT) byModule.put(key(dir), c);
        });
    }

    /** What the lanes of the run derive alike from these facts, by what it is. */
    private final Map<Object, Object> derived = new ConcurrentHashMap<>();

    /**
     * {@code compute}'s value for {@code key}, computed once for the run: a map over every class of
     * the workspace must not be built again by each module's lane. {@code compute} derives nothing else
     * here.
     */
    @SuppressWarnings("unchecked")
    public <K, V> V derived(K key, Function<K, V> compute) {
        return (V) derived.computeIfAbsent(key, k -> compute.apply((K) k));
    }

    private static Path key(Path dir) {
        return dir.toAbsolutePath().normalize();
    }

    private FactsIndexing.@Nullable Ensured mainOf(Path module) {
        Compiled c = byModule.get(key(module));
        return c == null ? null : c.main();
    }

    /** {@code internalName}'s facts from the first of {@code modules} that compiled it, or empty. */
    public Optional<ClassFacts> lookup(List<Path> modules, String internalName) {
        for (Path m : modules) {
            FactsIndexing.Ensured main = mainOf(m);
            if (main == null || !names(main).contains(internalName)) continue;
            return OWNERS.get(
                    new OwnerKey(main.index(), internalName),
                    main.bodyDigest(),
                    () -> Optional.ofNullable(read(main).classes().get(internalName)));
        }
        return Optional.empty();
    }

    /** The index's class names; a copy, since a keySet view would keep the whole index reachable. */
    private static Set<String> names(FactsIndexing.Ensured main) {
        return NAMES.get(
                main.index(),
                main.bodyDigest(),
                () -> Set.copyOf(read(main).classes().keySet()));
    }

    private static FactsIndex read(FactsIndexing.Ensured main) {
        try {
            return FactsIndexing.load(main);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /**
     * The main classes of {@code modules} read together: the workspace lane's view. A module this run
     * did not compile contributes nothing; a class two modules both compile is kept once, under the
     * module read later — the split-package kind reads the per-module indexes.
     */
    public FactsIndex merged(List<Path> modules) {
        Map<String, ClassFacts> classes = new LinkedHashMap<>();
        for (Path m : modules) classes.putAll(module(m).classes());
        return new FactsIndex(classes, Map.of(), "");
    }

    /** One module's main classes; empty when this run compiled none of it. */
    public FactsIndex module(Path module) {
        FactsIndexing.Ensured main = mainOf(module);
        return main == null ? FactsIndex.EMPTY : read(main);
    }

    /** Every class's module directory, from the index names alone; the first module that compiles a class owns it. */
    public Map<String, Path> classModuleDirs(List<Path> modules) {
        Map<String, Path> out = new HashMap<>();
        for (Path m : modules) {
            FactsIndexing.Ensured main = mainOf(m);
            if (main == null) continue;
            for (String c : names(main)) out.putIfAbsent(c, m);
        }
        return out;
    }

    /**
     * Every package's module directories, from the index names: a module that compiles a class of the
     * package, even one another module compiles too, is among them.
     */
    public Map<String, Set<Path>> packageModuleDirs(List<Path> modules) {
        Map<String, Set<Path>> out = new TreeMap<>();
        for (Path m : modules) {
            FactsIndexing.Ensured main = mainOf(m);
            if (main == null) continue;
            for (String c : names(main)) {
                out.computeIfAbsent(Descriptors.packageOf(c), k -> new LinkedHashSet<>())
                        .add(m);
            }
        }
        return out;
    }

    /** Where the build put the sources it generated for {@code module}'s main compile. */
    public List<Path> generatedRoots(Path module) {
        Compiled c = byModule.get(key(module));
        return c == null ? List.of() : c.generated();
    }

    /** The packages the main sources of {@code modules} declare that this run compiled nothing of. */
    public Set<String> unseenPackages(List<Path> modules) {
        Set<String> out = new TreeSet<>();
        for (Path module : modules) if (mainOf(module) == null) sourcePackages(module, out);
        return out;
    }

    /** Adds to {@code out} every package with at least one file in a main source root of {@code module}. */
    private static void sourcePackages(Path module, Set<String> out) {
        for (Path root : SourceRoots.mainRoots(module, ModuleLayout.isCompact(module))) {
            if (!Files.isDirectory(root)) continue;
            try {
                PathUtil.forEachReadableFile(root, (file, attrs) -> {
                    Path dir = root.relativize(file).getParent();
                    if (dir != null)
                        out.add(dir.toString().replace(dir.getFileSystem().getSeparator(), "."));
                });
            } catch (IOException unreadable) {
                // A tree the lane cannot list declares nothing it could defend an allow with.
            }
        }
    }
}
