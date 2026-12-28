// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.boot;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildContext;
import cc.jumpkick.plugin.build.BuildExtension;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.PackageContext;
import cc.jumpkick.plugin.build.PackageExtension;
import cc.jumpkick.plugin.build.PackageIo;
import cc.jumpkick.plugin.build.TaskExec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.jar.Attributes;
import java.util.jar.JarFile;
import java.util.jar.Manifest;

/**
 * Spring Boot build plugin: optional {@code spring-aot} step and {@code boot-jar} packager.
 * Engine fingerprints declared inputs and skips bodies on cache hits.
 *
 * <p>{@code [java.spring-boot]} keys: {@code aot} (the step runs when true; absent, it runs when
 * a native image is declared or asked for), {@code aot-jvm-args} (flags for the processor's JVM), {@code
 * aot-args} (arguments for the application under processing) and {@code include-tools} (nest the
 * jar of jarmode tools the Boot release has, if any; default true). Boot's {@code build-info.properties} is the core {@code
 * [java.build-info]} table's, written into the classes tree the Boot jar nests.
 */
public final class SpringBootPlugin implements Plugin, BuildExtension, PackageExtension {

    private static final String AOT_PROCESSOR = "org.springframework.boot.SpringApplicationAotProcessor";

    /** The artifacts of Boot's jarmode tools, one a release; the plugin's manifest says which is fetched. */
    private static final List<String> TOOLS_EXTRAS =
            List.of("spring-boot-jarmode-tools", "spring-boot-jarmode-layertools");

    private static final String BOOT_GROUP = "org.springframework.boot";

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-spring-boot", "##JKSB:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void build(BuildContext ctx) {
        PluginConfig boot = ctx.config();
        // AOT gate: explicit aot = true, or auto when the project is built as a native image.
        if (boot.bool("aot").orElse(ctx.project().nativeDeclared())) {
            // The AOT run forks in the module directory, and Spring reads application.* and each
            // profile's application-<profile>.* from it and from config/ and the directories in
            // config/ there: those are keyed, present or not.
            ctx.named("spring-aot")
                    .inputs(
                            In.classes(),
                            In.runtimeClasspath(),
                            In.config(),
                            In.projectFiles("application*.properties"),
                            In.projectFiles("application*.xml"),
                            In.projectFiles("application*.yml"),
                            In.projectFiles("application*.yaml"),
                            In.projectFiles("config"))
                    .outputs("classes", "resources", "sources")
                    .contributesClasses("classes")
                    .contributesResources("resources")
                    .run(SpringBootPlugin::runAot);
        }
    }

    @Override
    public void pack(PackageContext ctx) {
        ctx.inputs(
                        In.classes(),
                        In.runtimeEntries(),
                        In.stepOutput("spring-aot"),
                        In.stepOutput(In.NODE_CLASSPATH),
                        In.config())
                .produce("boot-jar", SpringBootPlugin::produceBootJar);
    }

    // ---- spring-aot step --------------------------------------------------------------------

    private static void runAot(TaskExec exec) throws Exception {
        String startClass = exec.project().mainClass();
        if (startClass == null || startClass.isBlank()) {
            throw new IOException("no main class for Spring AOT; set [java.application] main = \"...\"");
        }
        exec.label("Spring AOT processing (" + startClass + ")");
        Path sources = exec.outputDir("sources");
        Path classes = exec.outputDir("classes");
        Path resources = exec.outputDir("resources");

        List<Path> classpath = new ArrayList<>();
        classpath.add(exec.classesDir());
        classpath.addAll(exec.runtimeClasspath());

        // The processor's JVM flags come before the classpath: a library the application boots
        // with may need an --add-opens the plain `java -jar` gets from its launcher.
        List<String> jvmArgs = exec.config().stringList("aot-jvm-args");
        TaskExec.ToolRun.Result run = exec.java()
                .args(jvmArgs)
                .classpath(classpath)
                .mainClass(AOT_PROCESSOR)
                .arg(startClass)
                .arg(sources.toString())
                .arg(resources.toString())
                .arg(classes.toString())
                .arg(exec.project().group())
                .arg(exec.project().name())
                .args(exec.config().stringList("aot-args"))
                .cwd(exec.moduleDir())
                .run();
        if (run.exit() != 0) {
            throw new IOException(AotFailure.message(
                    run.exit(),
                    run.output(),
                    new AotFailure.Invocation(AOT_PROCESSOR, jvmArgs, startClass, classpath.size())));
        }

        // Compile the generated sources into the generated-classes dir (alongside the
        // processor-emitted proxy classes), against app classes + the same classpath.
        List<Path> aotSources = new ArrayList<>();
        PathUtil.forEachRegularFile(sources, (p, attrs) -> {
            if (p.getFileName().toString().endsWith(".java")) aotSources.add(p);
        });
        if (!aotSources.isEmpty()) {
            List<Path> compileCp = new ArrayList<>(classpath);
            compileCp.add(classes);
            TaskExec.ToolRun javac = exec.tool("javac")
                    .arg("--release")
                    .arg(Integer.toString(exec.project().javaRelease()))
                    .classpath(compileCp)
                    .arg("-parameters")
                    // Generated code alone: a processor on the application's class path is not for it.
                    .arg("-proc:none")
                    .arg("-d")
                    .arg(classes.toString());
            for (Path src : aotSources) javac.arg(src.toString());
            TaskExec.ToolRun.Result compile = javac.run();
            if (compile.exit() != 0) {
                throw new IOException(
                        "compiling Spring AOT generated sources failed:\n" + AotFailure.tail(compile.output()));
            }
        }
    }

    // ---- boot-jar packager ------------------------------------------------------------------

    static void produceBootJar(PackageIo io) throws Exception {
        PluginConfig boot = io.config();
        BootJarInputs inputs = BootJarInputs.read(io);
        List<BootJarPackager.Lib> libs = new ArrayList<>(inputs.libs());
        if (boot.bool("include-tools", true)) {
            for (String artifact : TOOLS_EXTRAS) {
                Path tools = io.extra(artifact).orElse(null);
                if (tools == null) continue;
                libs.add(new BootJarPackager.Lib(toolsFileName(artifact, tools), tools, false, BOOT_GROUP));
            }
        }

        byte[] sbom = new byte[0];
        Path sbomFile = io.extra("sbom").orElse(null);
        if (sbomFile != null && Files.isRegularFile(sbomFile)) sbom = Files.readAllBytes(sbomFile);

        // AOT output roots in merge order: generated classes, then hint resources.
        List<Path> aotDirs = new ArrayList<>();
        io.stepOutput("spring-aot").ifPresent(root -> {
            for (String rel : List.of("classes", "resources")) {
                Path dir = root.resolve(rel);
                if (Files.isDirectory(dir)) aotDirs.add(dir);
            }
        });
        // A jar carrying AOT artifacts the runtime never reads is paid-for dead weight: Boot
        // only uses them under spring.aot.enabled=true, which nothing sets on a plain
        // `java -jar`. SpringProperties reads classpath-root spring.properties, so
        // activation can ship inside the jar. App files win collisions in the packager, so a
        // user-authored spring.properties is respected — with a warning when it forgot the key.
        Path activate = null;
        if (!aotDirs.isEmpty()) {
            Path userProps = io.classesDir().resolve("spring.properties");
            if (!Files.isRegularFile(userProps)) {
                activate = Files.createDirectories(io.artifactPath().resolveSibling(".jk-aot-activate"));
                Files.writeString(
                        activate.resolve("spring.properties"),
                        "# Written by jk: activate the AOT artifacts built into this jar.\n"
                                + "spring.aot.enabled=true\n");
                aotDirs.add(activate);
            } else if (!Files.readString(userProps).contains("spring.aot.enabled")) {
                io.label("warning: AOT output unused; add spring.aot.enabled=true to spring.properties");
            }
        }

        // The module's own node build, staged under its classpath root, merges after the classes.
        io.stepOutput(In.NODE_CLASSPATH).filter(Files::isDirectory).ifPresent(aotDirs::add);

        io.label("package " + io.artifactPath().getFileName() + " (boot)");
        Map<String, String> attributes = new LinkedHashMap<>(io.project().manifest());
        try {
            new BootJarPackager()
                    .packageBootJar(new BootJarPackager.BootJarRequest(
                                    io.classesDir(),
                                    libs,
                                    inputs.loaderJar(),
                                    io.artifactPath(),
                                    inputs.startClass(),
                                    inputs.bootVersion(),
                                    attributes,
                                    sbom,
                                    aotDirs,
                                    0L)
                            .askedBy(io));
        } finally {
            // The staged spring.properties lives in the jar; the directory is not an output.
            PathUtil.deleteRecursively(activate);
        }
    }

    /**
     * {@code <artifact>-<version>.jar}, the name {@code bootJar} nests it under. The
     * tools jar resolves against its own selector, so its version is read off the bytes that
     * arrived — the jar's {@code Implementation-Version} — never off the closure's Boot version.
     * A jar that does not state one is nested unversioned.
     */
    static String toolsFileName(String artifact, Path tools) throws IOException {
        try (JarFile jf = new JarFile(tools.toFile(), false)) {
            Manifest manifest = jf.getManifest();
            String version = manifest == null
                    ? null
                    : manifest.getMainAttributes().getValue(Attributes.Name.IMPLEMENTATION_VERSION);
            return version == null || version.isBlank() ? artifact + ".jar" : artifact + "-" + version + ".jar";
        }
    }
}
