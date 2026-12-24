// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.PackagedTree;
import cc.jumpkick.compile.WarPackager;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.runtime.workspace.ImagePlans;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The {@code javac} worker's bundle ops ({@link Bundles} plans them): {@code war} (jk's {@link
 * WarPackager}) and {@code image} (jk's {@code image-builder} plugin forked on its spec). The
 * minified jar runs as a plugin packager ({@link PluginFork#packageArtifact}).
 */
final class BundleOps {

    private BundleOps() {}

    static final String OP_WAR = "war";
    static final String OP_IMAGE = "image";
    static final List<String> OPS = List.of(OP_WAR, OP_IMAGE);

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, String op, Map<String, Object> spec) throws Exception {
        return switch (op) {
            case OP_WAR -> war(x, spec);
            case OP_IMAGE -> image(x, spec);
            default -> throw new IllegalArgumentException(op);
        };
    }

    private static PackWorkerMain.Outcome ok() {
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    private static PackWorkerMain.Outcome failed(PackWorkerMain.Exec x, String message) {
        x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", message)));
        return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
    }

    /**
     * The runtime entries by the names the plan gave them, each its file in this execution; without
     * the jars {@code spec} leaves out by their manifest ({@link Unshipped}).
     */
    private static List<Map.Entry<String, Path>> entries(PackWorkerMain.Exec x, Map<String, Object> spec, String role)
            throws IOException {
        Map<String, Path> named = x.named(role);
        List<Map.Entry<String, Path>> out = new ArrayList<>();
        for (Map<String, Object> e : J.maps(spec, "entries")) {
            Path p = named.get(J.str(e, "name", ""));
            if (p != null && Unshipped.ships(p, spec))
                out.add(Map.entry(J.str(e, "file", p.getFileName().toString()), p));
        }
        return out;
    }

    /**
     * jk's war: {@link WarPackager} over the classes, the webapp directory and the runtime jars,
     * each jar under its own name (laid out by name first: jkd hands them in by digest).
     */
    private static PackWorkerMain.Outcome war(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path war = x.output("war");
        Files.createDirectories(war.getParent());
        Path scratch = Files.createTempDirectory(war.getParent(), ".war-");
        try {
            Path libs = Files.createDirectories(scratch.resolve("libs"));
            List<Path> jars = new ArrayList<>();
            for (Map.Entry<String, Path> e : entries(x, spec, "lib")) {
                // One directory per jar, so two jars of one name stay two (WarPackager names them).
                Path dir = Files.createDirectories(libs.resolve(String.valueOf(jars.size())));
                Path named = dir.resolve(e.getKey());
                Files.copy(e.getValue(), named);
                jars.add(named);
            }
            String webapp = J.str(spec, "webapp");
            Path web = webapp == null ? null : Path.of(webapp);
            Map<String, String> attributes = new LinkedHashMap<>();
            J.map(spec, "attributes").forEach((k, v) -> attributes.put(k, String.valueOf(v)));
            WarPackager.War packaged = new WarPackager()
                    .packageWar(new WarPackager.WarRequest(
                            x.inputs("classes").getFirst(),
                            web != null && Files.isDirectory(web) ? web : null,
                            jars,
                            scratch.resolve("exploded"),
                            war,
                            attributes,
                            Map.of()));
            for (WarPackager.Shadowed s : packaged.shadowed()) {
                x.event(
                        "diagnostic",
                        J.obj(
                                "diagnostic",
                                J.obj(
                                        "severity", "warning",
                                        "code", "web-content-shadowed",
                                        "message",
                                                s.path() + " comes from " + s.winner() + "; the copy in " + s.loser()
                                                        + " is left out of the war")));
            }
        } finally {
            PathUtil.deleteRecursively(scratch);
        }
        x.event("label", J.obj("text", "packaged " + war.getFileName()));
        return ok();
    }

    /**
     * jk's OCI image: the image builder's fork on the plan's spec, with this execution's jar and
     * runtime jars (by their names) and where the image goes. A loopback base or registry is not
     * the network, so an offline job still reads and pushes there; any other refuses offline, as
     * jk's builder does.
     */
    private static PackWorkerMain.Outcome image(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        if (!Plugins.bundled().containsKey(Bundles.IMAGE_BUILDER)) {
            return failed(
                    x,
                    "an OCI image needs jk's image-builder plugin laid down beside the Java pack"
                            + " (packs/java/plugins/image-builder; assemble.sh builds it)");
        }
        String tarball = J.str(spec, "tarball");
        Path out = x.optionalOutput(Images.OUTPUT);
        Path target = tarball != null ? Path.of(tarball) : out;
        boolean offline = J.bool(x.params, "offline") || Resolutions.offlineByEnv();
        boolean local = Images.loopback(J.str(spec, "base"))
                && (J.str(spec, "registry") == null || Images.loopback(J.str(spec, "registry") + "/x"));
        Path work = Files.createTempDirectory(
                target != null && target.getParent() != null ? Files.createDirectories(target.getParent()) : x.cwd(),
                ".image-");
        try {
            SpecWriter w = new SpecWriter().offline(offline && !local);
            Path cache =
                    Files.createDirectories(JkDirs.cache().resolve("pack-java").resolve("image"));
            w.configString("jkCache", cache.toString());
            if (target != null)
                w.configString("tarball", target.toAbsolutePath().toString());
            // Jib names a layer's files by their paths: lay the jar and its runtime jars down by name.
            Path app = Files.createDirectories(work.resolve("app"));
            Path named = app.resolve(J.str(spec, "ref", "app").replaceAll("[^A-Za-z0-9._-]", "_") + ".jar");
            List<Path> classes = x.inputs(Images.ROLE_CLASSES);
            if (classes.isEmpty()) {
                Files.copy(x.inputs("jar").getFirst(), named);
            } else {
                String main = J.str(spec, "mainClass");
                if (J.bool(spec, Plugins.SPEC_SCAN_MAIN)) {
                    main = PluginFork.soleMain(classes.getFirst());
                    w.configString("mainClass", main);
                }
                PackWorkerMain.packageJar(PackagedTree.of(classes.getFirst()), named, main, J.map(spec, "attributes"));
            }
            w.artifact(named);
            int n = 0;
            for (Map.Entry<String, Path> e : entries(x, spec, "lib")) {
                Path dir = Files.createDirectories(work.resolve("libs").resolve(String.valueOf(n++)));
                Path lib = dir.resolve(e.getKey());
                Files.copy(e.getValue(), lib);
                w.entry(e.getKey(), lib, e.getKey().contains("SNAPSHOT"), null);
            }
            // A packager's runnable tree (Quarkus's quarkus-app/): the image ships it and runs its jar.
            List<Path> tree = x.inputs(Images.ROLE_APP_TREE);
            if (!tree.isEmpty())
                w.configString("appDir", tree.getFirst().toAbsolutePath().toString());
            List<String> lines = new ArrayList<>(J.strs(spec, "head"));
            lines.addAll(w.lines());
            Path specFile = work.resolve("spec.jsonl");
            Files.write(specFile, lines, StandardCharsets.UTF_8);
            PluginFork.Result r = PluginFork.run(
                    Bundles.IMAGE_BUILDER,
                    ImagePlans.PROTOCOL_PREFIX,
                    specFile,
                    System.getProperty("java.home"),
                    label -> x.event("label", J.obj("text", label)),
                    diag -> x.event("diagnostic", J.obj("diagnostic", PluginFork.diagnostic(diag))),
                    x::cancelled);
            if (r.error() != null || r.exit() != 0) return failed(x, "image builder: " + r.failure());
            String ref = null;
            for (String reply : r.replies()) {
                String v = Jsonl.str(reply, "ref");
                if (v != null) ref = v;
            }
            x.event(
                    "label",
                    J.obj(
                            "text",
                            target != null
                                    ? "wrote OCI tarball " + target
                                    : (J.str(spec, "registry") != null ? "pushed " : "loaded ")
                                            + (ref != null ? ref : J.str(spec, "ref", ""))));
        } finally {
            PathUtil.deleteRecursively(work);
        }
        return ok();
    }
}
