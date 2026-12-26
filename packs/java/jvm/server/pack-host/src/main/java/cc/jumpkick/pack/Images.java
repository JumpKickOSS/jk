// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.CycloneDxSbom;
import cc.jumpkick.config.GlobalConfig;
import cc.jumpkick.config.ManifestImage;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.publish.Sbom;
import cc.jumpkick.runtime.workspace.ImageBaseJava;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.OptionalInt;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk image}: what goes into a member's image and how it starts, answered as data
 * ({@code PlanResult.images}, docs/design/images.md); jkd resolves the base, makes the layers and
 * sends the image away. A program is its jar, whose manifest names the main class and the runtime
 * jars beside it ({@code java -jar}), over a layer of released jars and one of snapshots and
 * siblings, so a change of the code moves a small layer; a packager's runnable tree (Quarkus's
 * {@code quarkus-app/}) ships as it is. With {@code [java.image] aot-cache} a last layer holds the
 * AOT cache trained in the base's own JVM ({@link ImageTraining}). The bill of materials is handed
 * over to be attached to a pushed image. Refused: an image from a Dockerfile and a signed push.
 */
final class Images {

    private Images() {}

    /** Where the program lies in the image, and the directory it starts in. */
    static final String APP_DIR = "/app";

    /** The runtime jars, below {@link #APP_DIR} and in the {@code Class-Path} of the program's jar. */
    static final String LIBS = "libs";

    /** Who the program runs as over the pack's own base, which names nobody and would run it as root. */
    private static final String USER = "65532";

    /** The first Java whose JVM records, assembles and maps an AOT cache of a whole program (JEP 514, 515). */
    private static final int AOT_JAVA = 25;

    /** This pack's image files under the member's outputs. */
    private static final String OUT = "java-image/";

    /** The training JVMs, which jkd leases beside the worker. */
    private static final long CHILD_BYTES = 1L << 30;

    /** The programs {@code jk image} builds an image of ({@link Programs#choose}). */
    static Programs.Choice choose(Map<String, Object> p, Members members) {
        boolean mainGiven = Programs.blank(J.str(J.map(J.map(p, "request"), "image"), "main")) != null;
        return Programs.choose(p, members, SOUGHT, mainGiven);
    }

    private static final Programs.Sought SOUGHT = new Programs.Sought(
            "image",
            b -> b.image().main(),
            b -> false,
            "java:image",
            "no image to build",
            "set [java.application] main or [java.image] main in the one to ship, or pass --main");

    /**
     * What starts the program: {@code java -jar jar}, in {@link #APP_DIR}; {@code inputs} are what the
     * cache's training lays out, {@code entries} the names of the runtime jars among them.
     */
    private record Program(String jar, List<Object> inputs, List<Object> entries) {}

    /** The {@code [image]} settings plan request {@code p} carries for a member. */
    static Map<String, Object> settings(Map<String, Object> p, String member) {
        for (Map<String, Object> in : J.maps(p, "members"))
            if (member.equals(J.str(in, "member", "."))) return J.map(in, "image");
        return Map.of();
    }

    /** What one member's image is planned into: jkd's image plans, and the actions behind them. */
    record Into(List<Object> actions, List<Object> images, List<Object> diags) {}

    /** Plans the image of {@code c.m()}; {@code settings} is its {@code [image]} table as jkd merged it. */
    static void plan(
            Shipping.Context c, Members members, Map<String, Object> settings, Map<String, Object> request, Into into) {
        Members.Member m = c.m();
        JkBuild b = m.build();
        // The person's own [java.image] in <home>/config.toml, under the project's; and their [image]
        // base and user, which are a JVM image's and which jkd leaves to this pack.
        ImageTable own = GlobalConfig.image();
        ImageTable t = ManifestImage.merge(b.image(), own);
        String ofProject = Programs.blank(J.str(settings, "base"));
        String template = first(own.base(), ImageBaseJava.DEFAULT_BASE_TEMPLATE);
        String base = ImageBaseJava.resolve(first(ofProject, template), m.release());
        if (JvmModules.refused(m, "OCI image", into.diags())) return;
        String refusal = refusal(t, base, m.release());
        if (refusal != null) {
            into.diags().add(error(m, refusal));
            return;
        }
        if (b.libDir() != null) {
            warn(
                    m,
                    "the image ships the jar and its runtime jars as layers, not the [java.application] lib-dir layout",
                    into.diags());
        }
        PluginShapes.AppTree tree = PluginShapes.appTree(b, m.dir());
        List<Object> layers = new ArrayList<>();
        Program program = tree != null
                ? tree(c, tree, layers)
                : jar(c, members, first(J.str(request, "main"), t.main(), c.mainClass()), layers, into);
        if (program == null) return;

        Map<String, Object> env = new TreeMap<>(J.map(settings, "env"));
        List<Object> entrypoint = new ArrayList<>(List.of("java"));
        List<Object> opts = javaOpts(env);
        entrypoint.addAll(opts);
        List<Object> onBase = new ArrayList<>();
        List<String> platforms = J.strs(settings, "platforms");
        if (Boolean.TRUE.equals(t.aotCache()) && trains(m, base, platforms, into.diags())) {
            // What the training alone sees comes last: settings that let the program start without its
            // production services. The cache depends on the JVM's flags, never on these.
            env.putAll(t.trainingEnv());
            String id = aotCache(c, program, opts, env, first(J.str(request, "engine"), t.dockerExecutable()), into);
            String file = ImageTraining.CACHE_FILE;
            entrypoint.add("-XX:AOTCache=" + file);
            layers.add(layer("aot", J.obj("input", made(id, "cache"), "to", APP_DIR + "/" + file)));
            onBase.add(J.obj("action", id, "platform", platforms.getFirst()));
        }
        entrypoint.addAll(List.of("-jar", program.jar()));

        CycloneDxSbom.Closure closure = CycloneDxSbom.closure(c.r().lock(), b, m.dir());
        List<Object> documents = new ArrayList<>();
        ShipEvidence.write(
                into.actions(),
                documents,
                c,
                Planner.prefix(m) + "java:image-sbom",
                "sbom",
                "image.cdx.json",
                new String(Sbom.cyclonedx(b, closure), StandardCharsets.UTF_8));
        boolean ours = ofProject == null && own.base() == null;
        into.images()
                .add(J.obj(
                        "member",
                        m.id(),
                        "base",
                        template,
                        "vars",
                        J.obj("java-major-version", String.valueOf(m.release())),
                        "layers",
                        layers,
                        "entrypoint",
                        entrypoint,
                        "workingDir",
                        APP_DIR,
                        "user",
                        own.user() != null ? own.user() : ours ? USER : null,
                        "onBase",
                        onBase,
                        "attach",
                        J.list(J.obj("type", "application/vnd.cyclonedx+json", "input", documents.getFirst()))));
    }

    /** Why the pack makes no such image, or null. */
    private static @Nullable String refusal(ImageTable t, String base, int release) {
        if (Programs.blank(t.dockerFile()) != null)
            return "[java.image] docker-file: jk builds no image from a Dockerfile; [image] base and [image.files] say"
                    + " what goes under and beside the program";
        if (Boolean.TRUE.equals(t.sigstore()))
            return "[java.image] sigstore: jk does not sign images yet; Sigstore's client is left out of the pack";
        return ImageBaseJava.tooOld(base, release);
    }

    /** A packager's runnable tree, its {@code lib} apart: only a new dependency moves that. */
    private static Program tree(Shipping.Context c, PluginShapes.AppTree tree, List<Object> layers) {
        Map<String, Object> in = J.obj("role", "tree", "action", c.jar(), "output", tree.output());
        layers.add(layer(LIBS, J.obj("input", in, "sub", "lib", "to", APP_DIR + "/lib")));
        layers.add(layer("app", J.obj("input", in, "to", APP_DIR, "exclude", J.list("lib/**"))));
        return new Program(tree.jar(), List.of(in), List.of());
    }

    /**
     * The runtime jars, released ones apart, and the jar whose manifest names them and {@code main}
     * (found among the classes where the packager would find it); null after refusing a member
     * without one. A framework that keeps jars out of what ships by what their own manifests say
     * ({@link Unshipped}) has the worker sort them out.
     */
    private static @Nullable Program jar(
            Shipping.Context c, Members members, @Nullable String main, List<Object> layers, Into into) {
        Members.Member m = c.m();
        JkBuild b = m.build();
        boolean scan = main == null && PluginShapes.findsMain(b, m.dir());
        if (main == null && !scan) {
            into.diags()
                    .add(error(m, "no main class; pass --main, or set [java.image] main or [java.application] main"));
            return null;
        }
        List<Bundles.Entry> entries = named(Bundles.runtimeEntries(c, members, "lib"));
        List<Object> jars = entries.stream().<Object>map(Bundles.Entry::input).toList();
        List<Object> specs = Bundles.entrySpecs(entries);
        Map<String, Object> unshipped = Unshipped.of(b, m.dir()).spec();
        List<Object> inputs = new ArrayList<>();
        if (unshipped == null) {
            inputs.addAll(jars);
        } else {
            List<Map<String, Object>> each = J.maps(J.obj("entries", specs), "entries");
            for (int i = 0; i < each.size(); i++) {
                each.get(i)
                        .put("part", part(entries.get(i).file(), entries.get(i).input()));
            }
            Map<String, Object> spec = J.obj("op", ImageOps.OP_LIBS, "entries", specs, Unshipped.SPEC, unshipped);
            String id = action(c, "libs", "image libraries", jars, spec, "libs", "libs", "dir", into);
            inputs.add(made(id, "libs"));
        }
        for (String part : List.of(RELEASED, MOVING)) {
            List<Object> of = new ArrayList<>();
            for (Bundles.Entry e : entries) {
                if (part(e.file(), e.input()).equals(part))
                    of.add(J.obj("input", e.input(), "to", APP_DIR + "/" + LIBS + "/" + e.file()));
            }
            if (of.isEmpty()) continue;
            layers.add(
                    unshipped == null
                            ? J.obj("name", part, "entries", of)
                            : layer(part, J.obj("input", inputs.getFirst(), "sub", part, "to", APP_DIR + "/" + LIBS)));
        }

        // The packager's own jar may be a program no class path can read (Spring Boot nests the
        // classes): the image's is made of the classes. A jar, not the tree: a class asks its package
        // for Implementation-Version, and only a jar's manifest answers.
        boolean nested = PluginShapes.nestsClasses(b, m.dir());
        List<Object> ins = new ArrayList<>();
        ins.add(nested ? c.onClasspath("classes") : c.onClasspath("jar"));
        if (scan) ins.add(Plugins.mainFound(c));
        if (unshipped != null) ins.addAll(jars);
        Map<String, Object> spec = J.obj(
                "op",
                ImageOps.OP_JAR,
                "mainClass",
                main,
                Plugins.SPEC_SCAN_MAIN,
                scan ? true : null,
                "attributes",
                nested ? new TreeMap<String, Object>(b.manifest()) : null,
                "entries",
                specs,
                Unshipped.SPEC,
                unshipped);
        String file = m.name() + ".jar";
        String id = action(c, "jar", "image jar", ins, spec, "jar", file, "file", into);
        layers.add(layer("app", J.obj("input", made(id, "jar"), "to", APP_DIR + "/" + file)));
        inputs.add(made(id, "jar"));
        return new Program(file, inputs, unshipped == null ? specs : List.of());
    }

    /** The layer of released jars, which only a new dependency moves, and of those a build may change. */
    static final String RELEASED = "libs";

    static final String MOVING = "snapshots";

    /** Which of the two the jar {@code file} belongs in: a sibling's is another member's build. */
    private static String part(String file, Map<String, Object> input) {
        return input.containsKey("package") && !file.contains("SNAPSHOT") ? RELEASED : MOVING;
    }

    /** {@code entries}, each under a file name of its own: two artifacts of one name are told apart by group. */
    static List<Bundles.Entry> named(List<Bundles.Entry> entries) {
        Set<String> taken = new HashSet<>();
        List<Bundles.Entry> out = new ArrayList<>();
        for (Bundles.Entry e : entries) {
            String file = e.file();
            for (int n = 1; !taken.add(file); n++) file = (n == 1 ? "" : n + ".") + e.group() + "." + e.file();
            out.add(new Bundles.Entry(e.input(), e.name(), file, e.group(), e.artifact(), e.version()));
        }
        return out;
    }

    /** The action that trains the cache of {@code p} as the image runs it; answers its id. */
    private static String aotCache(
            Shipping.Context c,
            Program p,
            List<Object> opts,
            Map<String, Object> env,
            @Nullable String engine,
            Into into) {
        Map<String, Object> spec =
                J.obj("op", ImageOps.OP_AOT, "jar", p.jar(), "javaOpts", opts, "env", env, "entries", p.entries());
        String id = action(c, "aot", "AOT cache", p.inputs(), spec, "cache", ImageTraining.CACHE_FILE, "file", into);
        Map<String, Object> a = J.maps(J.obj("a", into.actions()), "a").getLast();
        a.put("jobEnv", true);
        a.put("cost", J.obj("childBytes", CHILD_BYTES));
        // Which engine runs the base where this host cannot is not in the key: the JVM is the base's.
        if (engine != null) spec.put("engine", engine);
        return id;
    }

    /** Whether a cache can be trained for the image, after warning where it cannot. */
    private static boolean trains(Members.Member m, String base, List<String> platforms, List<Object> diags) {
        String why = null;
        OptionalInt java = ImageBaseJava.javaMajor(base);
        if (java.orElse(AOT_JAVA) < AOT_JAVA) {
            why = "it needs a base of Java " + AOT_JAVA + " or later, and " + base + " is Java " + java.getAsInt();
        } else if (platforms.size() > 1) {
            why = "a cache loads only on the platform that trained it, and this image is for "
                    + String.join(", ", platforms);
        }
        if (why != null) warn(m, "built without [java.image] aot-cache: " + why, diags);
        return why == null;
    }

    /**
     * The JVM flags {@code [image] env JAVA_OPTS} holds, split at white space: they lead the
     * entrypoint and every training run alike, since a cache is only good for the collector and heap
     * shape it was trained with.
     */
    static List<Object> javaOpts(Map<String, Object> env) {
        String opts = Programs.blank(J.str(env, "JAVA_OPTS"));
        return opts == null ? List.of() : List.of((Object[]) opts.split("\\s+"));
    }

    /** Plans one of the image's own files, {@code java:image-<what>}, made by the worker; answers its id. */
    private static String action(
            Shipping.Context c,
            String what,
            String label,
            List<Object> inputs,
            Map<String, Object> spec,
            String output,
            String file,
            String kind,
            Into into) {
        String id = Planner.prefix(c.m()) + "java:image-" + what;
        into.actions()
                .add(J.obj(
                        "id",
                        id,
                        "member",
                        c.m().id(),
                        "kind",
                        Shipping.KIND_PACKAGE,
                        "label",
                        label,
                        "stage",
                        "package",
                        "inputs",
                        inputs,
                        "outputs",
                        J.list(J.obj("name", output, "path", OUT + file, "kind", kind)),
                        "key",
                        Planner.key(c.code(), "spec", MiniJson.write(spec)),
                        "run",
                        Quality.worker(spec)));
        return id;
    }

    private static Map<String, Object> made(String action, String output) {
        return J.obj("role", output, "action", action, "output", output);
    }

    private static Map<String, Object> layer(String name, Map<String, Object> entry) {
        return J.obj("name", name, "entries", J.list(entry));
    }

    private static @Nullable String first(@Nullable String... values) {
        for (String v : values) if (Programs.blank(v) != null) return Programs.blank(v);
        return null;
    }

    private static void warn(Members.Member m, String message, List<Object> diags) {
        diags.add(J.obj("severity", "warning", "code", "java:unsupported", "message", m.name() + ": " + message));
    }

    private static Map<String, Object> error(Members.Member m, String message) {
        return J.obj(
                "severity",
                "error",
                "code",
                "java:image",
                "message",
                m.name() + ": " + message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }
}
