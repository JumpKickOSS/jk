// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileWriter;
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
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The bundles a member ships beside its jar that the {@link Shipping} actions do not cover, each
 * with jk's own code: the minified jar (jk's {@code minified} plugin, R8 over the classes and the
 * runtime closure, forked as jk's engine forks it), the war ({@code WarPackager}) and the OCI image
 * (jk's {@code image-builder} plugin, Jib, over the spec jk's {@code ImagePlans} writes). And the
 * one-off bundle {@code jk assemble --fat|--minified} asks for, applied to the member's model as
 * jk's engine applied it ({@code JkBuildParser.withArtifactOverride}).
 */
final class Bundles {

    private Bundles() {}

    /** The verbs that plan a member's jar and its bundles without tests. */
    static final Set<String> VERBS = Set.of("docs", "assemble", "image");

    /** The plugin the minified jar is jk's packager of. */
    static final String MINIFIED = "minified";

    /** The plugin that builds OCI images. */
    static final String IMAGE_BUILDER = "jk-image-builder";

    /** What the image builder's fork may hold (Jib, the layers it hashes), leased by jkd. */
    static final long IMAGE_CHILD_BYTES = 1L << 30;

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
        if (o.minified()) Plugins.bundled(); // the [minified] table's manifest, which the override adds
        JkBuild b = JkBuildParser.withArtifactOverride(m.build(), o);
        return new Members.Member(
                m.id(),
                m.dir(),
                b,
                m.simpleLayout(),
                m.name(),
                m.version(),
                m.mainSiblings(),
                m.testSiblings(),
                m.assetSiblings(),
                m.testOutputSiblings(),
                m.fixtureSiblings(),
                m.rootGroup(),
                m.javaRoot());
    }

    /**
     * {@code jk assemble} with nothing to assemble: jk's refusal, with its two ways out. Null when
     * the member has a bundle (or the verb is another).
     */
    static @Nullable String nothingToAssemble(Members.Member m, String verb) {
        if (!"assemble".equals(verb)) return null;
        JkBuild b = m.build();
        if (b.assembly() || b.minified()) return null;
        return m.name() + ": no bundled artifact is configured; pass --fat or --minified, or set"
                + " [java.application] assembly = true (or minified = true) in jk.toml";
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

    /** The bundle actions of {@code c.m()} for {@code verb}. */
    static List<Object> actions(
            Shipping.Context c, Seams seams, String verb, Map<String, Object> request, List<Object> diags)
            throws IOException, InterruptedException {
        List<Object> out = new ArrayList<>();
        Members.Member m = c.m();
        JkBuild b = m.build();
        if (b.minified()) minified(c, seams, out, diags);
        BuildBlock.War war = b.build().war();
        if (war != null) war(c, seams, war, out);
        if ("image".equals(verb)) Images.plan(c, seams, J.map(request, "image"), out, diags);
        return out;
    }

    /** One runtime entry the bundle lays in: the input and the name it ships under. */
    record Entry(Map<String, Object> input, String name, String file, String group, String artifact, String version) {}

    /**
     * {@code m}'s runtime closure in classpath order, named: its siblings' jars first, as jk's
     * packagers read them, then the resolution's runtime packages, each under its own file name.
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
        for (Resolutions.Pkg k : c.r().runtime()) {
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
            // R8's [[tool]] row: the lock's, else pinned now (a one-off --minified, which the
            // resolution did not see), as jk lock pins a packager's tools.
            Lockfile lock = ToolPins.pin(
                    c.r().lock(),
                    c.r().lock(),
                    m.dir(),
                    Map.of(m.dir(), b),
                    (build, d) -> seams.repos(),
                    LockPipeline.Progress.SILENT);
            for (Map.Entry<String, Path> t : PluginBuild.fetchPackagerDependencies(
                            b,
                            m.dir(),
                            JkStores.storeCas(),
                            Plugins.materializedLock(LockfileWriter.render(lock)),
                            seams.repos())
                    .entrySet()) {
                extras.put(t.getKey(), t.getValue().toString());
                keyed.add("tool:" + t.getKey() + "=" + Plugins.toolDigest(t.getValue()));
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
                .project(PluginBuild.facts(b, b.mainClass()));
        String stem = m.name() + "-" + m.version();
        String key = Hashing.sha256Hex(
                (a.manifest().id() + "@" + Plugins.codeDigest(MINIFIED) + "\n" + String.join("\n", head.lines()) + "\n"
                                + String.join("\n", keyed) + "\n" + entrySpecs(entries))
                        .getBytes(StandardCharsets.UTF_8));
        out.add(J.obj(
                "id", prefix + "java:minified",
                "member", m.id(),
                "kind", Shipping.KIND_PACKAGE,
                "label", "minified jar",
                "stage", "package",
                "inputs", ins,
                "outputs", J.list(J.obj("name", "jar", "path", stem + "-min.jar", "kind", "file")),
                "toolchain", c.toolchain(),
                "key", Planner.key(c.code(), "op", "minified", "packager", key),
                "cost", J.obj("childBytes", MINIFIED_CHILD_BYTES),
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
                                                extras)))));
    }

    // ---- the war -------------------------------------------------------------------------------

    /**
     * jk's war ({@code [java.war]}, {@code WarPackager}): the webapp directory at the root, the
     * classes under {@code WEB-INF/classes}, the runtime jars under {@code WEB-INF/lib} by their own
     * names, beside the jar.
     */
    private static void war(Shipping.Context c, Seams seams, BuildBlock.War war, List<Object> out) {
        Members.Member m = c.m();
        // Named as the planner names the jar (the member's version as written; jk's layout would
        // qualify a development version), or [war] name.
        String file = (war.name() != null ? war.name() : m.name() + "-" + m.version()) + ".war";
        List<Entry> entries = runtimeEntries(c, seams.members(), "lib");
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
                                        inside && Files.isDirectory(webDir) ? webDir.toString() : null,
                                        "entries",
                                        entrySpecs(entries),
                                        "attributes",
                                        new LinkedHashMap<String, Object>(manifest))))));
    }
}
