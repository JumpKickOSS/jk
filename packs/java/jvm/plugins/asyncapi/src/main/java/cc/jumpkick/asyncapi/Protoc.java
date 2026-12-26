// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.asyncapi;

import cc.jumpkick.host.Executables;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.Unzip;
import java.io.IOException;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;

/**
 * protoc over the Protobuf payloads: the binary staged executable, the well-known types unpacked
 * from the protobuf-java jar as an include root, the Java written into the step's output.
 */
final class Protoc {

    private static final String WELL_KNOWN = "google/protobuf/";

    /** Far past what the payloads of one document take: a protoc that hangs ends the step. */
    private static final Duration DEADLINE = Duration.ofMinutes(5);

    private Protoc() {}

    /** {@code tools} is scratch for the staged binary and the include root; the caller removes it. */
    static void run(Path protoc, Path protobufJava, Path root, List<String> files, Path out, Path tools)
            throws IOException {
        Path staged = Executables.stage(protoc, tools, "protoc");
        Path include = tools.resolve("include");
        Unzip.into(protobufJava, include, name -> name.startsWith(WELL_KNOWN) && name.endsWith(".proto"));
        List<String> command = new ArrayList<>(
                List.of(staged.toString(), "--java_out=" + out, "-I", root.toString(), "-I", include.toString()));
        command.addAll(files);
        Processes.Captured run = Processes.capture(command, DEADLINE);
        if (!run.output().isBlank()) System.err.print(run.output());
        if (run.timedOut()) {
            throw new IllegalStateException("protoc did not finish in " + DEADLINE.toMinutes() + " minutes");
        }
        if (!run.ok()) throw new IllegalStateException("protoc failed (exit " + run.exit() + ")");
    }
}
