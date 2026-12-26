// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import cc.jumpkick.engine.plugin.PluginLoader;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * The Groovy half of a worker compile: what a spec tells {@code
 * jk-groovy-compiler} that it does not tell {@code jk-kotlin-compiler}. groovyc takes no project
 * JDK — there is no {@code -jdk-home} here and no {@code javaHome} on {@link GroovycRequest} —
 * and it has a joint-compilation pass Kotlin does not: {@code stubsOut} is its scratch, the
 * {@code SOURCE} lines already carry the roots' Java neighborhood ({@link GroovycInputs}), and the
 * processor path rides along so the swept javac pass runs the same annotation processors jk's real
 * javac lane does.
 */
public final class GroovycSpec {

    private GroovycSpec() {}

    /** Render the request into the unified JSONL plugin spec. */
    public static Path write(GroovycRequest request) throws IOException {
        Classpaths.requireArchivesOnDisk(request.classpath(), "the groovyc classpath");
        SpecWriter sw = new SpecWriter()
                .op(PluginProtocol.OP_COMPILE, null, "jk-groovy-compiler")
                .configString("jvmTarget", String.valueOf(request.jvmTarget()));
        Map<String, Path> layout = new LinkedHashMap<>();
        layout.put("classesDir", request.outputDir());
        if (request.workDir() != null) layout.put("workdir", request.workDir());
        sw.layout(layout);
        if (request.stubsOut() != null) sw.extra("stubsOut", request.stubsOut());
        // SOURCE carries the whole joint compile set (explicit sources plus the roots' .java
        // neighborhood) — exactly what ActionKey.forGroovyc hashed. The worker compiles
        // spec.sources() verbatim and never walks a tree.
        for (Path src : GroovycInputs.compileSet(request)) sw.source(src);
        for (Path cp : request.classpath()) sw.cp(cp, PluginProtocol.ROLE_COMPILE);
        for (Path pp : request.processorPath()) sw.cp(pp, PluginProtocol.ROLE_PROCESSOR);
        for (String arg : request.extraArgs()) sw.arg(arg);
        Path spec = HostTemp.file("groovyc", ".spec");
        Files.write(spec, sw.lines(), StandardCharsets.UTF_8);
        PluginLoader.sealNetworkPolicy(spec);
        return spec;
    }
}
