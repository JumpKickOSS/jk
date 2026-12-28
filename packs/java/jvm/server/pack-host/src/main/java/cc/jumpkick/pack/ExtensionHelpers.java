// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.task.ClasspathAbi;
import cc.jumpkick.task.CompilerExtensions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.stream.Stream;

/**
 * What the code of a sibling runs on when a compile runs that code: an annotation processor (or
 * another {@link CompilerExtensions}) in one member calls helpers in the members it depends on, so
 * their method bodies decide what the compile writes, though its key holds their interface alone.
 * The plan names each sibling's own siblings in the compile's spec ({@link #SPEC}), and a compile
 * that ran such code reports the trees it can have called ({@code ExecReads.inputs}): jkd keys the
 * result over their content, and a body edit there compiles again. Any other sibling is still read
 * by its interface.
 */
final class ExtensionHelpers {

    private ExtensionHelpers() {}

    /** Of each sibling classes tree on the classpath, by input name, those its own code runs on. */
    static final String SPEC = "siblingsOf";

    /** Adds {@link #SPEC} to the spec of each compile among {@code actions} that reads siblings by interface. */
    @SuppressWarnings("unchecked")
    static void plan(Members members, List<Object> actions) {
        Map<String, List<Object>> direct = new HashMap<>();
        Map<String, Members.Member> all = members.all();
        for (Members.Member m : all.values()) {
            List<Object> on = new ArrayList<>();
            for (String id : Stream.concat(m.mainSiblings().stream(), m.providedSiblings().stream())
                    .toList()) {
                Members.Member s = all.get(id);
                if (s != null) on.add(compileOf(s));
            }
            if (!on.isEmpty()) direct.put(compileOf(m), on);
        }
        if (direct.isEmpty()) return;
        for (Object o : actions) {
            if (!(o instanceof Map<?, ?> a)
                    || !(J.map(J.map((Map<String, Object>) a, "run"), "worker").get("spec") instanceof Map<?, ?> spec))
                continue;
            Map<String, Object> edges = new TreeMap<>();
            for (Map<String, Object> in : J.maps((Map<String, Object>) a, "inputs")) {
                String name = J.str(in, "name");
                if (J.bool(in, "interface") && direct.containsKey(name)) edges.put(name, direct.get(name));
            }
            if (!edges.isEmpty()) ((Map<String, Object>) spec).put(SPEC, edges);
        }
    }

    private static String compileOf(Members.Member m) {
        return Planner.prefix(m) + Planner.KIND_COMPILE;
    }

    /**
     * Reports to jkd what the extensions registered in the trees on {@code x}'s classpath run on;
     * for a compiler that also runs what no service file registers (a Groovy transform an annotation
     * names, a Scala macro), {@code unregistered} looks for those in the classes.
     */
    static void report(PackWorkerMain.Exec x, Map<String, Object> spec, boolean unregistered) throws IOException {
        Map<String, Object> on = J.map(spec, SPEC);
        if (on.isEmpty()) return;
        Map<String, Path> trees = new LinkedHashMap<>(x.named("classpath"));
        Set<String> run = new LinkedHashSet<>();
        for (Map.Entry<String, Path> e : trees.entrySet()) {
            if (!on.containsKey(e.getKey()) || !Files.isDirectory(e.getValue())) continue;
            if (CompilerExtensions.registeredIn(e.getValue())
                    || unregistered && ClasspathAbi.runsInCompiles(e.getValue())) run.add(e.getKey());
        }
        Set<String> read = new LinkedHashSet<>();
        ArrayDeque<String> next = new ArrayDeque<>(run);
        while (!next.isEmpty()) {
            for (String s : J.strs(on, next.poll())) if (trees.containsKey(s) && read.add(s)) next.add(s);
        }
        read.removeAll(run); // their interface holds their content already
        if (read.isEmpty()) return;
        Map<String, Object> reads = x.reads == null ? new LinkedHashMap<>() : new LinkedHashMap<>(x.reads);
        reads.put("inputs", new ArrayList<Object>(read));
        x.reads = reads;
    }
}
