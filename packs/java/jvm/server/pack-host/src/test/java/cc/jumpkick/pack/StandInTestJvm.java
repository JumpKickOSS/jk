// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.process.CommandChannel;
import cc.jumpkick.testrunner.EventType;
import cc.jumpkick.testrunner.JsonEventWriter;
import java.io.BufferedReader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;
import java.util.Map;

/**
 * What {@link CaseRunJvmTest} runs as the test JDK's {@code java}: it writes the test runner's
 * events and ends as the file {@code mode} says. It lists the classes {@code a.OneTest} and {@code
 * a.TwoTest}, and logs each start in {@code starts}, both in the directory {@code -Dstand.in} names.
 */
final class StandInTestJvm {

    private static JsonEventWriter results;

    private StandInTestJvm() {}

    public static void main(String[] args) throws Exception {
        Path dir = Path.of(System.getProperty("stand.in"));
        String mode = Files.readString(dir.resolve("mode"));
        Path log = dir.resolve("starts");
        // jk's arguments for the JVM itself come before the argument file, and here to main.
        String file = List.of(args).stream()
                .filter(a -> a.startsWith("@"))
                .findFirst()
                .orElseThrow();
        boolean lists = Files.readString(Path.of(file.substring(1))).contains("--list-only");
        Files.writeString(
                log,
                (lists ? "list " : "run ") + ProcessHandle.current().pid() + "\n",
                StandardOpenOption.CREATE,
                StandardOpenOption.APPEND);
        for (String a : args) {
            if (a.startsWith(JsonEventWriter.RESULTS))
                results = new JsonEventWriter(Path.of(a.substring(JsonEventWriter.RESULTS.length())));
        }
        if (lists) {
            if (mode.equals("hang-listing")) Thread.sleep(600_000);
            for (String c : new String[] {"a.OneTest", "a.TwoTest"}) {
                results.write(EventType.DISCOVERED, Map.of("class", c));
            }
            if (!mode.equals("listing-exits")) results.write(EventType.RETURNED, Map.of("exit", 0));
            return;
        }
        long runs = Files.readAllLines(log).stream()
                .filter(l -> l.startsWith("run "))
                .count();
        if (mode.equals("dies-at-start")) {
            System.err.println("Address already in use");
            System.exit(1);
        }
        if (mode.equals("heap-at-start") && runs == 1) die("Java heap space");
        try (BufferedReader in = CommandChannel.connect(List.of(args))) {
            while (true) {
                results.write(EventType.READY, Map.of());
                String line = in.readLine();
                if (line == null || line.equals("DONE")) break;
                String c = line.substring("RUN ".length());
                String id = "[engine:junit-jupiter]/[class:" + c + "]";
                results.write(EventType.STARTED, Map.of("type", "TEST", "uniqueId", id + "/[method:t()]"));
                if (mode.equals("metaspace-hang")) {
                    System.out.println("# java.lang.OutOfMemoryError: Metaspace");
                    Thread.sleep(600_000);
                }
                // Run again, the end arrives: a rerun would find the class passing.
                boolean again = Files.readAllLines(log).contains("class " + c);
                Files.writeString(log, "class " + c + "\n", StandardOpenOption.APPEND);
                if (!mode.equals("loses-an-end") || again)
                    results.write(
                            EventType.FINISHED,
                            Map.of("type", "TEST", "status", "SUCCESSFUL", "uniqueId", id + "/[method:t()]"));
                results.write(EventType.FINISHED, Map.of("type", "CONTAINER", "status", "SUCCESSFUL", "uniqueId", id));
            }
        }
        if (mode.equals("metaspace-at-end")) die("Metaspace");
        if (mode.equals("heap-at-end")) die("Java heap space");
        results.write(EventType.RETURNED, Map.of("exit", 0));
    }

    private static void die(String what) {
        System.out.println("Terminating due to java.lang.OutOfMemoryError: " + what);
        System.exit(3);
    }
}
