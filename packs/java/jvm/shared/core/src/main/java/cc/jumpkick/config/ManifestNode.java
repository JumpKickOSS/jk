// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.TomlTableReader.optionalString;
import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import cc.jumpkick.model.NodeTable;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/** The {@code [java.node]} table of {@code jk.toml}. */
final class ManifestNode {

    static final String TABLE = "node";

    static final List<String> KEYS = List.of(
            "version",
            "workspace",
            "package-manager",
            "framework",
            "install",
            "build",
            "test",
            "dev",
            "start",
            "out",
            "classpath-root",
            "webapp-root",
            "env-prefixes",
            "dev-port",
            "dir",
            "inputs",
            "skip",
            "steps",
            "exports");

    static final List<String> STEP_KEYS =
            List.of("name", "run", "npx", "exec", "before", "tier", "inputs", "outputs", "allow-unlocked");

    static final List<String> PACKAGE_MANAGERS = List.of("npm", "pnpm", "yarn", "bun");

    static final List<String> FRAMEWORKS = List.of(
            "vite",
            "next",
            "angular",
            "nuxt",
            "sveltekit",
            "astro",
            "solid-start",
            "tanstack-start",
            "react-router",
            "plain");

    private ManifestNode() {}

    /** {@code [java.node]} as written; empty when the table is absent. */
    static Optional<NodeTable> parse(TomlTable java) {
        if (java.contains(TABLE) && !java.isTable(TABLE)) {
            return Optional.empty();
        }
        TomlTable t = java.getTable(TABLE);
        if (t == null) return Optional.empty();
        rejectUnknownKeys(t, KEYS, "[java.node]");
        // node = { workspace = true } and [java.node] version = … are the toolchain alone, not a table of settings.
        if (onlyToolchain(t)) return Optional.empty();
        String pm = string(t, "package-manager");
        if (pm != null && !PACKAGE_MANAGERS.contains(pm)) {
            throw new JkBuildParseException("[java.node] package-manager must be one of "
                    + String.join(", ", PACKAGE_MANAGERS) + ", got \"" + pm + "\"");
        }
        String framework = string(t, "framework");
        if (framework != null && !FRAMEWORKS.contains(framework)) {
            throw new JkBuildParseException("[java.node] framework must be one of " + String.join(", ", FRAMEWORKS)
                    + ", got \"" + framework + "\"");
        }
        Integer devPort = null;
        if (t.contains("dev-port")) {
            if (!(t.get("dev-port") instanceof Long port) || port < 1 || port > 65535) {
                throw new JkBuildParseException("[java.node] dev-port must be a port number, e.g. 5173");
            }
            devPort = port.intValue();
        }
        Boolean skip = t.contains("skip") ? t.get("skip") instanceof Boolean b ? b : null : Boolean.FALSE;
        if (skip == null) throw new JkBuildParseException("[java.node] skip must be true or false");
        return Optional.of(new NodeTable(
                pm,
                framework,
                string(t, "install"),
                build(t),
                string(t, "test"),
                string(t, "dev"),
                string(t, "start"),
                climbingPath(t, "out", "[java.node] out"),
                string(t, "classpath-root"),
                string(t, "webapp-root"),
                t.contains("env-prefixes")
                        ? JkBuildParser.optionalStringList(t, "env-prefixes", "java.node.env-prefixes")
                        : null,
                devPort,
                nodeDir(t),
                skip,
                steps(t),
                exports(t),
                inputs(t)));
    }

    private static boolean onlyToolchain(TomlTable t) {
        for (String key : t.keySet()) {
            if (!key.equals("version") && !key.equals("workspace")) return false;
        }
        return true;
    }

    /** {@code build}: a script name, or an inline table naming one of {@code run}, {@code npx}, {@code exec}. */
    private static NodeTable.@Nullable Command build(TomlTable t) {
        if (!t.contains("build")) return null;
        Object raw = t.get("build");
        if (raw instanceof String script) return NodeTable.Command.run(script);
        if (raw instanceof TomlTable inline) {
            rejectUnknownKeys(inline, List.of("run", "npx", "exec"), "[java.node] build");
            return command(inline, "[java.node] build");
        }
        throw new JkBuildParseException("[java.node] build must be a script name or { npx = \"…\" }");
    }

    private static NodeTable.Command command(TomlTable t, String where) {
        NodeTable.Command found = null;
        for (NodeTable.Command.Kind kind : NodeTable.Command.Kind.values()) {
            String value = optionalString(t, kind.key(), where + "." + kind.key());
            if (value == null) continue;
            if (found != null) {
                throw new JkBuildParseException(where + " names more than one of run, npx, exec — keep one");
            }
            if (value.isBlank()) throw new JkBuildParseException(where + "." + kind.key() + " is empty");
            found = new NodeTable.Command(kind, value);
        }
        if (found == null) throw new JkBuildParseException(where + " needs one of run, npx or exec");
        return found;
    }

    private static List<NodeTable.Step> steps(TomlTable t) {
        if (!t.contains("steps")) return List.of();
        if (!(t.get("steps") instanceof TomlArray arr) || !(arr.isEmpty() || arr.get(0) instanceof TomlTable)) {
            throw new JkBuildParseException("[java.node] steps is a list of [[java.node.steps]] tables");
        }
        List<NodeTable.Step> out = new ArrayList<>();
        Set<String> names = new HashSet<>();
        for (int i = 0; i < arr.size(); i++) {
            String where = "[[java.node.steps]] #" + (i + 1);
            if (!(arr.get(i) instanceof TomlTable s)) throw new JkBuildParseException(where + " must be a table");
            rejectUnknownKeys(s, STEP_KEYS, where);
            String name = optionalString(s, "name", where + ".name");
            if (name == null || name.isBlank()) throw new JkBuildParseException(where + " needs a name");
            if (!names.add(name))
                throw new JkBuildParseException("[[java.node.steps]] name `" + name + "` is used twice");
            where = "[[java.node.steps]] `" + name + "`";
            Boolean allow =
                    s.contains("allow-unlocked") ? s.get("allow-unlocked") instanceof Boolean b ? b : null : false;
            if (allow == null) throw new JkBuildParseException(where + " allow-unlocked must be true or false");
            out.add(new NodeTable.Step(
                    name,
                    command(s, where),
                    choice(s, "before", where, NodeTable.Before.class, NodeTable.Before.BUILD),
                    choice(s, "tier", where, NodeTable.Tier.class, NodeTable.Tier.BUILD),
                    JkBuildParser.optionalStringList(s, "inputs", "java.node.steps." + name + ".inputs"),
                    JkBuildParser.optionalStringList(s, "outputs", "java.node.steps." + name + ".outputs"),
                    allow));
        }
        return out;
    }

    private static Map<String, String> exports(TomlTable t) {
        if (!t.contains("exports")) return Map.of();
        if (!(t.get("exports") instanceof TomlTable ex)) {
            throw new JkBuildParseException("[java.node] exports is a table of name = \"path\"");
        }
        Map<String, String> out = new LinkedHashMap<>();
        for (String name : ex.keySet()) {
            String path = relativePath(ex, name, "[java.node] exports." + name);
            if (path == null) throw new JkBuildParseException("[java.node] exports." + name + " must be a path");
            out.put(name, path);
        }
        return out;
    }

    private static <E extends Enum<E>> E choice(TomlTable t, String key, String where, Class<E> type, E fallback) {
        String raw = optionalString(t, key, where + "." + key);
        if (raw == null) return fallback;
        try {
            return Enum.valueOf(type, raw.toUpperCase(Locale.ROOT));
        } catch (IllegalArgumentException e) {
            List<String> names = new ArrayList<>();
            for (E c : type.getEnumConstants()) names.add(c.name().toLowerCase(Locale.ROOT));
            throw new JkBuildParseException(
                    where + " " + key + " must be one of " + String.join(", ", names) + ", got \"" + raw + "\"");
        }
    }

    private static @Nullable String relativePath(TomlTable t, String key, String where) {
        String path = optionalString(t, key, where);
        if (path != null && (path.isBlank() || path.startsWith("/") || path.contains(".."))) {
            throw new JkBuildParseException(where + " must be a path inside the module, got \"" + path + "\"");
        }
        return path;
    }

    /**
     * {@code [java.node] dir}: relative, and it may climb out of the module (a front end at a workspace
     * root that one module builds); {@link cc.jumpkick.layout.NodeShape#check} keeps it inside the
     * workspace.
     */
    private static @Nullable String nodeDir(TomlTable t) {
        return climbingPath(t, "dir", "[java.node] dir");
    }

    /** A relative path that may climb with {@code ..}; {@link cc.jumpkick.layout.NodeShape#check} bounds where it lands. */
    private static @Nullable String climbingPath(TomlTable t, String key, String where) {
        String path = optionalString(t, key, where);
        if (path != null && (path.isBlank() || path.startsWith("/"))) {
            throw new JkBuildParseException(where + " must be a relative path, got \"" + path + "\"");
        }
        return path;
    }

    /** {@code [java.node] inputs}: what the build and tests read, relative to the node build's directory. */
    private static List<String> inputs(TomlTable t) {
        List<String> inputs = JkBuildParser.optionalStringList(t, "inputs", "java.node.inputs");
        for (String in : inputs) {
            if (in.isBlank() || in.startsWith("/")) {
                throw new JkBuildParseException(
                        "[java.node] inputs must be relative paths or globs, got \"" + in + "\"");
            }
        }
        return inputs;
    }

    private static @Nullable String string(TomlTable t, String key) {
        return optionalString(t, key, "[java.node] " + key);
    }
}
