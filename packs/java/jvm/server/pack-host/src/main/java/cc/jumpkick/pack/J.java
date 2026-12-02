// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/** Small builders and readers over {@link cc.jumpkick.jsonl.MiniJson}'s Map/List tree. */
final class J {

    private J() {}

    /** An ordered object from key/value pairs; a null value is left out (optional fields are omitted). */
    static Map<String, Object> obj(Object... kv) {
        Map<String, Object> m = new LinkedHashMap<>();
        for (int i = 0; i + 1 < kv.length; i += 2) {
            Object v = kv[i + 1];
            if (v == null) continue;
            if (v instanceof List<?> l && l.isEmpty()) continue;
            m.put((String) kv[i], v);
        }
        return m;
    }

    static List<Object> list(Object... items) {
        List<Object> out = new ArrayList<>();
        for (Object o : items) if (o != null) out.add(o);
        return out;
    }

    static @Nullable String str(Map<String, Object> m, String key) {
        return m.get(key) instanceof String s ? s : null;
    }

    static String str(Map<String, Object> m, String key, String dflt) {
        return m.get(key) instanceof String s ? s : dflt;
    }

    static long num(Map<String, Object> m, String key, long dflt) {
        return m.get(key) instanceof Number n ? n.longValue() : dflt;
    }

    static boolean bool(Map<String, Object> m, String key) {
        return m.get(key) instanceof Boolean b && b;
    }

    @SuppressWarnings("unchecked")
    static Map<String, Object> map(Map<String, Object> m, String key) {
        return m.get(key) instanceof Map<?, ?> o ? (Map<String, Object>) o : new LinkedHashMap<>();
    }

    @SuppressWarnings("unchecked")
    static List<Map<String, Object>> maps(Map<String, Object> m, String key) {
        List<Map<String, Object>> out = new ArrayList<>();
        if (m.get(key) instanceof List<?> l) {
            for (Object o : l) if (o instanceof Map<?, ?> e) out.add((Map<String, Object>) e);
        }
        return out;
    }

    /**
     * A diagnostic's words for t: its message, else its class and the frame that threw it, its
     * trace logged (CI's network job once said only "resolving app: null").
     */
    static String why(Throwable t) {
        String msg = t.getMessage();
        if (msg != null && !msg.isBlank()) return msg;
        Log.warn("pack-host: an exception without a message", t);
        StackTraceElement[] at = t.getStackTrace();
        return t.getClass().getName() + (at.length > 0 ? " at " + at[0] : "");
    }

    static List<String> strs(Map<String, Object> m, String key) {
        List<String> out = new ArrayList<>();
        if (m.get(key) instanceof List<?> l) {
            for (Object o : l) if (o instanceof String s) out.add(s);
        }
        return out;
    }
}
