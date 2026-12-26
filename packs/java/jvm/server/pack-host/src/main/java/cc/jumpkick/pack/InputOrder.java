// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Hashing;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The order an action takes its inputs in, as key material. jkd keys an action on what its inputs
 * are, never on their order, and an order decides: of two classpath entries that hold one class, the
 * first is compiled against, run and shaded; services load in it. So of each role with several
 * inputs from actions, packages and provided tools, their names in the plan's order join the key. The files a glob
 * matches have jkd's own order, and an edge that only waits ({@code after}) or hints ({@code state})
 * has none.
 */
final class InputOrder {

    private InputOrder() {}

    static final String MATERIAL = "inputOrder";

    /** Adds the order to the key of each of {@code actions} that has one, and of each whole suite a selection names. */
    @SuppressWarnings("unchecked")
    static void key(List<Object> actions) {
        for (Object o : actions) {
            if (!(o instanceof Map<?, ?> a)) continue;
            Map<String, Object> action = (Map<String, Object>) a;
            key(action);
            if (action.get("tests") instanceof Map<?, ?> t && t.get("whole") instanceof Map<?, ?> whole)
                key((Map<String, Object>) whole);
        }
    }

    @SuppressWarnings("unchecked")
    private static void key(Map<String, Object> action) {
        String order = of(J.maps(action, "inputs"));
        if (order == null || !(action.get("key") instanceof Map<?, ?> key)) return;
        List<Object> material = new ArrayList<>((List<Object>) ((Map<String, Object>) key).get("material"));
        material.add(J.obj("name", MATERIAL, "digest", "sha256:" + order));
        ((Map<String, Object>) key).put("material", material);
    }

    /** The digest of the order, or null when no role has two inputs that have one. */
    static @Nullable String of(List<Map<String, Object>> inputs) {
        Map<String, List<String>> byRole = new LinkedHashMap<>();
        for (Map<String, Object> in : inputs) {
            String role = J.str(in, "role", "");
            String name = name(in);
            if (name == null || role.equals("after")) continue;
            byRole.computeIfAbsent(role, r -> new ArrayList<>()).add(name);
        }
        StringBuilder text = new StringBuilder();
        byRole.entrySet().stream()
                .filter(e -> e.getValue().size() > 1)
                .sorted(Map.Entry.comparingByKey())
                .forEach(e -> text.append(e.getKey())
                        .append('\n')
                        .append(String.join("\n", e.getValue()))
                        .append("\n\n"));
        return text.isEmpty() ? null : Hashing.sha256Hex(text.toString());
    }

    private static @Nullable String name(Map<String, Object> in) {
        String action = J.str(in, "action");
        if (action != null) return J.bool(in, "state") ? null : "action " + action + " " + J.str(in, "output", "");
        String pkg = J.str(in, "package");
        if (pkg != null) return "package " + pkg + "@" + J.str(in, "version", "");
        return J.str(in, "digest") == null ? null : "tool " + J.str(in, "name", "");
    }
}
