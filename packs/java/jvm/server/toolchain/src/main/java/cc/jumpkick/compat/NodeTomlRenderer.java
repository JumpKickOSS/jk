// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.EnvConfig;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.NodeTable;
import cc.jumpkick.model.ToolchainSpec;
import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.jspecify.annotations.Nullable;

/**
 * The node toolchain, the node table and {@code [env]} as {@link JkBuildRenderer} writes them. In a
 * JVM module the node build is the JVM pack's: {@code [java] node = "…"} when there are no other
 * settings, else {@code [java.node]}, which then carries the version itself. A front end's is the
 * node pack's {@code [java.node]}, with the toolchain as its {@code version}.
 */
final class NodeTomlRenderer {

    private NodeTomlRenderer() {}

    /** {@code node = "…"} among the {@code [java]} keys, when the module has no node settings. */
    static void renderNodeKey(StringBuilder sb, JkBuild build) {
        ToolchainSpec spec = build.project().nodeSpec();
        if (spec.isEmpty() || hasTable(build)) return;
        sb.append("node     = ").append(quote(spec(spec))).append('\n');
    }

    /**
     * The node table {@code table} ({@code java.node}, or a front end's {@code node}) with the
     * version, and its {@code steps}: when the module has settings, or for a front end when it names
     * a node version.
     */
    static void renderNode(StringBuilder sb, JkBuild build, String table) {
        ToolchainSpec spec = build.project().nodeSpec();
        boolean frontEnd = !table.contains(".");
        if (!hasTable(build) && !(frontEnd && !spec.isEmpty())) return;
        NodeTable t = build.node();
        sb.append("\n[").append(table).append("]\n");
        if (!spec.isEmpty()) sb.append("version = ").append(quote(spec(spec))).append('\n');
        string(sb, "package-manager", t.packageManager());
        string(sb, "framework", t.framework());
        string(sb, "dir", t.dir());
        string(sb, "install", t.install());
        if (t.build() != null) {
            NodeTable.Command c = t.build();
            sb.append("build = ")
                    .append(
                            c.kind() == NodeTable.Command.Kind.RUN
                                    ? quote(c.value())
                                    : "{ " + c.kind().key() + " = " + quote(c.value()) + " }")
                    .append('\n');
        }
        string(sb, "test", t.test());
        string(sb, "dev", t.dev());
        string(sb, "start", t.start());
        string(sb, "out", t.out());
        string(sb, "classpath-root", t.classpathRoot());
        string(sb, "webapp-root", t.webappRoot());
        if (t.envPrefixes() != null)
            sb.append("env-prefixes = ")
                    .append(JkBuildRenderer.list(t.envPrefixes()))
                    .append('\n');
        if (t.devPort() != null) sb.append("dev-port = ").append(t.devPort()).append('\n');
        if (!t.inputs().isEmpty())
            sb.append("inputs = ").append(JkBuildRenderer.list(t.inputs())).append('\n');
        if (t.skip()) sb.append("skip = true\n");

        if (!t.exports().isEmpty()) {
            List<String> parts = new ArrayList<>();
            t.exports().forEach((k, v) -> parts.add(JkBuildRenderer.safeKey(k) + " = " + quote(v)));
            sb.append("exports = { ").append(String.join(", ", parts)).append(" }\n");
        }
        for (NodeTable.Step step : t.steps()) {
            sb.append("\n[[").append(table).append(".steps]]\n");
            sb.append("name = ").append(quote(step.name())).append('\n');
            sb.append(step.command().kind().key())
                    .append(" = ")
                    .append(quote(step.command().value()))
                    .append('\n');
            if (step.before() != NodeTable.Before.BUILD) {
                sb.append("before = ")
                        .append(quote(step.before().name().toLowerCase(Locale.ROOT)))
                        .append('\n');
            }
            if (step.tier() != NodeTable.Tier.BUILD) {
                sb.append("tier = ")
                        .append(quote(step.tier().name().toLowerCase(Locale.ROOT)))
                        .append('\n');
            }
            if (!step.inputs().isEmpty())
                sb.append("inputs = ")
                        .append(JkBuildRenderer.list(step.inputs()))
                        .append('\n');
            if (!step.outputs().isEmpty()) {
                sb.append("outputs = ")
                        .append(JkBuildRenderer.list(step.outputs()))
                        .append('\n');
            }
            if (step.allowUnlocked()) sb.append("allow-unlocked = true\n");
        }
    }

    /** {@code [env]}: the declared names, the literal values, {@code inherit} (false when strict) and {@code scope}. */
    static void renderEnv(StringBuilder sb, EnvConfig env) {
        if (env.isEmpty()) return;
        sb.append("\n[env]\n");
        names(sb, "require", env.require());
        names(sb, "optional", env.optional());
        if (!env.vars().isEmpty()) {
            List<String> parts = new ArrayList<>();
            for (EnvDecl.Set s : env.vars()) {
                parts.add("{ " + JkBuildRenderer.safeKey(s.name()) + " = " + quote(s.value()) + " }");
            }
            sb.append("vars = [").append(String.join(", ", parts)).append("]\n");
        }
        if (env.inherit()) sb.append("inherit = true\n");
        if (env.strict()) sb.append("inherit = false\n");
        names(sb, "scope", env.scope());
    }

    private static void names(StringBuilder sb, String key, List<String> names) {
        if (names.isEmpty()) return;
        List<String> quoted = new ArrayList<>();
        for (String name : names) quoted.add(quote(name));
        sb.append(key).append(" = [").append(String.join(", ", quoted)).append("]\n");
    }

    private static boolean hasTable(JkBuild build) {
        return !build.node().equals(NodeTable.EMPTY);
    }

    private static String spec(ToolchainSpec spec) {
        return spec.requiredVersion().isEmpty() ? spec.suggestedVersion() : "=" + spec.requiredVersion();
    }

    private static void string(StringBuilder sb, String key, @Nullable String value) {
        if (value != null) sb.append(key).append(" = ").append(quote(value)).append('\n');
    }

    private static String quote(String s) {
        return MinimalToml.quote(s);
    }
}
