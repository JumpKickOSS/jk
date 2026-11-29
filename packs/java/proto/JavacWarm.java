// PROTOTYPE, measurement only (docs/design/runtime-hosts.md): what a resident compiler JVM gains
// over a fresh one. Compiles the same sources N times in one JVM, one after another, and prints
// each round's wall, the JVM's resident size and its live heap after a collection. Run it fresh
// (N=1) with and without a JEP 514 AOT cache to see what a cache buys a cold start.
//
//   java JavacWarm.java <rounds> <threads> <out dir> <classpath> <processor path|-> <source dir>...
//
// threads > 1 compiles that many copies at once in each round (one JVM serving several compiles,
// as the pack's javac worker does).
import java.io.*;
import java.lang.management.*;
import java.nio.file.*;
import java.util.*;
import java.util.concurrent.*;
import javax.tools.*;

public class JavacWarm {
    public static void main(String[] a) throws Exception {
        long t0 = ProcessHandle.current().info().startInstant().map(i -> i.toEpochMilli()).orElse(System.currentTimeMillis());
        int rounds = Integer.parseInt(a[0]), threads = Integer.parseInt(a[1]);
        Path out = Paths.get(a[2]);
        String cp = a[3], pp = a[4];
        List<File> files = new ArrayList<>();
        for (int i = 5; i < a.length; i++) {
            try (var s = Files.walk(Paths.get(a[i]))) {
                s.filter(p -> p.toString().endsWith(".java")).forEach(p -> files.add(p.toFile()));
            }
        }
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        System.out.printf("jvm start to main: %d ms; %d files%n", System.currentTimeMillis() - t0, files.size());
        ExecutorService pool = Executors.newFixedThreadPool(threads);
        for (int r = 1; r <= rounds; r++) {
            long s = System.nanoTime();
            List<Future<Boolean>> fs = new ArrayList<>();
            for (int k = 0; k < threads; k++) {
                Path dir = out.resolve("r" + r + "t" + k);
                Files.createDirectories(dir);
                fs.add(pool.submit(() -> {
                    List<String> opts = new ArrayList<>(List.of("-d", dir.toString(), "-cp", cp, "-nowarn", "-Xlint:none", "--release", "25"));
                    if (pp.equals("-")) opts.add("-proc:none");
                    else opts.addAll(List.of("-processorpath", pp, "-proc:full"));
                    try (StandardJavaFileManager fm = javac.getStandardFileManager(null, null, null)) {
                        StringWriter w = new StringWriter();
                        boolean ok = javac.getTask(w, fm, null, opts, null, fm.getJavaFileObjectsFromFiles(files)).call();
                        if (!ok) System.out.println(w.toString().lines().limit(6).reduce("", (x, y) -> x + y + "\n"));
                        return ok;
                    }
                }));
            }
            boolean ok = true;
            for (var f : fs) ok &= f.get();
            long ms = (System.nanoTime() - s) / 1_000_000;
            System.gc();
            long live = ManagementFactory.getMemoryMXBean().getHeapMemoryUsage().getUsed() >> 20;
            System.out.printf("round %d: %d ms ok=%b rss %d MiB live heap %d MiB%n", r, ms, ok, rss() >> 20, live);
        }
        pool.shutdown();
        System.out.printf("total since JVM start: %d ms%n", System.currentTimeMillis() - t0);
    }

    static long rss() throws IOException {
        for (String l : Files.readAllLines(Paths.get("/proc/self/status")))
            if (l.startsWith("VmRSS:")) return Long.parseLong(l.replaceAll("\\D", "")) * 1024;
        return 0;
    }
}
