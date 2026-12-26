// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.WarPackager;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The {@code javac} worker's bundle op ({@link Bundles} plans it): {@code war} (jk's {@link
 * WarPackager}). The minified jar runs as a plugin packager ({@link PluginFork#packageArtifact}).
 */
final class BundleOps {

    private BundleOps() {}

    static final String OP_WAR = "war";
    static final List<String> OPS = List.of(OP_WAR);

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, String op, Map<String, Object> spec) throws Exception {
        return switch (op) {
            case OP_WAR -> war(x, spec);
            default -> throw new IllegalArgumentException(op);
        };
    }

    private static PackWorkerMain.Outcome ok() {
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    /**
     * The runtime entries by the names the plan gave them, each its file in this execution; without
     * the jars {@code spec} leaves out by their manifest ({@link Unshipped}).
     */
    static List<Map.Entry<String, Path>> entries(PackWorkerMain.Exec x, Map<String, Object> spec, String role)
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
}
