// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.ToolchainSpec;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk native}: the native executable of each program asked for ({@link #choose}), by
 * GraalVM's {@code native-image} from the member's jar and runtime closure. The verb is the
 * request, so a program needs no {@code [java.native]} table: one without is built as an empty
 * table would have it ({@link #asked}). No other verb plans an image, whatever the table says: it
 * takes minutes and gigabytes.
 */
final class Natives {

    private Natives() {}

    /** What a native image's builder process holds (jk's CLI: 2,925 MiB resident), leased by jkd. */
    static final long CHILD_BYTES = 4L << 30;

    private static final Programs.Sought SOUGHT = new Programs.Sought(
            "native",
            b -> b.nativeConfigOpt().map(JkBuild.NativeConfig::mainClass).orElse(null),
            JkBuild::nativeExplicitlyDisabled,
            "java:native",
            "no native executable to build",
            "set [java.application] main or [java.native] main in the one to build");

    /** The programs {@code jk native} builds an executable of ({@link Programs#choose}). */
    static Programs.Choice choose(Map<String, Object> p, Members members) {
        return Programs.choose(p, members, SOUGHT, false);
    }

    /**
     * {@code m} as {@code jk native} builds it: a member without a {@code [java.native]} table has
     * an empty one, so its plugins contribute what they do for a declared image.
     */
    static Members.Member asked(Members.Member m) {
        JkBuild b = m.build();
        if (b.nativeImage() || b.nativeExplicitlyDisabled()) return m;
        return m.withBuild(b.withNative(new JkBuild.NativeConfig(
                null,
                null,
                List.of(),
                ToolchainSpec.NONE,
                JkBuild.NativeMode.SUPPORTED,
                JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT)));
    }

    /**
     * The native executable of chosen member {@code jvm.m()}, added to {@code out}, or why there is
     * none. A framework whose image needs a step of its plugin first (Spring's ahead-of-time
     * processing) has it planned, on the class path the image is built of.
     */
    static void plan(
            Shipping.Context jvm,
            Members members,
            RepoGroup repos,
            Map<String, Object> request,
            List<Object> diags,
            List<Object> out)
            throws IOException, InterruptedException {
        Members.Member m = asked(jvm.m());
        Shipping.Context c = jvm.withMember(m);
        JkBuild b = m.build();
        if (b.nativeExplicitlyDisabled()) {
            diags.add(error(m, "java:native", "no native executable: [java.native] enabled = false turns it off"));
            return;
        }
        String ownNative = PluginShapes.ownNativeImage(b, m.dir());
        if (ownNative != null) {
            // A framework that computes its own native-image invocation (Quarkus: its augmentation
            // for the closed world writes the runner jar and the argument list): a plain image of
            // the classpath would not be the application, so none is planned, and the job fails.
            diags.add(error(
                    m,
                    "java:unsupported",
                    "not built: the native image of a [" + ownNative + "] application is the framework's own (its"
                            + " augmentation's native sources), which the Java pack does not run yet; [java.native]"
                            + " enabled = false leaves it out"));
            return;
        }
        String main = Programs.blank(Objects.requireNonNullElse(SOUGHT.main().apply(b), c.mainClass()));
        if (main == null && !PluginShapes.findsMain(b, m.dir())) {
            diags.add(error(m, "java:native", "no main class; set [java.application] main or [java.native] main"));
            return;
        }
        if (JvmModules.refused(m, "native image", diags)) return;
        NativeTool.Found tool = tool(c, diags);
        if (tool == null) return;
        List<Object> added = List.of();
        ActivePlugin framework = ActivePlugins.packager(b, m.dir()).orElse(null);
        String step = framework == null ? null : Plugins.nativeImageStep(framework);
        if (framework != null && step != null) {
            PluginCode code = PluginCode.bundled(framework.manifest().id());
            PluginDeclarations decls = Plugins.describe(framework, b, code);
            TaskDecl decl = decls.step(step);
            String why = decl == null ? undeclared(framework, b, step) : Plugins.nativeUnsupported(decl);
            if (decl == null || why != null) {
                diags.add(error(
                        m,
                        "java:unsupported",
                        "no native image: it cannot start without the output of the " + step + " step, which " + why
                                + "; jk image ships the application on a JVM"));
                return;
            }
            Plugins.NativeStep planned = Plugins.nativeStep(c, main, framework, code, decls, decl, members, repos);
            out.add(planned.action());
            added = planned.classpath();
        }
        image(c, tool, main, added, request, diags, out);
    }

    /**
     * Why {@code framework} declares no {@code step} for a native image: the setting of its table
     * that turns it off, or that the plugin has none.
     */
    private static String undeclared(ActivePlugin framework, JkBuild b, String step)
            throws IOException, InterruptedException {
        String table = framework.manifest().path();
        PluginConfig config = framework.config();
        for (Map.Entry<String, Object> set : config.values().entrySet()) {
            if (!Boolean.FALSE.equals(set.getValue())) continue;
            Map<String, Object> rest = new LinkedHashMap<>(config.values());
            rest.remove(set.getKey());
            ActivePlugin without = new ActivePlugin(
                    framework.manifest(), config.withValues(rest), framework.moduleDir(), framework.declaration());
            PluginCode code = PluginCode.bundled(framework.manifest().id());
            if (Plugins.describe(without, b, code).step(step) != null)
                return "[" + table + "] " + set.getKey() + " = false turns off";
        }
        return "the [" + table + "] plugin does not run yet";
    }

    /** What {@code m} asks of the GraalVM its image is linked with. */
    static NativeTool.Ask ask(Members.Member m) {
        return new NativeTool.Ask(
                m.build().nativeConfigOpt().map(JkBuild.NativeConfig::graal).orElse(ToolchainSpec.NONE), m.release());
    }

    /**
     * The GraalVM {@code c.m()}'s image is linked with, or null after saying there is none that
     * serves and asking jkd for one ({@code Planner.Picked#needs}): it binds or installs one and
     * plans again, and the error stands when it cannot. Asked before anything compiles.
     */
    private static NativeTool.@Nullable Found tool(Shipping.Context c, List<Object> diags) {
        Members.Member m = c.m();
        NativeTool.Ask ask = ask(m);
        int line = JdkTable.major(ask.graal().version());
        if (line > 0 && line < m.release()) {
            diags.add(error(
                    m,
                    "java:native",
                    "[java.native] graal version = \"" + ask.graal().version() + "\" is Java " + line
                            + ", and the code is compiled for Java " + m.release()
                            + "; raise the graal version, or lower [java] version"));
            return null;
        }
        Planner.Picked picked = c.picked();
        try {
            NativeTool.Found found =
                    NativeTool.find(Path.of(c.jdk().home()), c.env(), picked.graals.get(m.id()), ask, picked.readFiles);
            diags.add(said(m, "info", "java:native", "linked with " + found.name() + " at " + found.home()));
            for (String why : found.passedOver())
                diags.add(said(
                        m, "warning", "java:native", why + "; linked with " + found.name() + " at " + found.home()));
            return found;
        } catch (NativeTool.None none) {
            if (!picked.graals.containsKey(m.id())) picked.needs.add(ask.need(m.id()));
            diags.add(error(m, "java:native", String.valueOf(none.getMessage())));
        } catch (IOException unreadable) {
            diags.add(error(m, "java:native", "no GraalVM to link with: " + unreadable));
        }
        return null;
    }

    /**
     * The native image {@code tool} links of {@code main} (null: the one main class the worker
     * finds), with GraalVM's reachability metadata for its packages;
     * {@code added} (a framework step's output) leads its class path.
     */
    static void image(
            Shipping.Context c,
            NativeTool.Found tool,
            @Nullable String main,
            List<Object> added,
            Map<String, Object> request,
            List<Object> diags,
            List<Object> out)
            throws IOException {
        Members.Member m = c.m();
        JkBuild b = m.build();
        String exe = BuildLayout.of(m.dir(), b).nativeBinary().getFileName().toString();
        List<Object> ins = new ArrayList<>();
        ins.addAll(added);
        ins.add(c.onClasspath("jar"));
        ins.addAll(c.runtimeDeps());
        if (main == null) ins.add(Plugins.mainFound(c));
        Map<String, Object> unshipped = Unshipped.of(b, m.dir(), c.r().lock()).spec();
        // GraalVM's reachability metadata for the runtime packages, ahead of the plugins' and the
        // [java.native] args.
        Reachability.Planned reach = Reachability.plan(
                c,
                nativeArgs(m),
                c.resolutions().repositories(m),
                J.bool(request, "offline") || Resolutions.offlineByEnv(),
                diags);
        List<String> args = reach.args();
        List<Object> resourceJars =
                PluginContributions.nativeApplicationResources(b, m.dir()) ? ownJars(c.runtimeDeps()) : J.list();
        out.add(J.obj(
                "id",
                Planner.prefix(m) + "java:native",
                "member",
                m.id(),
                "kind",
                Shipping.KIND_PACKAGE,
                "label",
                "native image",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "binary", "path", exe, "kind", "file")),
                "toolchain",
                c.jdk().toolchain(),
                "toolchainExact",
                true,
                "key",
                Shipping.key(
                        c.code(),
                        "op",
                        "native",
                        "main",
                        main,
                        "args",
                        String.join("\u0000", args),
                        "resourceJars",
                        resourceJars.toString(),
                        "metadata",
                        reach.digest(),
                        Unshipped.SPEC,
                        String.valueOf(unshipped),
                        "graal",
                        tool.identity()),
                // native-image is a process of its own (2.9 GiB resident linking jk's CLI): jkd
                // leases it for the execution as cost.childBytes, apart from the worker.
                "cost",
                J.obj(
                        "childBytes",
                        CHILD_BYTES,
                        "threads",
                        Math.max(1, Runtime.getRuntime().availableProcessors() / 2)),
                "run",
                Shipping.worker(J.obj(
                        "op",
                        "native",
                        "launcher",
                        tool.launcher().toString(),
                        "mainClass",
                        main,
                        Plugins.SPEC_SCAN_MAIN,
                        main == null ? true : null,
                        Unshipped.SPEC,
                        unshipped,
                        "args",
                        args,
                        "resourceJars",
                        resourceJars))));
    }

    /**
     * Where the application's own jars stand on the image's class path: the member's first, then
     * the siblings among {@code runtimeDeps}, which are the ones another action builds.
     */
    static List<Object> ownJars(List<Object> runtimeDeps) {
        List<Object> out = J.list(0);
        for (int i = 0; i < runtimeDeps.size(); i++) {
            if (runtimeDeps.get(i) instanceof Map<?, ?> in && in.get("action") != null) out.add(i + 1);
        }
        return out;
    }

    /**
     * The arguments {@code m}'s image takes: what its active plugins' frameworks need ({@code
     * [[contribute.native-args]]}, what the framework's own build plugin passes), then {@code
     * [java.native] args}, so the manifest's win.
     */
    static List<String> nativeArgs(Members.Member m) {
        Plugins.bundled();
        List<String> args = new ArrayList<>(PluginContributions.nativeArgs(m.build(), m.dir()));
        m.build().nativeConfigOpt().ifPresent(nc -> args.addAll(nc.args()));
        return args;
    }

    /** An error about {@code m}, located at its manifest. */
    private static Map<String, Object> error(Members.Member m, String code, String message) {
        return said(m, "error", code, message);
    }

    private static Map<String, Object> said(Members.Member m, String severity, String code, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                code,
                "message",
                m.name() + ": " + message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }
}
