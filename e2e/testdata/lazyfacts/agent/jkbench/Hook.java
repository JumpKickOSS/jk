// SPDX-License-Identifier: Apache-2.0
package jkbench;

import java.io.IOException;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.lang.reflect.Method;
import java.net.URI;

/** What {@link Agent} calls at the start of JavacTool.getTask: one JSON line per javac task. */
public final class Hook {
    private Hook() {}

    private static Writer out;

    static void open(String file) throws IOException {
        Path p = Path.of(file + "." + ProcessHandle.current().pid());
        out = Files.newBufferedWriter(p, StandardCharsets.UTF_8, StandardOpenOption.CREATE, StandardOpenOption.APPEND);
    }

    public static void log(Object fileManager, Iterable<?> options, Iterable<?> units) {
        try {
            StringBuilder b = new StringBuilder("{\"options\":[");
            boolean first = true;
            if (options != null) {
                for (Object o : options) {
                    if (!first) b.append(',');
                    first = false;
                    str(b, String.valueOf(o));
                }
            }
            b.append("],\"sources\":[");
            first = true;
            if (units != null) {
                for (Object u : units) {
                    URI uri = uriOf(u);
                    if (uri == null) continue;
                    if (!first) b.append(',');
                    first = false;
                    str(b, Path.of(uri).toString());
                }
            }
            b.append("]}\n");
            synchronized (Hook.class) {
                out.write(b.toString());
                out.flush();
            }
        } catch (Throwable e) {
            System.err.println("jkbench: a javac task not recorded: " + e);
        }
    }

    /** u.toUri() through the public interface that declares it (javax.tools is not the boot loader's). */
    static URI uriOf(Object u) throws Exception {
        for (Class<?> c = u.getClass(); c != null; c = c.getSuperclass()) {
            Method m = find(c.getInterfaces());
            if (m != null) return (URI) m.invoke(u);
        }
        return null;
    }

    static Method find(Class<?>[] ifaces) {
        for (Class<?> i : ifaces) {
            if (i.getName().equals("javax.tools.FileObject")) {
                try {
                    return i.getMethod("toUri");
                } catch (NoSuchMethodException e) {
                    return null;
                }
            }
            Method m = find(i.getInterfaces());
            if (m != null) return m;
        }
        return null;
    }

    static void str(StringBuilder b, String s) {
        b.append('"');
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"' -> b.append("\\\"");
                case '\\' -> b.append("\\\\");
                case '\n' -> b.append("\\n");
                case '\r' -> b.append("\\r");
                case '\t' -> b.append("\\t");
                default -> {
                    if (c < 0x20) b.append(String.format("\\u%04x", (int) c));
                    else b.append(c);
                }
            }
        }
        b.append('"');
    }
}
