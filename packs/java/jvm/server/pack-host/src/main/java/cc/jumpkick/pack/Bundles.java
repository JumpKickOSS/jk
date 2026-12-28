// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.LockPipeline;
import cc.jumpkick.runtime.PluginBuild;
import cc.jumpkick.runtime.ToolPins;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Instant;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;

/**
 * The bundles a member ships beside its jar that the {@link Shipping} actions do not cover, each
 * with jk's own code: the minified jar (jk's {@code minified} plugin, R8 over the classes and the
 * runtime closure, forked as jk's engine forks it) and the war ({@code WarPackager}). And the one-off bundle {@code jk assemble --fat|--minified} asks for, applied to the member's model as
 * jk's engine applied it ({@code JkBuildParser.withArtifactOverride}).
 */
final class Bundles {

    private Bundles() {}

    /** The plugin the minified jar is jk's packager of. */
    static final String MINIFIED = "minified";

    /** R8 over a fat closure: jk's engine gives the minified packager its default plugin heap. */
    static final long MINIFIED_CHILD_BYTES = Plugins.STEP_CHILD_BYTES;

    /**
     * {@code m} with the one-off bundle {@code jk assemble --fat|--minified} asks for (the request's
     * {@code assemble.mode}) applied to its model, as jk's engine applied the CLI override; {@code m}
     * itself for any other verb or no mode.
     */
    static Members.Member override(Members.Member m, String verb, Map<String, Object> request) {
        if (!"assemble".equals(verb)) return m;
        String mode = J.str(J.map(request, "assemble"), "mode", "");
        if (mode.isBlank()) return m;
        JkBuildParser.ArtifactOverride o = JkBuildParser.parseArtifactOverride(mode);
        if (o == null) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "assemble mode " + mode + " is not fat or minified");
        if (o.minified()) Plugins.bundled(); // the [java.minified] table's manifest, which the override adds
        JkBuild b = JkBuildParser.withArtifactOverride(m.build(), o);
        return m.withBuild(b);
    }

    /** Whether {@code b} asks for jk's minified jar and the plugin that builds it lies beside the pack. */
    static boolean minifiedActive(JkBuild b, Path dir) {
        return b.minified()
                && Plugins.bundled().containsKey(MINIFIED)
                && ActivePlugins.besideMainArtifact(b, dir).isPresent();
    }

    /** Whether the bundles of {@code b} under {@code verb} read its runtime closure. */
    static boolean readsRuntime(JkBuild b, String verb) {
        return b.build().war() != null || b.minified() || "image".equals(verb);
    }

    /** The parts of the planner the bundles read beyond {@link Shipping.Context}. */
    record Seams(Members members, RepoGroup repos, Path workspaceRoot) {}

    /** The bundle actions of {@code c.m()}. */
    static List<Object> actions(Shipping.Context c, Seams seams, List<Object> diags)
            throws IOException, InterruptedException {
        List<Object> out = new ArrayList<>();
        Members.Member m = c.m();
        JkBuild b = m.build();
        if (b.minified()) minified(c, seams, out, diags);
        BuildBlock.War war = b.build().war();
        if (war != null) war(c, seams, war, out);
        return out;
    }

    /** One runtime entry the bundle lays in: the input and the name it ships under. */
    record Entry(Map<String, Object> input, String name, String file, String group, String artifact, String version) {}

    /**
     * What {@code c.m()} ships of its runtime closure, in classpath order, named: its siblings'
     * jars first, as jk's packagers read them, then the packages, each under its own file name.
     */
    static List<Entry> runtimeEntries(Shipping.Context c, Members members, String role) {
        List<Entry> out = new ArrayList<>();
        Members.Member m = c.m();
        int n = 0;
        // The siblings' jar actions as the plan reads them (in a jk workspace, by its own closure).
        Map<String, Members.Member> byJar = new LinkedHashMap<>();
        for (Members.Member s : members.all().values()) byJar.put(Planner.prefix(s) + "java:jar", s);
        for (Object o : c.runtimeDeps()) {
            if (!(o instanceof Map<?, ?> d) || !(d.get("action") instanceof String action)) continue;
            Members.Member s = byJar.get(action);
            String name = "e" + n++;
            Map<String, Object> in = J.obj("role", role, "name", name, "action", action, "output", d.get("output"));
            if (s == null) {
                out.add(new Entry(in, name, action.replaceAll("[^A-Za-z0-9._-]", "_") + ".jar", "", action, ""));
            } else {
                out.add(new Entry(in, name, s.name() + "-" + s.version() + ".jar", s.group(), s.name(), s.version()));
            }
        }
        Set<String> seen = new HashSet<>();
        for (Resolutions.Pkg k : c.packages()) {
            if (!seen.add(k.id() + "@" + k.version())) continue;
            String name = "e" + n++;
            String[] ga = k.id().startsWith("maven:") ? k.id().substring(6).split(":") : new String[] {"", k.id()};
            out.add(new Entry(
                    J.obj("role", role, "name", name, "package", k.id(), "version", k.version()),
                    name,
                    k.file(),
                    ga[0],
                    ga.length > 1 ? ga[1] : k.id(),
                    k.version()));
        }
        return out;
    }

    static List<Object> entrySpecs(List<Entry> entries) {
        List<Object> out = new ArrayList<>();
        for (Entry e : entries) {
            out.add(J.obj(
                    "name",
                    e.name(),
                    "file",
                    e.file(),
                    "group",
                    e.group(),
                    "artifact",
                    e.artifact(),
                    "version",
                    e.version()));
        }
        return out;
    }

    // ---- the minified jar ----------------------------------------------------------------------

    /**
     * jk's minified jar ({@code -min.jar}, beside the fat jar): its {@code minified} plugin's
     * packager, forked on the classes and the runtime closure with the R8 jar its manifest pins
     * ({@code [[contribute.packager-dependency]]}, fetched as jk fetches a packager's tools).
     */
    private static void minified(Shipping.Context c, Seams seams, List<Object> out, List<Object> diags)
            throws IOException, InterruptedException {
        Members.Member m = c.m();
        JkBuild b = m.build();
        Plugins.bundled();
        var found = ActivePlugins.besideMainArtifact(b, m.dir());
        if (found.isEmpty() || !Plugins.bundled().containsKey(MINIFIED)) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:minified",
                    "message",
                    m.name() + ": minified = true, but jk's minified plugin is not laid down beside the pack"
                            + " (packs/java/plugins/minified; assemble.sh builds it)",
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            return;
        }
        ActivePlugin a = found.get();
        String prefix = Planner.prefix(m);
        List<Entry> entries = runtimeEntries(c, seams.members(), Plugins.ROLE_ENTRY);
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "classes", "action", c.compile(), "output", "classes"));
        for (Entry e : entries) ins.add(e.input());
        Map<String, Object> extras = new TreeMap<>();
        List<String> keyed = new ArrayList<>();
        try {
            // R8's tool row: the lock's, else pinned now (a one-off --minified, which the
            // resolution did not see), as jk lock pins a packager's tools.
            Lockfile lock = ToolPins.pin(
                    c.r().lock(),
                    c.r().lock(),
                    false,
                    m.dir(),
                    Map.of(m.dir(), b),
                    (build, d) -> seams.repos(),
                    Instant.EPOCH,
                    LockPipeline.Progress.SILENT);
            for (Map.Entry<String, Path> t : PluginBuild.fetchPackagerDependencies(
                            b, m.dir(), JkStores.storeCas(), lock, seams.repos())
                    .entrySet()) {
                extras.put(t.getKey(), t.getValue().toString());
                keyed.add(Plugins.TOOL + t.getKey() + "=" + c.picked().readTool(t.getValue()));
            }
        } catch (IOException | RuntimeException e) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:minified",
                    "message",
                    m.name() + ": the minified jar needs R8 (" + e.getMessage() + "); it is fetched from"
                            + " Google's Maven repository, so the build must be online once",
                    "location",
                    J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            return;
        }
        SpecWriter head = new SpecWriter()
                .op(PluginProtocol.OP_PACKAGE, null, a.manifest().id())
                .configValues(a.config().values())
                .project(Plugins.facts(b, b.mainClass()));
        String stem = m.name() + "-" + m.version();
        // What the packager writes beside the jar, under the jar's own name: the rules R8 ran with, and
        // the names it gave when it renames.
        List<Object> outputs = J.list(
                J.obj("name", "jar", "path", stem + "-min.jar", "kind", "file"),
                J.obj("name", "rules", "path", stem + "-min-keep.pro", "kind", "file"));
        List<Object> beside = J.list("rules");
        if (a.config().bool("obfuscate", false)) {
            outputs.add(J.obj("name", "mapping", "path", stem + "-min-mapping.txt", "kind", "file"));
            beside.add("mapping");
        }
        String key = Hashing.sha256Hex(
                (a.manifest().id() + "@" + Plugins.codeDigest(MINIFIED) + "\n" + String.join("\n", head.lines()) + "\n"
                                + String.join("\n", keyed) + "\n" + entrySpecs(entries))
                        .getBytes(StandardCharsets.UTF_8));
        out.add(J.obj(
                "id",
                prefix + "java:minified",
                "member",
                m.id(),
                "kind",
                Shipping.KIND_PACKAGE,
                "label",
                "minified jar",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                outputs,
                "toolchain",
                c.toolchain(),
                "key",
                Planner.tookEnv(
                        Planner.key(c.code(), "op", "minified", "packager", key),
                        "packager",
                        a.config().env()),
                "cost",
                J.obj("childBytes", MINIFIED_CHILD_BYTES),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                J.obj(
                                        "op",
                                        PluginFork.OP_PACKAGE,
                                        "plugin",
                                        MINIFIED,
                                        "prefix",
                                        Plugins.prefixOf(a),
                                        "head",
                                        new ArrayList<Object>(head.lines()),
                                        "javaHome",
                                        c.jdk().home(),
                                        "moduleDir",
                                        m.dir().toString(),
                                        "entries",
                                        entrySpecs(entries),
                                        "extras",
                                        extras,
                                        "besideFiles",
                                        beside)))));
    }

    // ---- the war -------------------------------------------------------------------------------

    /**
     * jk's war ({@code [java.war]}, {@code WarPackager}): the webapp directory at the root, the
     * classes under {@code WEB-INF/classes}, the runtime jars under {@code WEB-INF/lib} by their own
     * names, beside the jar. The war of a framework that runs its own program is its packager's: it
     * starts with {@code java -jar} too ({@link Unshipped}).
     */
    private static void war(Shipping.Context c, Seams seams, BuildBlock.War war, List<Object> out)
            throws IOException, InterruptedException {
        Members.Member m = c.m();
        // Named as the planner names the jar (the member's version as written; jk's layout would
        // qualify a development version), or [java.war] name.
        String file = (war.name() != null ? war.name() : m.name() + "-" + m.version()) + ".war";
        Unshipped unshipped = Unshipped.of(m.build(), m.dir(), c.r().lock());
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "classes", "action", c.compile(), "output", "classes"));
        String webapp = war.webapp();
        Path webDir = m.dir().resolve(webapp).normalize();
        boolean inside = webDir.startsWith(m.dir().toAbsolutePath().normalize());
        if (inside) {
            String rel = m.dir()
                    .toAbsolutePath()
                    .normalize()
                    .relativize(webDir)
                    .toString()
                    .replace('\\', '/');
            ins.add(J.obj("role", "webapp", "glob", rel.isEmpty() ? "**" : rel + "/**"));
        }
        if (unshipped.runsProvided()) {
            Plugins.War web = new Plugins.War(inside ? webDir : null);
            Plugins.Packaging own = Plugins.packager(
                    m, m.build(), c.r(), c.jdk().home(), seams.members(), seams.repos(), c.picked(), web);
            if (own != null) {
                out.add(ownWar(c, own, file, webapp, ins));
                return;
            }
        }
        Held held = Held.of(m, c.r(), seams.members(), unshipped);
        List<Entry> entries = new ArrayList<>();
        for (Entry e : runtimeEntries(c, seams.members(), "lib")) if (held.lib(e.input())) entries.add(e);
        for (Entry e : entries) ins.add(e.input());
        Map<String, Object> manifest = new TreeMap<>(m.build().manifest());
        String main = c.mainClass();
        if (!main.isEmpty()) manifest.put("Main-Class", main);
        out.add(J.obj(
                "id",
                Planner.prefix(m) + "java:war",
                "member",
                m.id(),
                "kind",
                Shipping.KIND_PACKAGE,
                "label",
                "war",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "war", "path", file, "kind", "file")),
                "key",
                Planner.key(
                        c.code(),
                        "op",
                        "war",
                        "webapp",
                        webapp,
                        "manifest",
                        String.valueOf(manifest),
                        "names",
                        String.valueOf(entrySpecs(entries))),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                J.obj(
                                        "op",
                                        BundleOps.OP_WAR,
                                        "webapp",
                                        inside ? webDir.toString() : null,
                                        "entries",
                                        entrySpecs(entries),
                                        Unshipped.SPEC,
                                        Unshipped.of(m.build(), m.dir(), c.r().lock())
                                                .spec(),
                                        "attributes",
                                        new LinkedHashMap<String, Object>(manifest))))));
    }

    /** The war that {@code own}, the framework's packager, writes. */
    private static Map<String, Object> ownWar(
            Shipping.Context c, Plugins.Packaging own, String file, String webapp, List<Object> ins) {
        ins.addAll(own.inputs());
        return J.obj(
                "id",
                Planner.prefix(c.m()) + "java:war",
                "member",
                c.m().id(),
                "kind",
                Shipping.KIND_PACKAGE,
                "label",
                own.plugin() + " war",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "war", "path", file, "kind", "file")),
                "toolchain",
                c.toolchain(),
                "key",
                Planner.tookEnv(
                        Planner.key(c.code(), "op", "war", "webapp", webapp, "packager", own.key()),
                        "packager",
                        own.env()),
                "cost",
                J.obj("childBytes", Plugins.STEP_CHILD_BYTES),
                "run",
                own.run());
    }

    /** What the war of {@code m} has in {@code WEB-INF/lib} ({@link Unshipped#warLib}): packages, and siblings' jars. */
    private record Held(Set<String> packages, Set<String> jars) {

        static Held of(Members.Member m, Resolutions.Resolved r, Members members, Unshipped unshipped) {
            Set<String> packages = new HashSet<>();
            for (Resolutions.Pkg k : r.warLib()) packages.add(k.id() + "@" + k.version());
            Set<String> jars = new HashSet<>();
            for (Members.Member s : members.closure(m.id(), unshipped.warLib())) {
                jars.add(Planner.prefix(s) + "java:jar");
            }
            return new Held(packages, jars);
        }

        boolean lib(Map<?, ?> input) {
            return input.get("package") == null
                    ? jars.contains(String.valueOf(input.get("action")))
                    : packages.contains(input.get("package") + "@" + input.get("version"));
        }
    }

    /**
     * Marks those of {@code entries}, each the {@link Plugins#ROLE_ENTRY} input of {@code ins} of its
     * name, that the war of {@code m} has apart from {@code WEB-INF/lib}.
     */
    static void markProvided(
            Members.Member m,
            Resolutions.Resolved r,
            Members members,
            Unshipped unshipped,
            List<Object> ins,
            List<Object> entries) {
        Held held = Held.of(m, r, members, unshipped);
        Map<Object, Map<?, ?>> inputs = new HashMap<>();
        for (Object o : ins) if (o instanceof Map<?, ?> in) inputs.put(in.get("name"), in);
        for (Map<String, Object> e : J.maps(J.obj("entries", entries), "entries")) {
            Map<?, ?> in = inputs.get(e.get("name"));
            if (in != null && !held.lib(in)) e.put(PluginFork.PROVIDED, true);
        }
    }
}
