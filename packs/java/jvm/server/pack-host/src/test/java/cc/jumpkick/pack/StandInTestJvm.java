// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.process.CommandChannel;
import java.io.BufferedReader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;

/**
 * What {@link CaseRunJvmTest} runs as the test JDK's {@code java}: it speaks the test runner's
 * protocol and ends as the file {@code mode} says. It lists the classes {@code a.OneTest} and {@code
 * a.TwoTest}, and logs each start in {@code starts}, both in the directory {@code -Dstand.in} names.
 */
final class StandInTestJvm {

    private static final String PREFIX = "##JKT:";

    private StandInTestJvm() {}

    public static void main(String[] args) throws Exception {
        Path dir = Path.of(System.getProperty("stand.in"));
        String mode = Files.readString(dir.resolve("mode"));
        Path log = dir.resolve("starts");
        boolean lists = Files.readString(Path.of(args[0].substring(1))).contains("--list-only");
        Files.writeString(
                log,
                (lists ? "list " : "run ") + ProcessHandle.current().pid() + "\n",
                StandardOpenOption.CREATE,
                StandardOpenOption.APPEND);
        if (lists) {
            if (mode.equals("hang-listing")) Thread.sleep(600_000);
            for (String c : new String[] {"a.OneTest", "a.TwoTest"}) {
                event("{\"event\":\"discovered\",\"class\":\"" + c + "\"}");
            }
            if (!mode.equals("listing-exits")) event("{\"event\":\"returned\",\"exit\":0}");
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
                event("{\"event\":\"ready\"}");
                String line = in.readLine();
                if (line == null || line.equals("DONE")) break;
                String c = line.substring("RUN ".length());
                String id = "[engine:junit-jupiter]/[class:" + c + "]";
                event("{\"event\":\"started\",\"type\":\"TEST\",\"uniqueId\":\"" + id + "/[method:t()]\"}");
                if (mode.equals("metaspace-hang")) {
                    System.out.println("# java.lang.OutOfMemoryError: Metaspace");
                    Thread.sleep(600_000);
                }
                event("{\"event\":\"finished\",\"type\":\"TEST\",\"status\":\"SUCCESSFUL\",\"uniqueId\":\"" + id
                        + "/[method:t()]\"}");
                event("{\"event\":\"finished\",\"type\":\"CONTAINER\",\"status\":\"SUCCESSFUL\",\"uniqueId\":\"" + id
                        + "\"}");
            }
        }
        if (mode.equals("metaspace-at-end")) die("Metaspace");
        if (mode.equals("heap-at-end")) die("Java heap space");
        event("{\"event\":\"returned\",\"exit\":0}");
    }

    private static void die(String what) {
        System.out.println("Terminating due to java.lang.OutOfMemoryError: " + what);
        System.exit(3);
    }

    private static void event(String json) {
        System.out.println(PREFIX + json);
    }
}
