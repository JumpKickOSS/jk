// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.surface;

import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * Serialize / deserialize {@link DynamicSurface} as JSON, and import Graal tracing-agent output
 * directories into a surface.
 */
public final class DynamicSurfaceIo {

    private DynamicSurfaceIo() {}

    /** Parse a surface file. */
    @SuppressWarnings("unchecked")
    public static DynamicSurface fromJson(String json) {
        Object root = MiniJson.parse(json);
        if (!(root instanceof Map<?, ?> map)) return DynamicSurface.empty();
        Object entries = map.get("entries");
        if (!(entries instanceof List<?> list)) return DynamicSurface.empty();
        List<DynamicSurface.Entry> out = new ArrayList<>();
        for (Object item : list) {
            if (!(item instanceof Map<?, ?> m)) continue;
            String kindName = str(m.get("kind"));
            String name = str(m.get("name"));
            if (kindName.isBlank() || name.isBlank()) continue;
            DynamicSurface.Kind kind;
            try {
                kind = DynamicSurface.Kind.valueOf(kindName);
            } catch (IllegalArgumentException e) {
                continue;
            }
            Set<String> members = new TreeSet<>();
            Object mem = m.get("members");
            if (mem instanceof List<?> ml) {
                for (Object o : ml) {
                    if (o != null) members.add(String.valueOf(o));
                }
            }
            out.add(new DynamicSurface.Entry(kind, name, members, str(m.get("origin"))));
        }
        return new DynamicSurface(out);
    }

    public static DynamicSurface readJson(Path file) throws IOException {
        if (!Files.isRegularFile(file)) return DynamicSurface.empty();
        return fromJson(Files.readString(file, StandardCharsets.UTF_8));
    }

    private static String str(@Nullable Object o) {
        return o == null ? "" : String.valueOf(o);
    }
}
