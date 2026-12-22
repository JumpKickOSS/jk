// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.image.ImageConfig;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.runtime.workspace.ImageBaseJava;
import cc.jumpkick.runtime.workspace.ImagePlans;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk image}: a member's OCI image by jk's {@code image-builder} plugin (Jib), forked on the
 * spec jk's engine writes for it: the image settings ({@code [java.image]} over the global {@code
 * [image]}, as {@code ImagePlans.buildConfig} merges them), the jar and its runtime closure as the
 * stable and volatile layers, and where it goes: a registry (push), an archive ({@code --tarball}),
 * or the local container engine. The base image is pulled through Jib from its registry; a base on
 * the loopback interface is read over plain HTTP, as jk's own builder does. Not carried: a
 * Dockerfile image, a signed push (Sigstore's client is left out of the pack), the AOT cache
 * training, and registry logins (jk's builder reads them from jk's own credential store, which the
 * pack does not hand it; jkd holds the logins). Each refuses or warns.
 */
final class Images {

    private Images() {}

    /** The pack's word for the image action's output. */
    static final String OUTPUT = "image";

    /** What a request for images plans: the members an image is built of, or why there is none. */
    record Choice(Set<String> members, @Nullable Map<String, Object> refusal) {}

    /**
     * The members of plan request {@code p} that {@code jk image} builds an image of: those that are
     * programs ({@link #ships}). A library beside them (or planned only for a sibling that reads it)
     * ships inside their images, so it is left out and nothing is said of it. Where none is a
     * program, {@code --main} makes one of each member asked for; without it a single member is
     * chosen, for its own refusal, and several are refused in one line naming them.
     */
    static Choice choose(Map<String, Object> p, Members members) {
        Set<String> asked = new TreeSet<>();
        for (Map<String, Object> in : J.maps(p, "members")) {
            members.require(
                    J.str(in, "member", "."),
                    Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize());
            asked.add(J.str(in, "member", "."));
        }
        Set<String> programs = new TreeSet<>();
        for (String id : asked) if (ships(members, id)) programs.add(id);
        if (!programs.isEmpty()) return new Choice(programs, null);
        if (asked.size() <= 1 || blank(J.str(J.map(J.map(p, "request"), "image"), "main")) != null)
            return new Choice(asked, null);
        // Where another pack's member lies between this pack's, jkd plans them in several calls: a
        // program planned by another call answers for the libraries of this one.
        if (!J.strs(p, "later").isEmpty()) return new Choice(Set.of(), null);
        boolean first = asked.stream()
                .flatMap(id -> members.closure(id, false).stream())
                .allMatch(s -> asked.contains(s.id()));
        if (!first && members.all().keySet().stream().anyMatch(id -> ships(members, id)))
            return new Choice(Set.of(), null);
        List<String> names = asked.stream()
                .map(id -> Objects.requireNonNull(members.get(id)).name())
                .toList();
        return new Choice(
                Set.of(),
                J.obj(
                        "severity",
                        "error",
                        "code",
                        "java:image",
                        "message",
                        "no image to build: none of " + String.join(", ", names) + " has a main class; set"
                                + " [java.application] main or [java.image] main in the one to ship, or pass --main"));
    }

    /**
     * Whether member {@code id} is a program an image is built of: it has an entry point or an
     * application's packager, or its own {@code [java.image]} table asks for an image (one without
     * a main class is refused, never passed over). A workspace root's table is the members' shared
     * settings, which asks for nothing by itself.
     */
    private static boolean ships(Members members, String id) {
        Members.Member m = members.get(id);
        if (m == null) return false;
        JkBuild b = m.build();
        if (b.application() != null || blank(b.image().main()) != null) return true;
        if (!id.equals(".") && members.packTable(id, false).get("image") != null) return true;
        return PluginShapes.appTree(b, m.dir()) != null || PluginShapes.scansMain(b, m.dir());
    }

    static void plan(
            Shipping.Context c, Bundles.Seams seams, Map<String, Object> request, List<Object> out, List<Object> diags)
            throws IOException {
        Members.Member m = c.m();
        JkBuild b = m.build();
        String registry = blank(J.str(request, "registry"));
        String tag = blank(J.str(request, "tag"));
        String engine = blank(J.str(request, "engine"));
        boolean sign = J.bool(request, "sign");
        ImageConfig config = ImagePlans.buildConfig(b, m.release(), registry, tag, engine, sign);
        if (JvmModules.refused(m, "OCI image", diags)) return;
        // A packager's runnable tree (Quarkus's quarkus-app/): the image ships that tree and runs
        // its jar, never the jar and a classpath of the lock's jars, which would start the
        // application without its build-time output.
        PluginShapes.AppTree tree = PluginShapes.appTree(b, m.dir());
        String main = tree != null
                        && blank(J.str(request, "main")) == null
                        && blank(config.main()) == null
                        && blank(c.mainClass()) == null
                ? tree.main()
                : mainOrRefusal(c, config, request, diags);
        if (main == null) return;
        warnUnsupported(m, config, diags);
        boolean archive = J.bool(request, "archive") || blank(J.str(request, "tarball")) != null;
        String tarball = blank(J.str(request, "tarball"));
        boolean push =
                !archive && config.registry() != null && !config.registry().isBlank();
        String mode = archive ? "tarball" : push ? "push" : "daemon";
        String ref = config.targetReference(m.name(), m.version());

        SpecWriter head = builderHead(m, config, main, mode, push, archive);
        if (tree != null) head.configString("appJar", tree.jar());

        List<Bundles.Entry> entries = Bundles.runtimeEntries(c, seams.members(), "lib");
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "jar", "action", c.jar(), "output", "jar"));
        for (Bundles.Entry e : entries) ins.add(e.input());
        if (tree != null) ins.add(J.obj("role", ROLE_APP_TREE, "action", c.jar(), "output", tree.output()));
        else if (PluginShapes.layeredImage(b, m.dir()))
            ins.add(J.obj("role", ROLE_CLASSES, "action", c.compile(), "output", "classes"));
        List<Object> outs = new ArrayList<>();
        BuildLayout layout = BuildLayout.of(m.dir(), b);
        if (archive && tarball == null) {
            outs.add(J.obj(
                    "name", OUTPUT, "path", layout.ociImageTar().getFileName().toString(), "kind", "file"));
        }
        String label =
                switch (mode) {
                    case "tarball" ->
                        "image " + ref + " to "
                                + (tarball != null
                                        ? tarball
                                        : layout.ociImageTar().getFileName());
                    case "push" -> "push image " + ref;
                    default -> "load image " + ref;
                };
        out.add(J.obj(
                "id",
                Planner.prefix(m) + "java:image",
                "member",
                m.id(),
                "kind",
                push ? Shipping.KIND_PUBLISH : Shipping.KIND_PACKAGE,
                "label",
                label,
                "stage",
                push ? "publish" : "package",
                "inputs",
                ins,
                "outputs",
                outs,
                "key",
                Planner.key(
                        c.code(),
                        "op",
                        "image",
                        "spec",
                        String.join("\n", head.lines()),
                        "tarball",
                        tarball,
                        "names",
                        String.valueOf(Bundles.entrySpecs(entries))),
                // The base is a tag in a registry, which may move; a push or a load is a side effect.
                "cacheable",
                false,
                "cost",
                J.obj("childBytes", Bundles.IMAGE_CHILD_BYTES),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                J.obj(
                                        "op",
                                        BundleOps.OP_IMAGE,
                                        "head",
                                        new ArrayList<Object>(head.lines()),
                                        "base",
                                        config.base(),
                                        "registry",
                                        push ? config.registry() : null,
                                        "tarball",
                                        tarball,
                                        "ref",
                                        ref,
                                        "entries",
                                        Bundles.entrySpecs(entries))))));
    }

    /** The input role of a packager's runnable tree, which the image ships in place of the classpath. */
    static final String ROLE_APP_TREE = "app-tree";

    /** The input role of the compiled classes, which the image ships in place of a jar no class path can read. */
    static final String ROLE_CLASSES = "classes";

    /**
     * The image's main class (--main, else [java.image] main, else [java.application] main), or
     * null after adding why the Java pack does not build this image to {@code diags}.
     */
    private static @Nullable String mainOrRefusal(
            Shipping.Context c, ImageConfig config, Map<String, Object> request, List<Object> diags) {
        Members.Member m = c.m();
        String tomlFile = m.dir().resolve(ManifestNames.MANIFEST).toString();
        if (config.dockerFile() != null && !config.dockerFile().isBlank()) {
            diags.add(error(
                    m,
                    "[java.image] docker-file: an image from a Dockerfile is not built by the Java pack yet"
                            + " (only Jib's, from the jar and its runtime closure)",
                    tomlFile));
            return null;
        }
        if (config.sigstore()) {
            diags.add(error(
                    m,
                    "a signed image push (--sigstore, [java.image] sigstore) is not offered by the Java"
                            + " pack: Sigstore's client is left out of it",
                    tomlFile));
            return null;
        }
        String tooOld = config.base() == null ? null : ImageBaseJava.tooOld(config.base(), m.release());
        if (tooOld != null) {
            diags.add(error(m, tooOld, tomlFile));
            return null;
        }
        String main = blank(J.str(request, "main"));
        if (main == null) main = blank(config.main());
        if (main == null) main = blank(c.mainClass());
        if (main == null) {
            diags.add(error(
                    m, "no main class; pass --main, or set [java.image] main or [java.application] main", tomlFile));
            return null;
        }
        return main;
    }

    /** Warnings for the [java.image] and [java.application] settings the image is built without. */
    private static void warnUnsupported(Members.Member m, ImageConfig config, List<Object> diags) {
        JkBuild b = m.build();
        if (b.libDir() != null) {
            diags.add(J.obj(
                    "severity", "warning",
                    "code", "java:unsupported",
                    "message",
                            m.name() + ": the image ships the jar and its runtime jars as layers, not the"
                                    + " [java.application] lib-dir layout"));
        }
        if (config.aotCache()) {
            diags.add(J.obj(
                    "severity", "warning",
                    "code", "java:unsupported",
                    "message",
                            m.name() + ": built without [java.image] aot-cache: the AOT cache training is not run"
                                    + " by the Java pack yet"));
        }
    }

    /** The image builder's spec head: the image's settings and the project's facts, as jk's image step writes them. */
    private static SpecWriter builderHead(
            Members.Member m, ImageConfig config, String main, String mode, boolean push, boolean archive) {
        JkBuild b = m.build();
        SpecWriter head = new SpecWriter()
                .op(PluginProtocol.OP_IMAGE, null, "jk-image-builder")
                .configString("artifact", m.name())
                .configString("version", m.version())
                .configString("mainClass", main)
                .configString("mode", mode);
        if (config.base() != null) head.configString("base", config.base());
        if (config.name() != null) head.configString("name", config.name());
        if (config.user() != null) head.configString("user", config.user());
        if (config.registry() != null) head.configString("registry", config.registry());
        if (config.tag() != null) head.configString("tag", config.tag());
        if (!push && !archive && config.dockerExecutable() != null)
            head.configString("dockerExecutable", config.dockerExecutable());
        if (!config.referrers()) head.configBool("referrers", false);
        if (!config.ports().isEmpty())
            head.configList(
                    "ports", config.ports().stream().map(String::valueOf).toList());
        if (!config.env().isEmpty()) head.configList("env", pairs(config.env()));
        if (!config.labels().isEmpty()) head.configList("labels", pairs(config.labels()));
        if (!config.platforms().isEmpty()) head.configList("platforms", config.platforms());
        head.project(Plugins.facts(b, null));
        return head;
    }

    private static List<String> pairs(Map<String, String> m) {
        List<String> out = new ArrayList<>();
        m.forEach((k, v) -> out.add(k + "=" + v));
        return out;
    }

    private static @Nullable String blank(@Nullable String s) {
        return s == null || s.isBlank() ? null : s.strip();
    }

    private static Map<String, Object> error(Members.Member m, String message, String file) {
        return J.obj(
                "severity",
                "error",
                "code",
                "java:image",
                "message",
                m.name() + ": " + message,
                "location",
                J.obj("file", file));
    }

    /** Whether {@code reference} names a registry on the loopback interface (read over plain HTTP, never the network). */
    static boolean loopback(@Nullable String reference) {
        if (reference == null || reference.isBlank()) return false;
        String r = reference.strip();
        int slash = r.indexOf('/');
        if (slash < 0) return false;
        return RepositorySpec.loopbackAuthority(r.substring(0, slash));
    }

    static @Nullable Path pathOrNull(@Nullable String s) {
        return s == null || s.isBlank() ? null : Path.of(s);
    }
}
