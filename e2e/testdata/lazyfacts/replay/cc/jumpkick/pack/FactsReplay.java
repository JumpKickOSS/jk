// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.java.compiler.BenchRefs;
import cc.jumpkick.jsonl.MiniJson;
import com.sun.source.util.JavacTask;
import java.io.IOException;
import java.lang.management.ManagementFactory;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import javax.tools.DiagnosticCollector;
import javax.tools.JavaCompiler;
import javax.tools.JavaFileObject;
import javax.tools.StandardJavaFileManager;
import javax.tools.StandardLocation;
import javax.tools.ToolProvider;

/**
 * A measurement aid for docs/spikes/lazy-graph-facts.md (TestLazyFactsSpike), never shipped: runs
 * the javac tasks a build's compile worker made (recorded by jkbench.Agent) again, each with the
 * worker's graph-fact listener, in one of three modes, and prints what the whole pass cost.
 *
 * <ul>
 *   <li>{@code full}: the compile as the build ran it (parse, process, attribute, flow, desugar,
 *       generate, write classes), with facts: today's by-product.
 *   <li>{@code analyze}: parse, annotation processing, attribute and flow only ({@code
 *       JavacTask.analyze()}), javac plugins kept (Error Prone, NullAway): no class written.
 *   <li>{@code bare}: {@code analyze} without the javac plugins ({@code -Xplugin:} options): a
 *       facts-only pass needs no checker.
 * </ul>
 *
 * <p>Every task reads its siblings' classes from the built tree, as the recorded classpath names
 * them, so the tasks have no order among them and run on {@code threads} threads at once.
 *
 * <p>Usage: {@code FactsReplay <mode> <threads> <captures.jsonl> <scratch dir> <tree root>}. Output:
 * one line {@code mode=… tasks=… failed=… wall_ms=… cpu_ms=… hwm_mib=… facts_bytes=…}, and the facts
 * of task i in {@code <scratch>/facts/<i>.jsonl}.
 */
public final class FactsReplay {
    private FactsReplay() {}

    public static void main(String[] args) throws Exception {
        String mode = args[0];
        int threads = Integer.parseInt(args[1]);
        List<String> lines = Files.readAllLines(Path.of(args[2]), StandardCharsets.UTF_8);
        Path scratch = Path.of(args[3]);
        Path tree = Path.of(args[4]).toAbsolutePath().normalize();
        Files.createDirectories(scratch.resolve("facts"));
        AtomicInteger failed = new AtomicInteger();
        AtomicLong factBytes = new AtomicLong();
        AtomicInteger sources = new AtomicInteger();
        ExecutorService pool = Executors.newFixedThreadPool(threads, r -> {
            Thread t = new Thread(null, r, "replay", 8L << 20);
            t.setDaemon(true);
            return t;
        });
        com.sun.management.OperatingSystemMXBean os =
                (com.sun.management.OperatingSystemMXBean) ManagementFactory.getOperatingSystemMXBean();
        long cpu0 = os.getProcessCpuTime();
        long t0 = System.nanoTime();
        List<Future<?>> fs = new ArrayList<>();
        for (int i = 0; i < lines.size(); i++) {
            int n = i;
            String line = lines.get(i);
            if (line.isBlank()) continue;
            fs.add(pool.submit(() -> {
                try {
                    long b = run(mode, n, line, scratch, tree, sources);
                    if (b < 0) failed.incrementAndGet();
                    else factBytes.addAndGet(b);
                } catch (Throwable e) {
                    failed.incrementAndGet();
                    System.err.println("task " + n + ": " + e);
                }
                return null;
            }));
        }
        for (Future<?> f : fs) f.get();
        long wall = (System.nanoTime() - t0) / 1_000_000;
        long cpu = (os.getProcessCpuTime() - cpu0) / 1_000_000;
        System.out.printf(
                "mode=%s threads=%d tasks=%d sources=%d failed=%d wall_ms=%d cpu_ms=%d hwm_mib=%d facts_bytes=%d%n",
                mode, threads, fs.size(), sources.get(), failed.get(), wall, cpu, hwmMiB(), factBytes.get());
    }

    /** One recorded task in mode: the bytes of facts it wrote, or -1 when javac reported an error. */
    @SuppressWarnings("unchecked")
    static long run(String mode, int n, String line, Path scratch, Path tree, AtomicInteger counted) throws IOException {
        Map<String, Object> rec = (Map<String, Object>) MiniJson.parse(line);
        List<String> recorded = new ArrayList<>();
        for (Object o : (List<Object>) rec.get("options")) recorded.add(String.valueOf(o));
        List<Path> sources = new ArrayList<>();
        for (Object o : (List<Object>) rec.get("sources")) sources.add(Path.of(String.valueOf(o)));
        if (sources.isEmpty()) return 0;
        counted.addAndGet(sources.size());
        Path classes = scratch.resolve("classes").resolve(Integer.toString(n));
        Path generated = scratch.resolve("generated").resolve(Integer.toString(n));
        Files.createDirectories(classes);
        Files.createDirectories(generated);
        List<String> options = new ArrayList<>();
        List<Path> libraries = new ArrayList<>();
        for (int i = 0; i < recorded.size(); i++) {
            String o = recorded.get(i);
            if ((o.equals("-d") || o.equals("-s") || o.equals("-h")) && i + 1 < recorded.size()) {
                i++; // the build's outputs: this pass writes under scratch
                if (o.equals("-s")) {
                    options.add("-s");
                    options.add(generated.toString());
                }
                continue;
            }
            if (mode.equals("bare") && o.startsWith("-Xplugin:")) continue;
            if ((o.equals("-classpath") || o.equals("-cp") || o.equals("--class-path")) && i + 1 < recorded.size()) {
                for (String e : recorded.get(i + 1).split(java.io.File.pathSeparator)) {
                    Path p = Path.of(e).toAbsolutePath().normalize();
                    if (e.endsWith(".jar") && !p.startsWith(tree)) libraries.add(p);
                }
            }
            options.add(o);
        }
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        DiagnosticCollector<JavaFileObject> diags = new DiagnosticCollector<>();
        try (StandardJavaFileManager fm = javac.getStandardFileManager(diags, null, StandardCharsets.UTF_8)) {
            fm.setLocationFromPaths(StandardLocation.CLASS_OUTPUT, List.of(classes));
            if (!options.contains("-s")) fm.setLocationFromPaths(StandardLocation.SOURCE_OUTPUT, List.of(generated));
            Iterable<? extends JavaFileObject> units = fm.getJavaFileObjectsFromPaths(sources);
            JavacTask task = (JavacTask) javac.getTask(null, fm, diags, options, null, units);
            GraphFacts.Collected c = GraphFacts.begin(classes, memberDir(sources.getFirst()), libraries);
            try {
                task.addTaskListener(BenchRefs.listener(task, GraphFacts.INSTANCE.open(task, classes)));
                boolean ok;
                if (mode.equals("full")) {
                    ok = task.call();
                } else {
                    task.analyze();
                    ok = diags.getDiagnostics().stream().noneMatch(d -> d.getKind() == javax.tools.Diagnostic.Kind.ERROR);
                }
                if (!ok) {
                    for (var d : diags.getDiagnostics()) {
                        if (d.getKind() == javax.tools.Diagnostic.Kind.ERROR) {
                            System.err.println("task " + n + ": " + d.getMessage(null));
                            break;
                        }
                    }
                    return -1;
                }
                Path out = scratch.resolve("facts").resolve(n + ".jsonl");
                GraphFacts.write(c, sources, null, out);
                return Files.size(out);
            } finally {
                GraphFacts.end(classes);
            }
        }
    }

    /** The member directory a source lives in: the path before its {@code src} segment. */
    static Path memberDir(Path source) {
        Path p = source.toAbsolutePath().normalize();
        for (Path d = p.getParent(); d != null; d = d.getParent()) {
            Path name = d.getFileName();
            if (name != null && name.toString().equals("src") && d.getParent() != null) return d.getParent();
        }
        return p.getParent();
    }

    static long hwmMiB() throws IOException {
        for (String l : Files.readAllLines(Path.of("/proc/self/status"))) {
            if (l.startsWith("VmHWM:")) return Long.parseLong(l.replaceAll("[^0-9]", "")) >> 10;
        }
        return -1;
    }
}
