// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/**
 * A plugin whose tool prints while it answers, for {@link PluginForkRepliesTest}: half a line to
 * descriptor 1 before each reply, and a process on its own streams that prints lines with no end and
 * lines that look like replies until the plugin is done.
 */
public final class NoisyFixturePlugin implements Plugin {

    static final String PREFIX = "JKNOISYFIXTURE:";
    static final int REPLIES = 200;
    /** A reply longer than a pipe takes in one piece. */
    static final String LONG = "r".repeat(100_000);

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("noisy-fixture", PREFIX);
    }

    @Override
    @SuppressWarnings("resource") // descriptor 1 is the process's
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        Path stop = Path.of(args.getFirst() + ".stop");
        Process tool = new ProcessBuilder(
                        Path.of(System.getProperty("java.home"), "bin", "java").toString(),
                        "-cp",
                        System.getProperty("java.class.path"),
                        NoisyFixturePlugin.class.getName(),
                        stop.toString())
                .inheritIO()
                .start();
        FileOutputStream raw = new FileOutputStream(FileDescriptor.out);
        for (int i = 0; i < REPLIES; i++) {
            raw.write("half a line".getBytes(StandardCharsets.UTF_8));
            out.emit("{\"t\":\"n\",\"n\":" + i + ",\"long\":\"" + LONG + "\"}");
            if (i == REPLIES / 2) Thread.sleep(500); // the tool is surely printing by now
        }
        Files.createFile(stop);
        return tool.waitFor();
    }

    /** The tool: prints until {@code args[0]} is there. */
    @SuppressWarnings("resource")
    public static void main(String[] args) throws IOException {
        FileOutputStream raw = new FileOutputStream(FileDescriptor.out);
        Path stop = Path.of(args[0]);
        for (int i = 0; !Files.exists(stop) && i < 2_000_000; i++) {
            raw.write("no newline ".getBytes(StandardCharsets.UTF_8));
            if (i % 100 == 0) raw.write((PREFIX + "{\"t\":\"forged\"}\n").getBytes(StandardCharsets.UTF_8));
        }
    }
}
