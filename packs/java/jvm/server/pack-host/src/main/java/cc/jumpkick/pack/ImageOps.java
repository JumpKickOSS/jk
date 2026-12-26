// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.PackagedTree;
import cc.jumpkick.host.ClassPathJar;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/** The worker's side of {@link Images}: the program's jar, its runtime jars sorted out, and its AOT cache. */
final class ImageOps {

    private ImageOps() {}

    static final String OP_JAR = "image-jar";
    static final String OP_LIBS = "image-libs";
    static final String OP_AOT = "image-aot";
    static final List<String> OPS = List.of(OP_JAR, OP_LIBS, OP_AOT);

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, String op, Map<String, Object> spec) throws Exception {
        try {
            switch (op) {
                case OP_JAR -> jar(x, spec);
                case OP_LIBS -> libs(x, spec);
                case OP_AOT -> aot(x, spec);
                default -> throw new IllegalArgumentException(op);
            }
        } catch (IOException e) {
            x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", e.getMessage())));
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    /** The jar {@code java -jar} starts: its main class, and the shipped runtime jars as its class path. */
    private static void jar(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        List<String> names = new ArrayList<>();
        if (J.map(spec, Unshipped.SPEC).isEmpty()) {
            for (Map<String, Object> e : J.maps(spec, "entries")) names.add(J.str(e, "file", ""));
        } else {
            BundleOps.entries(x, spec, "lib").forEach(e -> names.add(e.getKey()));
        }
        List<String> classPath = ClassPathJar.under(Images.LIBS, names);
        String main = J.str(spec, "mainClass", "");
        Path out = x.output("jar");
        List<Path> classes = x.inputs("classes");
        if (classes.isEmpty()) {
            ClassPathJar.write(x.inputs("jar").getFirst(), out, classPath, main);
            return;
        }
        if (J.bool(spec, Plugins.SPEC_SCAN_MAIN)) main = PluginFork.soleMain(classes.getFirst());
        Map<String, Object> attributes = new LinkedHashMap<>(J.map(spec, "attributes"));
        if (!classPath.isEmpty()) attributes.put("Class-Path", String.join(" ", classPath));
        PackWorkerMain.packageJar(PackagedTree.of(classes.getFirst()), out, main, attributes);
    }

    /** The runtime jars that ship, in a directory for each of the image's two layers of them. */
    private static void libs(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        Path out = x.output("libs");
        PathUtil.deleteRecursively(out);
        for (String part : List.of(Images.RELEASED, Images.MOVING)) Files.createDirectories(out.resolve(part));
        Map<String, String> parts = new LinkedHashMap<>();
        for (Map<String, Object> e : J.maps(spec, "entries"))
            parts.put(J.str(e, "file", ""), J.str(e, "part", Images.MOVING));
        for (Map.Entry<String, Path> e : BundleOps.entries(x, spec, "lib"))
            Files.copy(
                    e.getValue(),
                    out.resolve(parts.getOrDefault(e.getKey(), Images.MOVING)).resolve(e.getKey()));
    }

    /** The AOT cache of the program laid out as the image has it. */
    private static void aot(PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException, InterruptedException {
        Path out = x.output("cache");
        Files.createDirectories(out.getParent());
        Path work = Files.createTempDirectory(out.getParent(), ".aot-train-");
        try {
            Path app = Files.createDirectories(work.resolve("app"));
            for (Path tree : x.inputs("tree")) PathUtil.copyTree(tree, app, PathUtil.Copy.OVERWRITE_ALWAYS);
            for (Path jar : x.inputs("jar")) Files.copy(jar, app.resolve(J.str(spec, "jar", "")));
            Path libs = app.resolve(Images.LIBS);
            for (Path sorted : x.inputs("libs")) {
                for (String part : List.of(Images.RELEASED, Images.MOVING))
                    PathUtil.copyTree(sorted.resolve(part), libs, PathUtil.Copy.OVERWRITE_ALWAYS);
            }
            for (Map.Entry<String, Path> e : BundleOps.entries(x, spec, "lib")) {
                Files.createDirectories(libs);
                Files.copy(e.getValue(), libs.resolve(e.getKey()));
            }
            Map<String, String> env = new TreeMap<>();
            J.map(spec, "env").forEach((k, v) -> env.put(k, String.valueOf(v)));
            ImageTraining.Program program = new ImageTraining.Program(
                    app,
                    J.strs(spec, "javaOpts"),
                    List.of("-jar", J.str(spec, "jar", "")),
                    env,
                    ImageTraining.jobEnv(x),
                    J.str(spec, "engine"));
            ImageTraining.Base base =
                    ImageTraining.Base.read(x.inputs(ImageTraining.ROLE_BASE).getFirst());
            Path cache = ImageTraining.train(base, program, work, line -> x.event("label", J.obj("text", line)));
            Files.copy(cache, out);
        } finally {
            PathUtil.deleteRecursively(work);
        }
    }
}
