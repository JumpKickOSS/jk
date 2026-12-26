// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.asyncapi;

import cc.jumpkick.avro.AvroMain;
import cc.jumpkick.generate.GeneratorEntry;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildContext;
import cc.jumpkick.plugin.build.BuildExtension;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * The AsyncAPI preset's code layer: {@code [java.asyncapi]} becomes one {@link GeneratorEntry}, {@link
 * AsyncApiMain} over jsonschema2pojo's closure and the module's AsyncAPI documents, into the
 * generate stage, contributed as sources, run by the generator plugin's step. With {@code avro},
 * {@link AvroMain} rides on the classpath beside the Avro compiler for the Avro payloads.
 */
public final class AsyncApiPreset implements Plugin, BuildExtension {

    static final String TOOL = "jsonschema2pojo-cli";

    static final String TOOL_COORDINATE = "org.jsonschema2pojo:jsonschema2pojo-cli";

    static final String DEFAULT_SRC = "src/main/asyncapi/asyncapi.yaml";

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-asyncapi", "##JKASYNCAPI:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void build(BuildContext ctx) {
        ctx.task(entry(ctx.config(), List.of(ToolJars.codeSource(AsyncApiPreset.class)))
                .task());
    }

    /**
     * The generator entry the table expands to: the documents as the inputs, the keys as
     * jsonschema2pojo's flags, keyed on what the documents refer to.
     */
    static GeneratorEntry entry(PluginConfig config, List<Path> classpath) {
        List<String> src = config.stringList("src");
        if (src.isEmpty()) src = List.of(DEFAULT_SRC);
        List<String> args = new ArrayList<>(List.of("-t", "${out}"));
        args.addAll(List.of(
                "-a", config.stringOpt("annotation-style").orElse("jackson").toUpperCase(Locale.ROOT)));
        config.stringOpt("package").ifPresent(p -> args.addAll(List.of("-p", p)));
        config.stringOpt("date-time-type").ifPresent(t -> args.addAll(List.of("-dtt", t)));
        if (config.bool("jsr303", false)) args.add("-303");
        if (config.bool("jakarta-validation", false)) args.add("--useJakartaValidation");
        if (config.bool("additional-properties", true)) args.add("-D");
        if (config.stringOpt("avro").isPresent()) args.add(AsyncApiMain.AVRO);
        if (config.stringOpt("protobuf").isPresent()) {
            args.addAll(List.of(
                    AsyncApiMain.PROTOC, "${extra:protoc}", AsyncApiMain.PROTOBUF_JAVA, "${extra:protobuf-java}"));
        }
        args.addAll(List.of(AsyncApiMain.MODULE, "${module.dir}"));
        args.add("--");
        args.add("${inputs}");
        return new GeneratorEntry(
                "asyncapi",
                TOOL,
                TOOL_COORDINATE,
                AsyncApiMain.class.getName(),
                src,
                null,
                args,
                GeneratorEntry.Contribution.SOURCES,
                "generated/asyncapi",
                withAvroMain(classpath),
                List.of(),
                null,
                src.stream()
                        .flatMap(s -> GeneratorEntry.referencedFrom(s).stream())
                        .distinct()
                        .toList());
    }

    /** {@code classpath} and the jar carrying {@link AvroMain}, which compiles the Avro payloads. */
    static List<Path> withAvroMain(List<Path> classpath) {
        List<Path> out = new ArrayList<>(classpath);
        Path jar = ToolJars.codeSource(AvroMain.class);
        if (!out.contains(jar)) out.add(jar);
        return out;
    }
}
