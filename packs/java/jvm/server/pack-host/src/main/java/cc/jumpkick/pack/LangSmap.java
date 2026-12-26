// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The source map a Kotlin class carries (JSR 45, the {@code SourceDebugExtension} attribute): where
 * each line number of its code was written. kotlinc copies an inline function's body into its
 * caller, and gives the copied lines numbers past the end of the caller's file; only this map says
 * which file and line they are.
 */
final class LangSmap {

    /** Where a line was written: a file's name, the class it was compiled into there, and the line. */
    record At(String file, String path, int line) {

        /** The package of the class, dotted. */
        String pkg() {
            int slash = path.lastIndexOf('/');
            return slash < 0 ? "" : path.substring(0, slash).replace('/', '.');
        }
    }

    private record Range(int file, int in, int lines, int out, int step) {}

    private final Map<Integer, String[]> files = new HashMap<>();
    private final List<Range> ranges = new ArrayList<>();

    private LangSmap() {}

    /** The map written in {@code debug}; null when there is none, or it is not one we can read. */
    static @Nullable LangSmap of(@Nullable String debug) {
        if (debug == null || !debug.startsWith("SMAP")) return null;
        LangSmap map = new LangSmap();
        try {
            map.read(debug.split("\r?\n"));
        } catch (RuntimeException malformed) {
            return null;
        }
        return map.ranges.isEmpty() ? null : map;
    }

    private void read(String[] lines) {
        int i = 0;
        while (i < lines.length && !lines[i].equals("*S Kotlin")) i++;
        char section = 0;
        int file = 0;
        for (i++; i < lines.length; i++) {
            String l = lines[i];
            if (l.startsWith("*")) {
                section = l.length() > 1 ? l.charAt(1) : 0;
                if (section == 'E' || section == 'S') return; // the next stratum says where the calls were
                continue;
            }
            if (section == 'F') {
                boolean path = l.startsWith("+ ");
                String[] f = (path ? l.substring(2) : l).split(" ", 2);
                files.put(Integer.parseInt(f[0]), new String[] {f[1], path ? lines[++i] : ""});
            } else if (section == 'L') {
                // InputStart[#File][,Repeat]:OutputStart[,Increment]
                int colon = l.indexOf(':');
                String[] in = l.substring(0, colon).split(",");
                String[] out = l.substring(colon + 1).split(",");
                String[] start = in[0].split("#");
                if (start.length > 1) file = Integer.parseInt(start[1]);
                ranges.add(new Range(
                        file,
                        Integer.parseInt(start[0]),
                        in.length > 1 ? Integer.parseInt(in[1]) : 1,
                        Integer.parseInt(out[0]),
                        out.length > 1 ? Integer.parseInt(out[1]) : 1));
            }
        }
    }

    /** Where the code numbered {@code line} was written; null when the map does not say. */
    @Nullable
    At at(int line) {
        for (Range r : ranges) {
            int step = Math.max(1, r.step);
            if (line < r.out || line >= r.out + r.lines * step) continue;
            String[] f = files.get(r.file);
            return f == null ? null : new At(f[0], f[1], r.in + (line - r.out) / step);
        }
        return null;
    }
}
