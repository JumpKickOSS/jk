// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.command.toolchain;

import cc.jumpkick.cli.api.CliOutput;
import cc.jumpkick.cli.api.CliPaths;
import cc.jumpkick.cli.api.GlobalOptions;
import cc.jumpkick.cli.run.JsonlShape;
import cc.jumpkick.cli.tui.CommandWedge;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.model.command.Arity;
import cc.jumpkick.model.command.CliCommand;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.model.command.GroupCommand;
import cc.jumpkick.model.command.Invocation;
import cc.jumpkick.model.command.MachineOutput;
import cc.jumpkick.model.command.Opt;
import cc.jumpkick.model.command.Param;
import cc.jumpkick.tool.TrustedPlugins;
import cc.jumpkick.tool.TrustedSources;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;

/**
 * {@code jk trust} — manage URL prefixes allowed for {@code jk tool run|install} (matched at a
 * path-segment boundary, see {@link TrustedSources}; store at {@code
 * $JK_STATE_DIR/trusted-sources.toml}).
 */
public final class TrustCommand extends GroupCommand {

    @Override
    public String name() {
        return "trust";
    }

    @Override
    public String description() {
        return "Manage trusted sources for running remote code";
    }

    @Override
    public List<CliCommand> subcommands() {
        return List.of(new AddCmd(), new PluginCmd(), new ListCmd(), new RemoveCmd(), new ImportCmd());
    }

    private static Path stateDir(Invocation in) {
        return in.value("state-dir").map(CliPaths::abs).orElseGet(JkDirs::state);
    }

    private static Opt stateDirOpt() {
        return Opt.value("<dir>", "Override the jk state directory.", "--state-dir")
                .hide();
    }

    /**
     * One {@code trust} row: {@code action} add, remove or import, {@code kind} source or plugin,
     * and whether the trusted list changed.
     */
    static void trustRow(String action, String kind, String value, boolean changed) {
        JsonlShape.row("trust", trustFields(action, kind, value, changed));
    }

    public static Consumer<JsonFields> trustFields(String action, String kind, String value, boolean changed) {
        return f -> f.string("action", action)
                .string("kind", kind)
                .string("value", value)
                .bool("changed", changed);
    }

    static final class AddCmd implements CliCommand {
        @Override
        public String name() {
            return "add";
        }

        @Override
        public String description() {
            return "Trust a URL prefix (e.g. https://github.com/acme/)";
        }

        @Override
        public List<Opt> options() {
            return List.of(stateDirOpt());
        }

        @Override
        public List<Param> parameters() {
            return List.of(Param.of("prefix", Arity.ONE, "URL prefix to trust."));
        }

        @Override
        public MachineOutput machineOutput() {
            return MachineOutput.JSONL;
        }

        @Override
        public int run(Invocation in) throws IOException {
            String prefix;
            try {
                prefix = TrustedSources.canonicalPrefix(in.positionals().get(0));
            } catch (IllegalArgumentException e) {
                CommandWedge.printFail("Trust", "not a URL prefix — " + e.getMessage());
                return Exit.USAGE;
            }
            boolean added = TrustedSources.load(stateDir(in)).add(prefix);
            if (GlobalOptions.from(in).outputIsJson()) {
                trustRow("add", "source", prefix, added);
            } else {
                if (added) CommandWedge.printOk("Trust", "Trusted " + prefix);
                else CommandWedge.printOk("Trust", prefix + " is already trusted");
            }
            return 0;
        }
    }

    static final class PluginCmd implements CliCommand {
        @Override
        public String name() {
            return "plugin";
        }

        @Override
        public String description() {
            return "Trust a plugin (group:artifact, group:, or sha256:<hex>)";
        }

        @Override
        public List<Opt> options() {
            return List.of(stateDirOpt());
        }

        @Override
        public List<Param> parameters() {
            // Held under HelpWidthTest's 78-column budget beside the parameter name.
            return List.of(Param.of("digest", Arity.ONE, "sha256:<hex> of the plugin's jar, from its [plugins] row."));
        }

        /** A path pin is trusted by its bytes, so the alias the manifest gives it is not a key. */
        static final String PATH_ALIAS_REFUSAL =
                "a path plugin is trusted by its bytes: jk trust plugin sha256:<hex> from its [plugins] row";

        @Override
        public MachineOutput machineOutput() {
            return MachineOutput.JSONL;
        }

        @Override
        public int run(Invocation in) throws IOException {
            String coordinate = in.positionals().get(0);
            if (coordinate.startsWith("path:")) {
                CommandWedge.printFail("Trust", PATH_ALIAS_REFUSAL);
                return Exit.USAGE;
            }
            if (!coordinate.regionMatches(true, 0, "sha256:", 0, 7)) {
                CommandWedge.printFail(
                        "Trust",
                        "a plugin is trusted by its jar's bytes, never by a name or a group: jk trust plugin"
                                + " sha256:<hex> from its [plugins] row, got: " + coordinate);
                return Exit.USAGE;
            }
            String hex = coordinate.substring(7).trim();
            if (hex.length() != 64 || !hex.chars().allMatch(c -> Character.digit(c, 16) >= 0)) {
                CommandWedge.printFail("Trust", "expected sha256:<64 hex chars>, got: " + coordinate);
                return Exit.USAGE;
            }
            boolean added = TrustedPlugins.load(stateDir(in)).add(coordinate);
            if (GlobalOptions.from(in).outputIsJson()) {
                trustRow("add", "plugin", coordinate, added);
            } else {
                CommandWedge.printOk(
                        "Trust",
                        added
                                ? "Trusted plugin " + coordinate + "; its build code may now run"
                                : coordinate + " is already trusted");
            }
            return 0;
        }
    }

    static final class ListCmd implements CliCommand {
        @Override
        public String name() {
            return "list";
        }

        @Override
        public String description() {
            return "List trusted URL prefixes";
        }

        @Override
        public List<Opt> options() {
            return List.of(stateDirOpt());
        }

        @Override
        public MachineOutput machineOutput() {
            return MachineOutput.JSONL;
        }

        @Override
        public int run(Invocation in) throws IOException {
            List<String> prefixes = TrustedSources.load(stateDir(in)).list();
            List<String> plugins = TrustedPlugins.load(stateDir(in)).list();
            if (GlobalOptions.from(in).outputIsJson()) {
                for (String p : prefixes)
                    JsonlShape.row("trusted", f -> f.string("kind", "source").string("value", p));
                for (String p : plugins)
                    JsonlShape.row("trusted", f -> f.string("kind", "plugin").string("value", p));
                return 0;
            }
            if (prefixes.isEmpty() && plugins.isEmpty()) {
                CliOutput.out("No trusted sources. Add one with `jk trust add <url-prefix>`"
                        + " or `jk trust plugin sha256:<hex>`.");
            } else {
                for (String p : prefixes) CliOutput.out(p);
                for (String p : plugins) CliOutput.out("plugin " + p);
            }
            return 0;
        }
    }

    static final class RemoveCmd implements CliCommand {
        @Override
        public String name() {
            return "remove";
        }

        @Override
        public String description() {
            return "Stop trusting a URL prefix";
        }

        @Override
        public List<Opt> options() {
            return List.of(stateDirOpt());
        }

        @Override
        public List<Param> parameters() {
            return List.of(Param.of("prefix", Arity.ONE, "URL prefix to remove."));
        }

        @Override
        public MachineOutput machineOutput() {
            return MachineOutput.JSONL;
        }

        @Override
        public int run(Invocation in) throws IOException {
            String prefix = in.positionals().get(0);
            boolean source = TrustedSources.load(stateDir(in)).remove(prefix);
            boolean removed = source || TrustedPlugins.load(stateDir(in)).remove(prefix);
            if (!removed) {
                CommandWedge.printFail("Trust", "not in the trusted list: " + prefix);
                return Exit.USAGE;
            }
            if (GlobalOptions.from(in).outputIsJson()) {
                trustRow("remove", source ? "source" : "plugin", prefix, true);
            } else {
                CommandWedge.printOk("Trust", "Removed " + prefix);
            }
            return 0;
        }
    }

    static final class ImportCmd implements CliCommand {
        @Override
        public String name() {
            return "import";
        }

        @Override
        public String description() {
            return "Import trusted sources from JBang (~/.jbang/trusted-sources.json)";
        }

        @Override
        public List<Opt> options() {
            return List.of(
                    Opt.flag("Import from JBang's trusted-sources.json.", "-b", "--jbang"),
                    Opt.value("<file>", "Override the file to import (for tests).", "--file")
                            .hide(),
                    stateDirOpt());
        }

        @Override
        public MachineOutput machineOutput() {
            return MachineOutput.JSONL;
        }

        @Override
        public int run(Invocation in) throws IOException {
            if (!in.isSet("jbang") && in.value("file").isEmpty()) {
                CommandWedge.printFail("Trust", "pass --jbang to import JBang's trusted sources.");
                return Exit.USAGE;
            }
            Path source = in.value("file")
                    .map(CliPaths::abs)
                    .orElseGet(() -> Path.of(System.getProperty("user.home"), ".jbang", "trusted-sources.json"));
            if (!Files.isRegularFile(source)) {
                CommandWedge.printFail("Trust", source + " not found.");
                return Exit.NO_INPUT;
            }
            List<String> imported = TrustedSources.parseJBang(Files.readString(source));
            TrustedSources store = TrustedSources.load(stateDir(in));
            int added = 0;
            List<String> skipped = new ArrayList<>();
            boolean json = GlobalOptions.from(in).outputIsJson();
            for (String p : imported) {
                try {
                    boolean changed = store.add(p);
                    if (changed) added++;
                    if (json) trustRow("import", "source", p, changed);
                } catch (IllegalArgumentException notAPrefix) {
                    skipped.add(p);
                    if (json) CliOutput.err("  skipped " + p + ": not a URL prefix");
                }
            }
            if (!json) {
                CommandWedge.printOk(
                        "Trust", "Imported " + added + " trusted source" + (added == 1 ? "" : "s") + " from " + source);
                for (String p : skipped) CliOutput.err("  skipped " + p + ": not a URL prefix");
            }
            return 0;
        }
    }
}
