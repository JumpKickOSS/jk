// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.protobuf;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildContext;
import cc.jumpkick.plugin.build.BuildExtension;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.TaskSpec;
import java.util.ArrayList;
import java.util.List;

/**
 * The protobuf build plugin's code layer: a COMPILE-phase contribution — a {@code protoc} step
 * (before COMPILE) that runs the provisioned protoc binary, and every protoc plugin a
 * {@code [java.protobuf.<id>]} entry names, over the module's proto sources and contributes the
 * generated Java to the compiler's source set. The engine fingerprints the declared inputs (the
 * proto dir, the proto dirs of the workspace siblings the module depends on, config, the runtime
 * and compile classpaths whose jars may carry importable protos, the fetched binaries) and skips
 * the body on a cache hit — no plugin-side staleness logic. {@code [java.protobuf] test-src} adds a
 * {@code protoc-test} step whose Java the test compile alone reads.
 */
public final class ProtoCompiler implements Plugin, BuildExtension {

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-protobuf", "##JKPB:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void build(BuildContext ctx) {
        List<String> main = ProtocStep.roots(ctx.config());
        List<String> tests = ProtocStep.testRoots(ctx.config());
        if (!main.isEmpty()) {
            ctx.named("protoc")
                    .inputs(inputs(main, List.of()))
                    .outputs("gen")
                    .contributesSources("gen")
                    .run(ProtocStep::run);
        }
        // The test protos (protobuf-maven-plugin's test-compile): a step of their own, whose Java
        // only the test compile reads; the main roots ride along as their include path.
        if (!tests.isEmpty()) {
            ctx.task(TaskSpec.named("protoc-test")
                    .inputs(inputs(tests, main))
                    .outputs(ProtocStep.TEST_GEN)
                    .contributesTestSources(ProtocStep.TEST_GEN)
                    .run(ProtocStep::runTests));
        }
    }

    /** A protoc step's inputs: its roots, then the include roots, the siblings' and the classpaths' protos, the config. */
    private static In[] inputs(List<String> roots, List<String> includes) {
        List<In> inputs = new ArrayList<>();
        for (String root : roots) inputs.add(In.projectFiles(root));
        for (String root : includes) inputs.add(In.projectFiles(root));
        inputs.add(In.siblingProjectFiles("src"));
        inputs.add(In.config());
        inputs.add(In.runtimeClasspath());
        inputs.add(In.compileClasspath());
        return inputs.toArray(In[]::new);
    }
}
