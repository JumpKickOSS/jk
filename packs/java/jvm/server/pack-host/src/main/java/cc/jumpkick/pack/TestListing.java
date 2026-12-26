// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.run.JkThreads;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Future;
import java.util.function.BiConsumer;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The suite's top-level test classes, as one {@code --list-only} JVM of jk's runner lists them
 * before a suite is split. Listing runs the suite's code (static initialisers, a JUnit 3 {@code
 * suite()}, the engines), so the JVM is watched as one that runs tests is ({@link TestWatch}): it
 * ends with the job, and is ended when it hangs.
 *
 * @param classes the classes, null when the JVM failed, or ended before its runner returned
 * @param hung what was stopped and why when the JVM hung, else null
 * @param threads the hung JVM's threads
 */
record TestListing(@Nullable List<String> classes, @Nullable String hung, String threads) {

    /**
     * Run {@code jvm} (of the JDK at {@code javaHome}) and read its listing; {@code started} is told
     * the process, and {@code event} its own reading of the most it held and what the runner warns of.
     */
    static TestListing of(
            ProcessBuilder jvm,
            String prefix,
            TestWatch watch,
            Path javaHome,
            BooleanSupplier cancelled,
            Consumer<Process> started,
            BiConsumer<Long, Map<String, Object>> event)
            throws IOException, InterruptedException {
        List<String> classes = Collections.synchronizedList(new ArrayList<>());
        Process proc = ChildEnv.start(jvm);
        started.accept(proc);
        proc.getOutputStream().close();
        Future<?> err = JkThreads.platform().submit(() -> lines(proc.getErrorStream(), watch, line -> {}));
        Future<?> out = JkThreads.platform()
                .submit(() -> lines(proc.getInputStream(), watch, line -> {
                    if (!line.startsWith(prefix)) return;
                    Map<String, Object> e;
                    try {
                        e = Rpc.asMap(MiniJson.parse(line.substring(prefix.length())));
                    } catch (RuntimeException notAnEvent) {
                        return;
                    }
                    switch (J.str(e, "event", "")) {
                        case "discovered" -> {
                            String c = J.str(e, "class");
                            if (c != null && !c.isBlank()) classes.add(c);
                        }
                        case "peak", "warning" -> event.accept(proc.pid(), e);
                        case "returned" -> watch.returned((int) J.num(e, "exit", 0));
                        default -> {}
                    }
                }));
        int exit = watch.await(proc, javaHome, cancelled);
        OutputDrain.toTheEnd(
                out, () -> watch.hasReturned() || watch.acted() != TestWatch.Acted.NONE || cancelled.getAsBoolean());
        // What the listing prints on its stderr is not kept.
        OutputDrain.toTheEnd(err, () -> true);
        String threads = watch.dump == null ? "" : watch.dump;
        if (watch.acted() == TestWatch.Acted.CUT && !watch.hasReturned()) {
            String hung = "test JVM " + proc.pid() + ", listing the suite's test classes, " + watch.silence();
            return new TestListing(null, hung, threads);
        }
        // Ended after its runner returned: what it listed stands.
        if (watch.acted() != TestWatch.Acted.NONE) exit = watch.returnedExit();
        return new TestListing(exit == 0 && watch.hasReturned() ? List.copyOf(classes) : null, null, threads);
    }

    private static void lines(InputStream in, TestWatch watch, Consumer<String> each) {
        try (BufferedReader r = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
            for (String line; (line = r.readLine()) != null; ) {
                if (!JvmLogLine.is(line)) watch.line();
                each.accept(line);
            }
        } catch (IOException e) {
            // the process ended
        }
    }
}
