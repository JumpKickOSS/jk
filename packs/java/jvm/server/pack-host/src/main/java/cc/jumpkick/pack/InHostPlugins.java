// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.run.JkThreads;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.PrintStream;
import java.lang.classfile.ClassFile;
import java.lang.classfile.ClassHierarchyResolver;
import java.lang.classfile.ClassModel;
import java.lang.classfile.ClassTransform;
import java.lang.classfile.Opcode;
import java.lang.classfile.constantpool.MethodHandleEntry;
import java.lang.classfile.constantpool.MethodRefEntry;
import java.lang.classfile.constantpool.PoolEntry;
import java.lang.classfile.instruction.InvokeInstruction;
import java.lang.constant.ClassDesc;
import java.lang.constant.ConstantDescs;
import java.lang.constant.MethodTypeDesc;
import java.lang.reflect.Constructor;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.net.JarURLConnection;
import java.net.URL;
import java.net.URLClassLoader;
import java.net.URLConnection;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.security.CodeSigner;
import java.security.CodeSource;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.ServiceLoader;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.BiFunction;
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

    /**
     * The plugins that may run here, a closed list of jk's own: their workers do nothing but fork a
     * tool and read its output, and their jars are the ones {@code assemble.sh} lays down beside the
     * pack ({@link Plugins#classpath}). What loads here is decided by where the code lies, never by
     * an id alone: only jars in the pack's own plugin folder ({@link #origin}, by real path, fixed
     * when the host starts) under {@code <id>/} ({@link #bundledJars}). A plugin from anywhere else
     * (a third party's, a workspace's) never loads into this JVM, whatever id it takes: it has no
     * entry here that takes a classpath, and it runs in a worker of its own ({@link
     * PluginFork#runDeclared}).
     */
    static final Set<String> IDS = Set.of("lint", "quarkus");

    /** The pack's own plugin folder by its real path, read once (the host's start), or null. */
    private static final @Nullable Path ORIGIN = realFolder(Plugins.root());

    /**
     * The pack's own plugin folder by its real path, as the host read it when it started: the
     * folder {@code assemble.sh} fills, beside the pack's {@code lib/}. Null when there is none,
     * and then nothing runs here.
     */
    static @Nullable Path origin() {
        return ORIGIN;
    }

    private static @Nullable Path realFolder(@Nullable Path dir) {
        try {
            return dir == null || !Files.isDirectory(dir) ? null : dir.toRealPath();
        } catch (IOException | RuntimeException e) {
            return null;
        }
    }

    /**
     * The jars of jk's own plugin {@code id} that may load here: {@link Plugins#classpath}, each
     * checked to be a regular file whose real path lies directly in {@code <origin>/<id>/}. A jar
     * that is a link out of that folder, or a folder that is one, is refused, as is any id not in
     * {@link #IDS}: nothing that a project put anywhere on disk is taken for one of the pack's.
     */
    static List<Path> bundledJars(String id) throws IOException {
        return bundledJars(id, ORIGIN, Plugins.classpath(id));
    }

    /** {@link #bundledJars(String)} of {@code jars}, against the plugin folder {@code origin}. */
    static List<Path> bundledJars(String id, @Nullable Path origin, List<Path> jars) throws IOException {
        if (!allowed(id)) throw new IllegalArgumentException("plugin " + id + " is not one of jk's in-host plugins");
        if (origin == null) throw new IOException("plugin " + id + ": the Java pack has no plugin folder");
        Path home = origin.resolve(id);
        if (!Files.isDirectory(home, LinkOption.NOFOLLOW_LINKS)
                || !home.toRealPath().equals(home)) {
            throw new IOException("plugin " + id + ": " + home + " is not a folder of the Java pack's own plugins");
        }
        if (jars.isEmpty()) throw new IOException("plugin " + id + " has no jars in " + home);
        List<Path> out = new ArrayList<>();
        for (Path jar : jars) {
            Path real = jar.toRealPath();
            if (!Files.isRegularFile(jar, LinkOption.NOFOLLOW_LINKS) || !home.equals(real.getParent())) {
                throw new IOException(
                        "plugin " + id + ": " + jar + " is not one of the Java pack's own plugin jars (" + home + ")");
            }
            out.add(real);
        }
        return List.copyOf(out);
    }

    /** Whether plugin {@code id} may run in this JVM: one of {@link #IDS}. */
    static boolean allowed(String id) {
        return IDS.contains(id);
    }

    /** Whether plugin {@code id} runs in this JVM: {@link #allowed}, and not forked by {@code JK_PACK_PLUGINS_IN_HOST=0}. */
    static boolean runsHere(String id) {
        return allowed(id)
                && EnvValues.parseBool(ProcessEnv.get("JK_PACK_PLUGINS_IN_HOST"))
                        .orElse(true);
    }

    /** A plugin's classes, loaded once: its loader and the reflective handles a run needs. */
    record Loaded(
            ClassLoader loader,
            Class<?> pluginType,
            Method manifest,
            Method prefix,
            Method run,
            Constructor<?> writer,
            Runs runs) {}

    /**
     * One step's run of a plugin: the processes it started, read by its {@code peak} and killed
     * once it is {@link #kill}ed (cancelled), as each one starts after that.
     */
    static final class Run {
        final List<Process> started = new CopyOnWriteArrayList<>();
        final AtomicBoolean killed = new AtomicBoolean();
        private final @Nullable ChildPeak peak;

        Run(@Nullable ChildPeak peak) {
            this.peak = peak;
        }

        /** A process the run's code started. */
        void accept(Process p) {
            started.add(p);
            if (killed.get()) {
                PluginFork.killTree(p);
            } else if (peak != null) {
                peak.watch(p);
            }
        }

        /** Kills every process the run started, and what each started; true the first time. */
        boolean kill() {
            boolean first = !killed.getAndSet(true);
            for (Process p : started) {
                if (p.isAlive() || p.descendants().findAny().isPresent()) PluginFork.killTree(p);
            }
            return first;
        }
    }

    /**
     * The runs of one loaded plugin now in flight, and the processes its code started that no run
     * claims ({@link ChildEnv#unclaimed}): on a thread no run started (a pool the plugin made
     * before, which its concurrent steps share), or after its last run ended. One run in flight
     * takes such a process as its own; with several, it is the plugin's, killed once every run in
     * flight is cancelled and when the last one ends (counted in no step's peak); with none, it is
     * killed as it starts: nothing a plugin starts outlives its steps.
     */
    static final class Runs {
        private final Set<Run> open = ConcurrentHashMap.newKeySet();
        private final List<Process> shared = new CopyOnWriteArrayList<>();

        void begin(Run r) {
            open.add(r);
        }

        synchronized void unclaimed(Process p) {
            List<Run> now = List.copyOf(open);
            if (now.size() == 1) {
                now.getFirst().accept(p);
            } else if (now.isEmpty()) {
                PluginFork.killTree(p);
            } else {
                shared.add(p);
                sweep();
            }
        }

        /** Kills the shared processes once every run in flight is cancelled. */
        synchronized void sweep() {
            if (open.stream().allMatch(r -> r.killed.get())) killShared();
        }

        /** {@code r} ended: with no run left in flight, the shared processes go. */
        synchronized void end(Run r) {
            open.remove(r);
            if (open.isEmpty()) killShared();
        }

        private void killShared() {
            for (Process p : shared) {
                if (p.isAlive() || p.descendants().findAny().isPresent()) PluginFork.killTree(p);
            }
            shared.clear();
        }
    }

    /** jk's own in-host plugins' classes, by id: only ever loaded from {@link #bundledJars}. */
    private static final Map<String, Loaded> BUNDLED = new ConcurrentHashMap<>();

    /** The run on this thread, for the reports the plugin's downloads make. */
    private static final ScopedValue<PluginFork.Lines> CURRENT = ScopedValue.newInstance();

    /**
     * The logins handed to the run on this thread for its step's repositories ({@code StepLogins}),
     * by {@code id + "\n" + url}: what the plugin's copy of the SDK reads as it parses its spec, in
     * this JVM's memory alone.
     */
    private static final ScopedValue<Map<String, String[]>> LOGINS = ScopedValue.newInstance();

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
        return run(id, prefix, spec, lines, cancelled, peak, Map.of());
    }

    /** As above, the step's repositories' {@code logins} handed to the plugin in this JVM's memory. */
    static PluginFork.Result run(
            String id,
            String prefix,
            Path spec,
            PluginFork.Lines lines,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak,
            Map<String, String[]> logins)
            throws IOException, InterruptedException {
        if (!allowed(id)) throw new IllegalArgumentException("plugin " + id + " is not one of jk's in-host plugins");
        return run(bundled(id), id, prefix, spec, lines, cancelled, peak, logins);
    }

    /**
     * {@link #run(String, String, Path, PluginFork.Lines, BooleanSupplier, ChildPeak)} of plugin
     * classes already loaded. Once {@code cancelled} holds, every process the run started is killed
     * with what it started, any it starts after is killed as it starts, and the run's thread is
     * interrupted, so a plugin that waits on anything else returns too: a cancelled step holds no
     * thread of this JVM and no process.
     */
    static PluginFork.Result run(
            Loaded l,
            String id,
            String prefix,
            Path spec,
            PluginFork.Lines lines,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak)
            throws IOException, InterruptedException {
        return run(l, id, prefix, spec, lines, cancelled, peak, Map.of());
    }

    /** As above, with the step's repositories' {@code logins} (by {@code id + "\n" + url}). */
    static PluginFork.Result run(
            Loaded l,
            String id,
            String prefix,
            Path spec,
            PluginFork.Lines lines,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak,
            Map<String, String[]> logins)
            throws IOException, InterruptedException {
        Run run = new Run(peak);
        Thread self = Thread.currentThread();
        // Guards the run's thread: interrupted only while the run is on it, never after it returned.
        Object running = new Object();
        AtomicBoolean live = new AtomicBoolean(true);
        Future<?> watch = JkThreads.platform().submit(() -> {
            try {
                while (!Thread.currentThread().isInterrupted()) {
                    if (run.killed.get() || cancelled.getAsBoolean()) {
                        boolean first = run.kill();
                        l.runs().sweep();
                        if (first) {
                            synchronized (running) {
                                if (live.get()) self.interrupt();
                            }
                        }
                    }
                    TimeUnit.MILLISECONDS.sleep(PluginFork.CANCEL_POLL_MS);
                }
            } catch (InterruptedException done) {
                // the run ended
            }
        });
        ClassLoader context = self.getContextClassLoader();
        ChildEnv.Tracking tracking = null;
        try (PrintStream out = new PrintStream(new LineSink(lines), true, StandardCharsets.UTF_8)) {
            Object plugin = select(l, prefix);
            if (plugin == null) return lines.result(1, "plugin " + id + ": no plugin with protocol prefix " + prefix);
            Object writer = l.writer().newInstance(out, prefix);
            // The processes the plugin's code starts, on this thread or any thread it starts.
            l.runs().begin(run);
            // The step's lease bounds the JVM tools the plugin forks (TaskExec.ToolRun).
            tracking = ChildEnv.track(l.loader(), run::accept, peak == null ? 0 : peak.leased());
            self.setContextClassLoader(l.loader());
            int exit;
            String thrown = null;
            try {
                exit = ScopedValue.where(CURRENT, lines)
                        .where(LOGINS, Map.copyOf(logins))
                        .call(() -> (Integer) l.run()
                                .invoke(plugin, List.of(spec.toAbsolutePath().toString()), writer));
            } catch (InvocationTargetException e) {
                Throwable cause = e.getCause() == null ? e : e.getCause();
                if (cause instanceof VirtualMachineError err) throw err;
                Log.debug("plugin " + id + " threw", cause);
                exit = 1;
                thrown = run.killed.get() ? id + ": cancelled" : id + ": " + cause;
            }
            // A cancelled run fails whatever its plugin said: a tool killed below a shell that only
            // waits ends 0, and a plugin may swallow the interrupt and say 0 as well.
            if (run.killed.get()) {
                if (exit == 0) exit = 1;
                if (thrown == null) thrown = id + ": cancelled";
            }
            out.flush();
            return lines.result(exit, thrown);
        } catch (ReflectiveOperationException e) {
            throw new IOException("plugin " + id + " cannot run in the pack host: " + e, e);
        } finally {
            synchronized (running) {
                live.set(false);
            }
            // The watch's interrupt, if it came, was for the plugin, not for what runs here next;
            // one from elsewhere is handed on once the step's tools are seen to.
            boolean interrupted = Thread.interrupted();
            boolean cancelledRun = run.killed.get();
            self.setContextClassLoader(context);
            if (tracking != null) tracking.close();
            watch.cancel(true);
            // A tool the plugin left running (it threw before it waited) does not outlive the step;
            // a cancelled or interrupted step's tools get no grace.
            for (Process p : run.started) {
                if (cancelledRun || interrupted || (p.isAlive() && !p.waitFor(30, TimeUnit.SECONDS))) {
                    PluginFork.killTree(p);
                }
            }
            l.runs().end(run);
            if (interrupted && !cancelledRun) self.interrupt();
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

    /** Where a plugin's jars are. */
    interface Jars {
        List<Path> list() throws IOException;
    }

    /** jk's own plugin {@code id}'s classes, loaded from {@link #bundledJars} the first time it is asked for. */
    static Loaded bundled(String id) throws IOException {
        Loaded known = BUNDLED.get(id);
        if (known != null) return known;
        synchronized (BUNDLED) {
            known = BUNDLED.get(id);
            if (known != null) return known;
            Loaded l = loaded(id, () -> bundledJars(id));
            BUNDLED.put(id, l);
            return l;
        }
    }

    /** Whether jk's own plugin {@code id} has been loaded into this JVM. */
    static boolean isLoaded(String id) {
        return BUNDLED.containsKey(id);
    }

    /**
     * Plugin classes loaded from {@code jars}, each call its own loader: what a run of jk's own
     * plugin uses ({@link #bundled}), and a test's fixture; never kept for a later run.
     */
    static Loaded loaded(String id, Jars jars) throws IOException {
        List<URL> urls = new ArrayList<>();
        for (Path jar : jars.list()) urls.add(jar.toUri().toURL());
        ClassLoader loader = new PluginLoader(urls.toArray(URL[]::new));
        try {
            Class<?> pluginType = Class.forName("cc.jumpkick.plugin.Plugin", false, loader);
            Class<?> writerType = Class.forName("cc.jumpkick.plugin.ProtocolWriter", false, loader);
            Class<?> manifestType = Class.forName("cc.jumpkick.plugin.PluginManifest", false, loader);
            Runs runs = new Runs();
            Loaded l = new Loaded(
                    loader,
                    pluginType,
                    pluginType.getMethod("manifest"),
                    manifestType.getMethod("protocolPrefix"),
                    pluginType.getMethod("run", List.class, writerType),
                    writerType.getConstructor(PrintStream.class, String.class),
                    runs);
            ChildEnv.unclaimed(loader, runs::unclaimed);
            routeTransfers(loader);
            routeLogins(loader);
            return l;
        } catch (ReflectiveOperationException e) {
            throw new IOException("plugin " + id + " cannot run in the pack host: " + e, e);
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
     * The plugin's copy of {@code StepLogins} asks the run on the asking thread for its step's
     * logins ({@link #LOGINS}): handed in this JVM's memory, never through the spec file. A plugin
     * built against an SDK without the class takes no login.
     */
    private static void routeLogins(ClassLoader loader) throws ReflectiveOperationException {
        Class<?> logins;
        try {
            logins = Class.forName("cc.jumpkick.plugin.protocol.StepLogins", true, loader);
        } catch (ClassNotFoundException older) {
            return;
        }
        BiFunction<String, String, String @Nullable []> source =
                (id, url) -> LOGINS.isBound() ? LOGINS.get().get(id + "\n" + url) : null;
        logins.getMethod("install", BiFunction.class).invoke(null, source);
    }

    /**
     * The plugin's own class loader: its jars over the platform loader, so it has its own copy of
     * jk's classes, but {@link ChildEnv} is this JVM's, so the processes it starts are the step's.
     * No class it defines can end this JVM: each call to {@code System.exit}, {@code Runtime.exit} or
     * {@code Runtime.halt} in a class's code is rewritten as it is defined to throw instead ({@link
     * NoExit}), so a plugin's fork entry point that is loaded here (for its name) or a slip in its
     * step code fails the step, never the host and every compile in it. The {@code
     * in-host-plugins-never-exit} guard keeps such calls out of the plugins' sources to begin with.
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

        @Override
        protected Class<?> findClass(String name) throws ClassNotFoundException {
            String path = name.replace('.', '/') + ".class";
            URL url = findResource(path);
            if (url == null) throw new ClassNotFoundException(name);
            byte[] bytes;
            try (InputStream in = url.openStream()) {
                bytes = in.readAllBytes();
            } catch (IOException e) {
                throw new ClassNotFoundException(name, e);
            }
            byte[] safe;
            try {
                safe = NoExit.rewrite(bytes, this);
            } catch (RuntimeException e) {
                throw new ClassNotFoundException(name + ": " + e.getMessage(), e);
            }
            // Nothing to change: defined as any URLClassLoader defines it, its package and code source.
            if (safe == null) return super.findClass(name);
            int dot = name.lastIndexOf('.');
            if (dot > 0 && getDefinedPackage(name.substring(0, dot)) == null) {
                try {
                    definePackage(name.substring(0, dot), null, null, null, null, null, null, null);
                } catch (IllegalArgumentException already) {
                    // defined meanwhile
                }
            }
            return defineClass(name, safe, 0, safe.length, new CodeSource(jarOf(url), (CodeSigner[]) null));
        }

        /** The jar (or directory) a class resource {@code url} lies in. */
        private static URL jarOf(URL url) throws ClassNotFoundException {
            try {
                URLConnection c = url.openConnection();
                if (c instanceof JarURLConnection j) return j.getJarFileURL();
                return url;
            } catch (IOException e) {
                throw new ClassNotFoundException(url.toString(), e);
            }
        }
    }

    /**
     * The rewrite {@link PluginLoader} applies: every {@code invokestatic System.exit(int)}, {@code
     * invokevirtual Runtime.exit(int)} and {@code Runtime.halt(int)} becomes a throw of an {@link
     * Error} saying so, its operands popped. A class that names one in a method handle ({@code
     * System::exit}) cannot be rewritten in place and is refused. Reflection is not covered; jk's
     * own plugins use none for this, and the guard checks their sources.
     */
    static final class NoExit {
        private static final ClassDesc ERROR = ClassDesc.of("java.lang.Error");
        private static final MethodTypeDesc ERROR_INIT =
                MethodTypeDesc.of(ConstantDescs.CD_void, ConstantDescs.CD_String);

        private NoExit() {}

        /** Whether {@code owner.name desc} is one of the calls that end the JVM. */
        static boolean exits(String owner, String name, String desc) {
            if (!desc.equals("(I)V")) return false;
            return owner.equals("java/lang/System") && name.equals("exit")
                    || owner.equals("java/lang/Runtime") && (name.equals("exit") || name.equals("halt"));
        }

        /** {@code bytes} with every call that ends the JVM made a throw; null when it makes none. */
        static byte @Nullable [] rewrite(byte[] bytes, ClassLoader resources) {
            ClassModel cm = ClassFile.of().parse(bytes);
            boolean hit = false;
            for (PoolEntry e : cm.constantPool()) {
                if (e instanceof MethodHandleEntry h
                        && exits(
                                h.reference().owner().asInternalName(),
                                h.reference().name().stringValue(),
                                h.reference().type().stringValue())) {
                    throw new IllegalStateException(cm.thisClass().asInternalName()
                            + " holds a method handle to a call that ends the JVM; it may not load in the pack host");
                }
                if (e instanceof MethodRefEntry m
                        && exits(
                                m.owner().asInternalName(),
                                m.name().stringValue(),
                                m.type().stringValue())) {
                    hit = true;
                }
            }
            if (!hit) return null;
            String where = cm.thisClass().asInternalName().replace('/', '.');
            // A new constant pool: the rewritten class names no call that ends the JVM at all.
            ClassFile cf = ClassFile.of(
                    ClassFile.ConstantPoolSharingOption.NEW_POOL,
                    ClassFile.ClassHierarchyResolverOption.of(ClassHierarchyResolver.ofResourceParsing(resources)
                            .orElse(ClassHierarchyResolver.defaultResolver())));
            return cf.transformClass(cm, ClassTransform.transformingMethodBodies((cob, coe) -> {
                if (coe instanceof InvokeInstruction i
                        && exits(
                                i.owner().asInternalName(),
                                i.name().stringValue(),
                                i.type().stringValue())) {
                    cob.pop();
                    if (i.opcode() != Opcode.INVOKESTATIC) cob.pop();
                    cob.new_(ERROR)
                            .dup()
                            .ldc(i.owner().asInternalName().substring("java/lang/".length()) + "."
                                    + i.name().stringValue() + " in " + where
                                    + " refused: a plugin in the pack host may not end it")
                            .invokespecial(ERROR, ConstantDescs.INIT_NAME, ERROR_INIT)
                            .athrow();
                } else {
                    cob.with(coe);
                }
            }));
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
