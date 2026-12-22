// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.FormatStyles;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.FormatExclusions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The verbs that plan no compile: {@code jk format}, one action per jk workspace over its sources,
 * and {@code jk audit} and {@code jk deny}, which judge the members' locks ({@link Quality}).
 */
final class CheckVerbs {

    private CheckVerbs() {}

    /**
     * {@code jk format}: one action per jk workspace the request's members are in, formatting
     * every Java source jk's walk finds under its root on the tools host, as jk's engine formats a
     * tree from its root, with the root manifest's {@code [format]} styles. It writes the sources
     * in place, so it is never cached; with the request's {@code check}, it only reports. The spec
     * holds what the manifests exclude: a worker has no reading of jkd's manifests of its own.
     */
    static Map<String, Object> format(Map<String, Object> p, Members members, String code) throws IOException {
        boolean check = J.bool(J.map(p, "request"), "check");
        Map<Path, Members.Member> roots = new LinkedHashMap<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            Members.Member m = members.require(id, dir);
            Path root = m.dir();
            Members.Member at = roots.get(root);
            // The action belongs to the member at the root when there is one.
            if (at == null || (!at.dir().equals(root) && m.dir().equals(root))) roots.put(root, m);
        }
        List<Object> actions = new ArrayList<>();
        for (Map.Entry<Path, Members.Member> e : roots.entrySet()) {
            Members.Member m = e.getValue();
            JkBuild.FormatConfig cfg = m.dir().equals(e.getKey()) ? m.build().format() : null;
            FormatStyles.Resolved styles = formatStyles(J.str(J.map(J.map(p, "request"), "format"), "style"), cfg);
            actions.add(J.obj(
                    "id",
                    Planner.prefix(m) + Planner.KIND_FORMAT,
                    "member",
                    m.id(),
                    "kind",
                    Planner.KIND_FORMAT,
                    "label",
                    check ? "format --check" : "format",
                    "stage",
                    "check",
                    "inputs",
                    J.list(),
                    "outputs",
                    J.list(),
                    "key",
                    Planner.key(code, "check", String.valueOf(check)),
                    "cacheable",
                    false,
                    "state",
                    true,
                    "run",
                    J.obj(
                            "worker",
                            J.obj(
                                    "pool",
                                    PackWorkerMain.POOL_JAVAC,
                                    "spec",
                                    J.obj(
                                            "op", "format",
                                            "root", e.getKey().toString(),
                                            "exclusions", exclusions(e.getKey(), m, members),
                                            "check", check,
                                            "javaStyle", styles.java(),
                                            "kotlinStyle", styles.kotlin(),
                                            "optimizeImports", styles.optimizeImports(),
                                            "importOrder", styles.importOrder(),
                                            "removeUnusedImports", styles.removeUnusedImports())))));
        }
        return J.obj("actions", actions, "diagnostics", J.list());
    }

    /**
     * What the manifests keep out of formatting {@code root}, for the worker: by manifest directory
     * its {@code [format] exclude} globs ({@code globs}, relative to it) and its generated roots
     * ({@code generated}). They are the workspace root's globs and those of every member read in
     * or above the tree.
     */
    static List<Object> exclusions(Path root, Members.Member owner, Members members) throws IOException {
        Map<Path, Object> out = new TreeMap<>();
        Path tree = root.toAbsolutePath().normalize();
        Path workspace = TestPick.workspaceRoot(owner).toAbsolutePath().normalize();
        Path toml = workspace.resolve(ManifestNames.MANIFEST);
        if (Files.isRegularFile(toml)) {
            String text = ManifestTranslation.inheritedTables(Manifests.flatText(toml), Set.of("format"));
            if (!text.isBlank()) {
                List<String> globs = JkBuildParser.parseLocal("name = \"workspace-root\"\n" + text, toml)
                        .format()
                        .exclude();
                if (!globs.isEmpty()) out.put(workspace, exclusion(workspace, globs, List.of()));
            }
        }
        for (Members.Member m : members.all().values()) {
            Path dir = m.dir().toAbsolutePath().normalize();
            if (!dir.startsWith(tree) && !tree.startsWith(dir)) continue;
            List<String> globs = m.build().format().exclude();
            List<String> generated = new ArrayList<>(m.build().build().generatedSrc());
            generated.addAll(PluginRoots.generated(m));
            if (!globs.isEmpty() || !generated.isEmpty()) out.put(dir, exclusion(dir, globs, generated));
        }
        return new ArrayList<>(out.values());
    }

    private static Map<String, Object> exclusion(Path dir, List<String> globs, List<String> generated) {
        return J.obj(
                "dir", dir.toString(), "globs", new ArrayList<>(globs), "generated", new ArrayList<>(generated));
    }

    /** The exclusions a format spec holds ({@link #exclusions(Path, Members.Member, Members)}). */
    static FormatExclusions exclusions(List<Map<String, Object>> spec) {
        FormatExclusions out = new FormatExclusions();
        for (Map<String, Object> e : spec) {
            Path dir = Path.of(J.str(e, "dir", "."));
            out.globs(dir, J.strs(e, "globs"));
            for (String g : J.strs(e, "generated")) out.generated(dir.resolve(g));
        }
        return out;
    }

    /**
     * {@code jk audit} and {@code jk deny}: the members' locks, judged by {@link Quality}'s
     * actions (no compile: they read the lock). Audit asks the advisory database, so it is refused
     * offline, as jk's.
     */
    static Map<String, Object> lockVerb(Map<String, Object> p, Members members, Resolutions resolutions, String code)
            throws Exception {
        String verb = J.str(p, "verb", "");
        Map<String, Object> request = J.map(p, "request");
        if ("audit".equals(verb) && J.bool(request, "offline")) {
            return J.obj(
                    "actions",
                    J.list(),
                    "diagnostics",
                    J.list(J.obj(
                            "severity", "error",
                            "code", "java:audit-offline",
                            "message", "jk audit asks the advisory database (OSV) and cannot run offline")));
        }
        List<Quality.Locked> locked = new ArrayList<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            Members.Member m = members.require(id, dir);
            Resolutions.Resolved r = resolutions.get(id);
            if (r == null) r = resolutions.resolveMember(m, null, "lock", Resolutions.offlineByEnv());
            locked.add(new Quality.Locked(m, r.lock()));
        }
        List<Object> actions = "audit".equals(verb) ? Quality.audit(locked, request, code) : Quality.deny(locked, code);
        return J.obj("actions", actions, "diagnostics", J.list());
    }

    /**
     * jk format's styles, {@code --style} over {@code [format]}: a preset ({@code standard}) is jk's
     * {@code --style}, a Java style name ({@code palantir}, {@code aosp}) its {@code --java-style}, a
     * Kotlin one ({@code kotlinlang}, {@code meta}) its {@code --kotlin-style}; {@code google}, a
     * style of both, is both.
     */
    static FormatStyles.Resolved formatStyles(@Nullable String style, JkBuild.@Nullable FormatConfig cfg) {
        if (style == null || style.isBlank()) return FormatStyles.resolve(null, null, null, null, null, null, cfg);
        String s = style.trim().toLowerCase(Locale.ROOT);
        boolean java = List.of(FormatStyles.PALANTIR, FormatStyles.GOOGLE, FormatStyles.AOSP)
                .contains(s);
        boolean kotlin = List.of(FormatStyles.KOTLINLANG, FormatStyles.GOOGLE, FormatStyles.META)
                .contains(s);
        if (!java && !kotlin) return FormatStyles.resolve(null, null, s, null, null, null, cfg);
        return FormatStyles.resolve(java ? s : null, kotlin ? s : null, null, null, null, null, cfg);
    }
}
