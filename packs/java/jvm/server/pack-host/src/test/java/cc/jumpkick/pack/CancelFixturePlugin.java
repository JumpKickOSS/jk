// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;

/**
 * A plugin whose tool sleeps, for {@link InHostCancelTest}: loaded by {@link InHostPlugins} from a
 * jar the test lays down, never from the test's own classpath. Its spec is one line, {@code <mode>
 * <seconds>}; each tool it starts ({@code sh} with two sleeping children) has its pid appended to
 * the spec's {@code .pids} file. {@code tool}: one tool, waited for. {@code again}: a second tool
 * once the first ends. {@code stubborn}: one tool, then a long sleep of the plugin's own.
 */
public final class CancelFixturePlugin implements Plugin {

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("cancel-fixture", "");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        Path spec = Path.of(args.getFirst());
        String[] said = Files.readString(spec, StandardCharsets.UTF_8).strip().split(" ");
        String mode = said[0];
        String seconds = said[1];
        Path pids = Path.of(spec + ".pids");
        int exit = tool(seconds, pids);
        if (mode.equals("again")) exit = tool(seconds, pids);
        if (mode.equals("stubborn")) Thread.sleep(Long.parseLong(seconds) * 1000);
        return exit;
    }

    private static int tool(String seconds, Path pids) throws Exception {
        Process p =
                ChildEnv.start(new ProcessBuilder("sh", "-c", "sleep " + seconds + " & sleep " + seconds + " & wait")
                        .redirectErrorStream(true)
                        .redirectOutput(ProcessBuilder.Redirect.DISCARD));
        Files.writeString(
                pids, p.pid() + "\n", StandardCharsets.UTF_8, StandardOpenOption.CREATE, StandardOpenOption.APPEND);
        return p.waitFor();
    }
}
