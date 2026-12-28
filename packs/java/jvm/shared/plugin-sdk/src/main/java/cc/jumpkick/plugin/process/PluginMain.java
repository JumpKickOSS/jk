// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.process;

import cc.jumpkick.host.Log;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.Transfers;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.PluginReply;
import cc.jumpkick.plugin.protocol.StepLogins;
import java.io.BufferedReader;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.ServiceLoader;
import java.util.function.UnaryOperator;
import org.jspecify.annotations.Nullable;

/**
 * The one entry point every out-of-process plugin jar declares as its {@code Main-Class}. It owns
 * what every runner would otherwise hand-roll (arg checks, spec read, JSONL escaping, exit codes):
 * this loads the jar's {@link Plugin} via {@link ServiceLoader}, builds the {@link
 * ProtocolWriter} over the file its launcher named ({@link PluginProtocol#REPLIES}), and calls {@link
 * Plugin#run}. Its standard output is the tool's: nothing printed there reaches the protocol.
 *
 * <p>Exit codes come from {@link Exit}, the same vocabulary the engine and CLI use: the plugin's
 * own return value on success; {@link Exit#SOFTWARE} when no plugin can be selected (the jar is
 * built wrong — nothing the user can act on); {@link Exit#FAILURE} when {@code run} throws.
 */
public final class PluginMain {

    private PluginMain() {}

    public static void main(String[] args) {
        // A worker's stdout and stderr are one stream, of which the engine keeps a bounded tail: one line per record,
        // no redaction (a worker holds no
        // declarations), at the same shape the engine log uses.
        Log.install(System.Logger.Level.INFO, UnaryOperator.identity());
        List<Plugin> plugins = new ArrayList<>();
        for (Plugin p : ServiceLoader.load(Plugin.class)) {
            plugins.add(p);
        }
        if (plugins.isEmpty()) {
            Log.error("jk-plugin-host: no cc.jumpkick.plugin.Plugin found on the classpath");
            System.exit(Exit.SOFTWARE);
            return;
        }
        @Nullable Plugin plugin = select(plugins);
        if (plugin == null) {
            System.exit(Exit.SOFTWARE);
            return;
        }

        // The replies go to a file of their own, opened before the plugin runs: a tool that prints
        // half a line, or a process it starts on the same streams, cannot touch one.
        String replies = System.getProperty(PluginProtocol.REPLIES);
        if (replies == null) {
            Log.error("jk-plugin-host: " + PluginProtocol.REPLIES + " is not set: jk starts this program");
            System.exit(Exit.SOFTWARE);
            return;
        }
        PrintStream out;
        try {
            out = new PrintStream(new FileOutputStream(replies, true), false, StandardCharsets.UTF_8);
        } catch (IOException e) {
            Log.error("jk-plugin-host: " + e.getMessage(), e);
            System.exit(Exit.FAILURE);
            return;
        }
        ProtocolWriter writer = new ProtocolWriter(out, "");
        // A download the plugin makes itself, or a JVM it forks makes, reaches the run's board.
        Transfers.install(writer::emit);
        // The logins of the step's repositories, when the worker hands them on standard input.
        try {
            StepLogins.installFromStdinIfAsked();
        } catch (IOException e) {
            Log.error(plugin.manifest().id() + ": " + e.getMessage(), e);
            System.exit(Exit.FAILURE);
            return;
        }

        if (args.length > 0 && PluginProtocol.SERVE.equals(args[0])) {
            int exit;
            // Closing, not try-with-resources: an Error of the serve loop (the heap) is what the
            // worker dies of, whatever the channel's close throws after it.
            try {
                exit = Closing.use(CommandChannel.connect(List.of(args)), commands -> serve(plugin, writer, commands));
            } catch (IOException | IllegalArgumentException e) {
                Log.error(plugin.manifest().id() + ": command channel: " + e.getMessage(), e);
                exit = Exit.FAILURE;
            }
            System.exit(exit);
            return;
        }
        try {
            System.exit(plugin.run(List.of(args), writer));
        } catch (Exception e) {
            Log.error(plugin.manifest().id() + ": " + e.getMessage(), e);
            System.exit(Exit.FAILURE);
        }
    }

    /**
     * The {@link PluginProtocol#SERVE} loop over the engine's {@link CommandChannel}: {@code READY},
     * then one {@code RUN <spec-file>} at a time, each answered {@link PluginReply#exited} with the
     * run's exit code, until {@code DONE}, end of input, or a run after which the plugin is no longer
     * {@linkplain Plugin#reusable reusable}. A run that throws is that run's {@link Exit#FAILURE}; the worker stays up. An
     * {@link Error} is not caught: the worker dies with it, as a one-shot worker would.
     */
    static int serve(Plugin plugin, ProtocolWriter out, BufferedReader in) throws IOException {
        while (true) {
            out.emit(PluginReply.ready());
            String line = in.readLine();
            if (line == null) return Exit.SUCCESS;
            String cmd = line.strip();
            if (cmd.isEmpty()) continue;
            if ("DONE".equals(cmd)) return Exit.SUCCESS;
            if (!cmd.startsWith("RUN ")) {
                out.emit(PluginReply.error("usage", "RUN <spec-file> | DONE, not: " + cmd));
                continue;
            }
            int code;
            try {
                code = plugin.run(List.of(cmd.substring(4).strip()), out);
            } catch (Exception e) {
                Log.error(plugin.manifest().id() + ": " + e.getMessage(), e);
                code = Exit.FAILURE;
            }
            boolean retire = !plugin.reusable();
            out.emit(PluginReply.exited(code, retire));
            if (retire) return Exit.SUCCESS;
        }
    }

    /**
     * Pick the plugin to run. A worker jar bundles exactly one {@link Plugin}, so the common case is
     * unambiguous; the launcher names the one it means in {@code jk.plugin.prefix}, which is honoured
     * when set. Absent the property, exactly one plugin is required. Returns {@code null} (after a
     * diagnostic) when no selection can be made.
     */
    static @Nullable Plugin select(List<Plugin> plugins) {
        // A worker lib dir may carry a sibling plugin jar as a plain dependency (grails ships the
        // spring-boot plugin for its Boot packaging), so ServiceLoader can see both. The engine
        // names the intended plugin by its protocol prefix — stable on both sides of the fork.
        @Nullable String prefix = System.getProperty("jk.plugin.prefix");
        if (prefix != null && !prefix.isBlank()) {
            for (Plugin p : plugins) {
                if (prefix.equals(p.manifest().protocolPrefix())) return p;
            }
            Log.error("jk-plugin-host: no plugin with protocol prefix " + prefix + " among " + classNames(plugins));
            return null;
        }
        if (plugins.size() == 1) return plugins.get(0);
        Log.error("jk-plugin-host: expected exactly one Plugin, found "
                + plugins.size()
                + " "
                + classNames(plugins)
                + " — set -Djk.plugin.prefix to choose");
        return null;
    }

    private static String classNames(List<Plugin> plugins) {
        StringBuilder sb = new StringBuilder("[");
        for (Plugin p : plugins) {
            if (sb.length() > 1) sb.append(", ");
            sb.append(p.getClass().getName());
        }
        return sb.append(']').toString();
    }
}
