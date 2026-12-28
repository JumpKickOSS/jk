// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.resolver.pubgrub.Diagnostics;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Where the version of a root came from that the manifest does not hold: the launcher and engines jk
 * adds to a test graph, the JUnit of main raised to the tests' ({@link JupiterLine#raised}), and a
 * declared test pin held at main's version. A conflict that names such a version says whose it is,
 * or the reader looks for a line nobody wrote.
 */
final class RootOrigins {

    /** The package keys the manifest declares. */
    private final Set<String> declared;

    private final Map<String, Diagnostics.Origin> origins = new LinkedHashMap<>();

    RootOrigins(Set<String> declared) {
        this.declared = Set.copyOf(declared);
    }

    Map<String, Diagnostics.Origin> all() {
        return origins;
    }

    /** Forget them all: the next graph has roots of its own. */
    void clear() {
        origins.clear();
    }

    /** Whether the manifest declares {@code root}, at whatever version. */
    boolean declares(Dependency root) {
        return declared.contains(root.packageKey());
    }

    /** {@code roots} raise what {@code main} holds to the Jupiter the tests declare. */
    void raised(List<Dependency> roots, Resolution main) {
        for (Dependency root : roots) {
            Resolution.ResolvedModule held = main.modules().get(root.packageKey());
            if (held == null) continue;
            origins.put(
                    root.packageKey(),
                    new Diagnostics.Origin(
                            true,
                            "the line of the Jupiter [java.test-dependencies] declares; [java.dependencies] brings "
                                    + held.version() + through(main, held)));
        }
    }

    /** {@code root}, a declared test pin, is held at the version {@code main} decided. */
    void governed(Dependency root, Resolution.ResolvedModule decided, Resolution main) {
        origins.put(
                root.packageKey(),
                new Diagnostics.Origin(!declares(root), "the version of [java.dependencies]" + through(main, decided)));
    }

    /** {@code roots}, of the test graph, as jk adds them: those the manifest does not declare. */
    void added(List<Dependency> roots, Resolution main, @Nullable Resolution test) {
        for (Dependency root : roots) {
            if (declares(root)) continue;
            String why = "to run the tests";
            Resolution.ResolvedModule ofMain = sameLine(root, main);
            Resolution.ResolvedModule ofTests = ofMain != null || test == null ? null : sameLine(root, test);
            if (ofMain != null) why += "; the version of [java.dependencies]" + through(main, ofMain);
            else if (ofTests != null && test != null)
                why += "; the version of [java.test-dependencies]" + through(test, ofTests);
            origins.put(root.packageKey(), new Diagnostics.Origin(true, why));
        }
    }

    /** The module of {@code graph} an exact {@code root} has its version from: itself, or the Jupiter API; null for none. */
    private static Resolution.@Nullable ResolvedModule sameLine(Dependency root, Resolution graph) {
        if (!(root.version() instanceof VersionSelector.Exact exact)) return null;
        for (String module : List.of(root.module(), JupiterLine.API)) {
            Resolution.ResolvedModule held = graph.modules().get(new Dependency(module, root.version()).packageKey());
            if (held != null && held.version().equals(exact.version())) return held;
        }
        return null;
    }

    /** {@code ", through a 1 > b 2"}: a shortest chain of {@code graph} that ends in {@code module}; empty for a root. */
    static String through(Resolution graph, Resolution.ResolvedModule module) {
        Map<String, List<Resolution.ResolvedModule>> holders = new HashMap<>();
        for (Resolution.ResolvedModule holder : graph.modules().values()) {
            for (String dep : holder.deps())
                holders.computeIfAbsent(dep, k -> new ArrayList<>()).add(holder);
        }
        Map<String, List<String>> chains = new HashMap<>();
        chains.put(module.coord(), List.of());
        Deque<Resolution.ResolvedModule> next = new ArrayDeque<>(List.of(module));
        while (!next.isEmpty()) {
            Resolution.ResolvedModule at = next.remove();
            List<String> chain = chains.getOrDefault(at.coord(), List.of());
            List<Resolution.ResolvedModule> above = holders.getOrDefault(at.coord(), List.of());
            if (above.isEmpty()) return chain.isEmpty() ? "" : ", through " + String.join(" > ", chain);
            for (Resolution.ResolvedModule holder : above) {
                if (chains.containsKey(holder.coord())) continue;
                List<String> longer = new ArrayList<>(List.of(name(holder)));
                longer.addAll(chain);
                chains.put(holder.coord(), longer);
                next.add(holder);
            }
        }
        return "";
    }

    private static String name(Resolution.ResolvedModule module) {
        String key = module.module();
        return (PackageId.isMavenPackageKey(key) ? PackageId.parse(key).display() : key) + " " + module.version();
    }
}
