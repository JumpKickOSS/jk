// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.run.JkThreads;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.io.PrintStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.ServiceLoader;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The plugins whose worker JVM only forks the plugin's tool and reads what it wrote (jk's lint:
 * Checkstyle, PMD, SpotBugs; Quarkus: the closure, augment and test-model forks) run in this JVM,
 * not in a worker of their own: a step is then one process, the tool's, where it was two, and the
 * worker's 55-60 MiB and its start-up are not paid once per step (three lint steps at once held
 * 166 MiB of idle worker JVMs beside their tools on commons-io). The pack host is resident and warm:
 * the plugin's classes load once, in a class loader of their own, and stay for the next step.
 *
 * <p>What the worker gave the plugin, this gives it too: its own copy of jk's classes (the loader's
 * parent is the platform loader), the protocol stream read line by line as the fork's was ({@link
 * PluginFork.Lines}), its downloads' reports routed to the step that made them, and every process it
 * starts ({@link ChildEnv#start}, which the loader shares with this JVM) stopped when the step is
 * cancelled and read for the step's memory. {@code JK_PACK_PLUGINS_IN_HOST=0} forks them as before.
 */
final class InHostPlugins {

    private InHostPlugins() {}

    /** The plugins that run here: their workers do nothing but fork a tool and read its output. */
    static final Set<String> IDS = Set.of("lint", "quarkus");

    /** Whether plugin {@code id} runs in this JVM. */
    static boolean runsHere(String id) {
        return IDS.contains(id)
                && EnvValues.parseBool(ProcessEnv.get("JK_PACK_PLUGINS_IN_HOST"))
                        .orElse(true);
    }

    /** A plugin's classes, loaded once: its loader and the reflective handles a run needs. */
    private record Loaded(
            ClassLoader loader,
            Class<?> pluginType,
            Method manifest,
            Method prefix,
            Method run,
            Constructor<?> writer) {}

    private static final Map<String, Loaded> LOADED = new ConcurrentHashMap<>();

    /** The run on this thread, for the reports the plugin's downloads make. */
    private static final ScopedValue<PluginFork.Lines> CURRENT = ScopedValue.newInstance();

    /**
     * Runs plugin {@code id} on {@code spec} in this JVM, its output to {@code lines}; the processes it
     * starts are read by {@code peak} and killed once {@code cancelled} holds.
     */
    static PluginFork.Result run(
            String id,
            String prefix,
            Path spec,
            PluginFork.Lines lines,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak)
            throws IOException, InterruptedException {
        Loaded l = loaded(id);
        List<Process> started = new CopyOnWriteArrayList<>();
        Future<?> watch = JkThreads.io().submit(() -> {
            try {
                while (!Thread.currentThread().isInterrupted()) {
                    if (cancelled.getAsBoolean()) {
                        for (Process p : started) PluginFork.killTree(p);
                        return;
                    }
                    TimeUnit.MILLISECONDS.sleep(PluginFork.CANCEL_POLL_MS);
                }
            } catch (InterruptedException done) {
                // the run ended
            }
        });
        Thread self = Thread.currentThread();
        ClassLoader context = self.getContextClassLoader();
        try (PrintStream out = new PrintStream(new LineSink(lines), true, StandardCharsets.UTF_8)) {
            Object plugin = select(l, prefix);
            if (plugin == null) return lines.result(1, "plugin " + id + ": no plugin with protocol prefix " + prefix);
            Object writer = l.writer().newInstance(out, prefix);
            ChildEnv.track(p -> {
                started.add(p);
                if (peak != null) peak.watch(p);
            });
            self.setContextClassLoader(l.loader());
            int exit;
            String thrown = null;
            try {
                exit = ScopedValue.where(CURRENT, lines).call(() -> (Integer)
                        l.run().invoke(plugin, List.of(spec.toAbsolutePath().toString()), writer));
            } catch (InvocationTargetException e) {
                Throwable cause = e.getCause() == null ? e : e.getCause();
                if (cause instanceof VirtualMachineError err) throw err;
                Log.debug("plugin " + id + " threw", cause);
                exit = 1;
                thrown = id + ": " + cause;
            }
            out.flush();
            return lines.result(exit, thrown);
        } catch (ReflectiveOperationException e) {
            throw new IOException("plugin " + id + " cannot run in the pack host: " + e, e);
        } finally {
            self.setContextClassLoader(context);
            ChildEnv.untrack();
            watch.cancel(true);
            // A tool the plugin left running (it threw before it waited) does not outlive the step.
            for (Process p : started) {
                if (p.isAlive() && !p.waitFor(30, TimeUnit.SECONDS)) PluginFork.killTree(p);
            }
        }
    }

    /** A fresh instance of the loaded plugin whose protocol prefix is {@code prefix}: a run's own. */
    private static @Nullable Object select(Loaded l, String prefix) throws ReflectiveOperationException {
        Object only = null;
        int n = 0;
        for (Object p : ServiceLoader.load(l.pluginType(), l.loader())) {
            n++;
            only = p;
            if (prefix.equals(l.prefix().invoke(l.manifest().invoke(p)))) return p;
        }
        return prefix.isBlank() && n == 1 ? only : null;
    }

    private static Loaded loaded(String id) throws IOException {
        Loaded known = LOADED.get(id);
        if (known != null) return known;
        synchronized (LOADED) {
            known = LOADED.get(id);
            if (known != null) return known;
            List<URL> urls = new ArrayList<>();
            for (Path jar : Plugins.classpath(id)) urls.add(jar.toUri().toURL());
            ClassLoader loader = new PluginLoader(urls.toArray(URL[]::new));
            try {
                Class<?> pluginType = Class.forName("cc.jumpkick.plugin.Plugin", false, loader);
                Class<?> writerType = Class.forName("cc.jumpkick.plugin.ProtocolWriter", false, loader);
                Class<?> manifestType = Class.forName("cc.jumpkick.plugin.PluginManifest", false, loader);
                Loaded l = new Loaded(
                        loader,
                        pluginType,
                        pluginType.getMethod("manifest"),
                        manifestType.getMethod("protocolPrefix"),
                        pluginType.getMethod("run", List.class, writerType),
                        writerType.getConstructor(PrintStream.class, String.class));
                routeTransfers(loader);
                LOADED.put(id, l);
                return l;
            } catch (ReflectiveOperationException e) {
                throw new IOException("plugin " + id + " cannot run in the pack host: " + e, e);
            }
        }
    }

    /**
     * The plugin's download reports ({@code Transfers}), which a worker with no reply writer prints
     * straight to its stdout, go to the step whose thread made them: this JVM's stdout is jkd's
     * channel, never the plugin's.
     */
    private static void routeTransfers(ClassLoader loader) throws ReflectiveOperationException {
        Class<?> transfers = Class.forName("cc.jumpkick.plugin.build.Transfers", true, loader);
        Consumer<String> route = json -> {
            if (CURRENT.isBound()) CURRENT.get().reply(json);
        };
        transfers.getMethod("install", Consumer.class).invoke(null, route);
    }

    /**
     * The plugin's own class loader: its jars over the platform loader, so it has its own copy of
     * jk's classes, but {@link ChildEnv} is this JVM's, so the processes it starts are the step's.
     */
    private static final class PluginLoader extends URLClassLoader {
        private static final String SHARED = ChildEnv.class.getName();

        PluginLoader(URL[] urls) {
            super("jk-plugin", urls, ClassLoader.getPlatformClassLoader());
        }

        @Override
        protected Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
            if (SHARED.equals(name)) return ChildEnv.class;
            return super.loadClass(name, resolve);
        }
    }

    /** A stream that hands each line written to it to {@code lines}, as the fork's reader did. */
    private static final class LineSink extends OutputStream {
        private final PluginFork.Lines lines;
        private final ByteArrayOutputStream buf = new ByteArrayOutputStream();

        LineSink(PluginFork.Lines lines) {
            this.lines = lines;
        }

        @Override
        public synchronized void write(int b) {
            if (b == '\n') {
                flushLine();
            } else {
                buf.write(b);
            }
        }

        @Override
        public synchronized void write(byte[] b, int off, int len) {
            for (int i = off; i < off + len; i++) write(b[i]);
        }

        @Override
        public synchronized void close() {
            if (buf.size() > 0) flushLine();
        }

        private void flushLine() {
            String line = buf.toString(StandardCharsets.UTF_8);
            buf.reset();
            if (line.endsWith("\r")) line = line.substring(0, line.length() - 1);
            lines.accept(line);
        }
    }
}
