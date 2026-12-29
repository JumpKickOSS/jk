// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.diagnostic.CompilerLocus;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.ProtocolWriter;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.lang.management.ManagementFactory;
import java.lang.management.MemoryPoolMXBean;
import java.net.MalformedURLException;
import java.net.URI;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The compilers a {@link Langs#POOL} worker runs in process: jk's Kotlin and Groovy compiler
 * plugins, laid down beside the pack, each loaded child-first into a class loader of its own that
 * is kept for the next compile on the same closure, and what a run of one said (its protocol
 * lines, its diagnostics in the pack's report form).
 */
final class LangCompilers {

    private LangCompilers() {}

    /**
     * The jar of a compiler plugin jk ships, laid down beside the pack as the bridge's plugins are
     * ({@code plugins/jk-kotlin-compiler/}, {@code plugins/jk-groovy-compiler/}: {@code assemble.sh}), or
     * null without it. Never on the pack's own classpath: jk's plugin launcher finds the one plugin
     * of a JVM by its service file, and a compiler plugin there would be a second it cannot load.
     */
    static @Nullable Path pluginJar(String artifact) {
        Path root = Plugins.root();
        if (root == null) return null;
        // PluginBundles names a bundle by its plugin id, else (a compiler plugin has no table) its artifact.
        Path dir = root.resolve(artifact);
        if (!Files.isDirectory(dir)) return null;
        try {
            for (Path p : PathUtil.childFiles(dir)) {
                String n = p.getFileName().toString();
                if (n.startsWith(artifact + "-") && n.endsWith(".jar") && !n.endsWith("-sources.jar")) return p;
            }
        } catch (IOException e) {
            return null;
        }
        return null;
    }

    /**
     * The class loaders of the compiler closures this worker has loaded, by closure: the plugin's
     * own classes and the compiler's load child-first, so neither meets the pack's copies of the
     * libraries a compiler bundles; jk's plugin protocol and host classes come from the pack. Two
     * at most (a Kotlin and a Groovy), the least recently used one no compile is running on closed
     * past that: the worker runs Kotlin compiles side by side ({@link PackWorkerMain#accepted}).
     */
    private static final Map<List<Path>, URLClassLoader> LOADERS = new LinkedHashMap<>(4, 0.75f, true);

    /** The compiles running on each loader of {@link #LOADERS}. */
    private static final Map<URLClassLoader, Integer> IN_USE = new IdentityHashMap<>();

    /**
     * Runs jk's compiler plugin {@code className} of {@code artifact} over {@code closure} on
     * {@code spec}: the class loader is held for the compile, so another compile's eviction does
     * not close it under this one.
     */
    static Said compile(String artifact, String className, List<Path> closure, Path spec) throws Exception {
        Plugin plugin = plugin(artifact, className, closure);
        try {
            return run(plugin, spec);
        } finally {
            release(plugin);
        }
    }

    private static synchronized void release(Plugin plugin) {
        if (plugin.getClass().getClassLoader() instanceof URLClassLoader l) {
            IN_USE.merge(l, -1, (a, b) -> a + b <= 0 ? null : a + b);
            evict();
        }
    }

    /** Closes the least recently used loaders no compile runs on while more than two are kept. */
    private static void evict() {
        var it = LOADERS.entrySet().iterator();
        while (LOADERS.size() > 2 && it.hasNext()) {
            var eldest = it.next();
            if (IN_USE.containsKey(eldest.getValue())) continue;
            it.remove();
            try {
                eldest.getValue().close();
            } catch (IOException e) {
                // closing a compiler's jars; nothing to undo
            }
        }
    }

    /** Whether this worker holds a compiler's class loader (Kotlin's or Groovy's) for a next compile. */
    static synchronized boolean holdsCompilers() {
        return !LOADERS.isEmpty();
    }

    /**
     * Whether this JVM's Metaspace is half full. A compiler that was let go often stays in memory:
     * threads, shutdown hooks and the JDK's own caches hold its class loader, some with no way to
     * let go of it. So a worker that has seen many compilers ends between two compiles, while there
     * is room for those still running, and the next compile starts another.
     */
    static boolean spent() {
        for (MemoryPoolMXBean pool : ManagementFactory.getMemoryPoolMXBeans()) {
            if (pool.getName().equals("Metaspace")) {
                return spent(pool.getUsage().getCommitted(), pool.getUsage().getMax());
            }
        }
        return false;
    }

    /** {@code max} is -1 for a Metaspace without a limit. */
    static boolean spent(long committed, long max) {
        return max > 0 && committed >= max / 2;
    }

    private static synchronized Plugin plugin(String artifact, String className, List<Path> closure)
            throws IOException, ReflectiveOperationException {
        Path jar = pluginJar(artifact);
        if (jar == null) throw new IOException("the pack has no " + artifact + " jar");
        List<Path> cp = new ArrayList<>();
        cp.add(jar);
        cp.addAll(closure);
        URLClassLoader loader = LOADERS.get(cp);
        if (loader == null) {
            loader = new ChildFirst(urls(cp), LangCompilers.class.getClassLoader());
            LOADERS.put(cp, loader);
        }
        IN_USE.merge(loader, 1, Integer::sum);
        evict();
        return (Plugin) loader.loadClass(className).getDeclaredConstructor().newInstance();
    }

    private static URL[] urls(List<Path> cp) throws MalformedURLException {
        URL[] out = new URL[cp.size()];
        for (int i = 0; i < cp.size(); i++) out[i] = cp.get(i).toUri().toURL();
        return out;
    }

    /** Child-first but for the JDK and jk's own classes outside the compiler plugins. */
    static final class ChildFirst extends URLClassLoader {
        ChildFirst(URL[] urls, ClassLoader parent) {
            super(urls, parent);
        }

        static boolean parentFirst(String name) {
            if (name.startsWith("cc.jumpkick.kotlin.compiler.") || name.startsWith("cc.jumpkick.groovy.compiler."))
                return false;
            return name.startsWith("java.")
                    || name.startsWith("javax.")
                    || name.startsWith("jdk.")
                    || name.startsWith("sun.")
                    || name.startsWith("com.sun.")
                    || name.startsWith("cc.jumpkick.")
                    || name.startsWith("org.jspecify.");
        }

        @Override
        protected Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
            if (parentFirst(name)) return super.loadClass(name, resolve);
            synchronized (getClassLoadingLock(name)) {
                Class<?> c = findLoadedClass(name);
                if (c == null) {
                    try {
                        c = findClass(name);
                    } catch (ClassNotFoundException notHere) {
                        return super.loadClass(name, resolve);
                    }
                }
                if (resolve) resolveClass(c);
                return c;
            }
        }

        @Override
        public @Nullable URL getResource(String name) {
            URL u = findResource(name);
            return u != null ? u : super.getResource(name);
        }

        @Override
        public Enumeration<URL> getResources(String name) throws IOException {
            // The compiler's own service files and extension points before the pack's.
            List<URL> out = new ArrayList<>(Collections.list(findResources(name)));
            ClassLoader parent = getParent();
            if (parent != null) {
                for (URL u : Collections.list(parent.getResources(name))) {
                    if (!out.contains(u)) out.add(u);
                }
            }
            return Collections.enumeration(out);
        }
    }

    /** What a compile said, as jk's plugin protocol lines; the diagnostics in the pack's report form. */
    record Said(int exit, @Nullable String status, List<String> diagnostics, int errors, List<String> compiled) {}

    static Said run(Plugin plugin, Path spec) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        int exit;
        // The compiler's own loader as the thread's context loader, as on a plugin JVM's main
        // thread: Groovy parents its compile class loader on it, and with the pack's (no Groovy)
        // the compile classpath would load a second Groovy that its transforms do not match.
        Thread self = Thread.currentThread();
        ClassLoader context = self.getContextClassLoader();
        self.setContextClassLoader(plugin.getClass().getClassLoader());
        try (PrintStream ps = new PrintStream(bytes, true, StandardCharsets.UTF_8)) {
            exit = plugin.run(List.of("@" + spec), new ProtocolWriter(ps, ""));
        } catch (StackOverflowError e) {
            // Groovy formats some errors recursively without end; say so instead of failing the worker.
            exit = 1;
            String line = JsonFields.object()
                    .string("t", "diagnostic")
                    .string("sev", "ERROR")
                    .string(
                            "msg",
                            "the compiler failed and its error report overflowed the stack ("
                                    + plugin.getClass().getSimpleName() + ")")
                    .finish();
            bytes.writeBytes((line + "\n").getBytes(StandardCharsets.UTF_8));
        } finally {
            self.setContextClassLoader(context);
        }
        String status = null;
        List<String> diags = new ArrayList<>();
        List<String> compiled = new ArrayList<>();
        int errors = 0;
        for (String line : bytes.toString(StandardCharsets.UTF_8).split("\\R")) {
            if (line.isBlank()) continue;
            Map<String, Object> m;
            try {
                m = Rpc.asMap(MiniJson.parse(line));
            } catch (RuntimeException notJson) {
                continue;
            }
            switch (J.str(m, "t", "")) {
                case "result" -> status = J.str(m, "status");
                case "compiled" -> compiled.addAll(J.strs(m, "files"));
                case "diagnostic" -> {
                    Map<String, Object> d = diagnostic(m);
                    if (d == null) continue;
                    if ("error".equals(d.get("severity"))) errors++;
                    diags.add(MiniJson.write(d));
                }
                default -> {}
            }
        }
        return new Said(exit, status, diags, errors, compiled);
    }

    /**
     * One diagnostic line of a compiler plugin in the pack's report form, located from its fields
     * or, for the Kotlin logger's bare text, from the text ({@link CompilerLocus}); null for the
     * compiler's chatter (INFO lines).
     */
    static @Nullable Map<String, Object> diagnostic(Map<String, Object> m) {
        String sev = J.str(m, "sev", "").toUpperCase(Locale.ROOT);
        String severity = switch (sev) {
            case "ERROR", "EXCEPTION" -> "error";
            case "WARNING", "STRONG_WARNING", "MANDATORY_WARNING" -> "warning";
            default -> null;
        };
        if (severity == null) return null;
        String msg = J.str(m, "msg", "");
        String file = J.str(m, "file");
        long line = J.num(m, "line", 0);
        long col = J.num(m, "col", 0);
        if (file == null || file.isBlank()) {
            CompilerLocus locus = CompilerLocus.parse(msg);
            if (locus != null) {
                file = locus.file().startsWith("file://")
                        ? Path.of(URI.create(locus.file())).toString()
                        : locus.file();
                line = locus.line();
                col = locus.col();
                msg = CompilerLocus.unlocated(msg);
            }
        }
        Map<String, Object> loc = file == null || file.isBlank()
                ? null
                : J.obj("file", file, "line", line > 0 ? line : null, "col", line > 0 && col > 0 ? col : null);
        return J.obj("severity", severity, "message", msg, "location", loc);
    }
}
