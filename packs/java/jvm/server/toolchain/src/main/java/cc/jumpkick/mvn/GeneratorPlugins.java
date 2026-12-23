// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.UserConfigEditor;
import cc.jumpkick.model.PluginConfig;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The code generators. {@code openapi-generator-maven-plugin} is the {@code [java.openapi]} preset:
 * {@code <inputSpec>} is {@code spec}, {@code <generatorName>} is {@code generator}, the model
 * package's root is {@code package} with an api, model or invoker package it does not derive as
 * its own key, {@code <configOptions>} and
 * {@code <additionalProperties>} are {@code options}, and the plugin's version is the CLI's. A spec
 * the POM reads over HTTP is fetched into {@code api/} once, since a generator step's inputs are
 * files whose content is the step's cache key. What the preset has no key for is a row naming
 * the option. The generator's output directory is reported back so the {@code add-source} that
 * put it on Maven's compile path is not written as an {@code extra-src} root.
 * {@code protobuf-maven-plugin} is {@link ProtobufPlugin}'s {@code [java.protobuf]} table,
 * {@code localizer-maven-plugin} {@link LocalizerPlugin}'s {@code [java.localizer]}, {@code antlr4-maven-plugin}
 * {@link AntlrPlugin}'s {@code [java.antlr]}, {@code maven-hpi-plugin}'s taglib goal {@link TaglibPlugin}'s
 * {@code [java.taglib]}, {@code avro-maven-plugin} {@link AvroPlugin}'s {@code [java.avro]}, the JAXB compiler
 * plugins {@link JaxbPlugin}'s {@code [java.jaxb]}, {@code jooq-codegen-maven} {@link JooqPlugin}'s
 * {@code [java.jooq]}, {@code wire-maven-plugin} {@link WirePlugin}'s
 * {@code [generate.wire]} entry, {@code kafka-schema-registry-maven-plugin} {@link SchemaRegistryPlugin}'s
 * {@code [java.schema-registry]}, {@code jsonschema2pojo-maven-plugin} {@link JsonSchemaPlugin}'s
 * {@code [java.json-schema]}, the AsyncAPI generators {@link AsyncApiPlugins}' {@code [java.asyncapi]}; the
 * GraphQL codegen plugins are a row naming the recipe.
 */
final class GeneratorPlugins {

    static final String OPENAPI = "openapi-generator-maven-plugin";

    /**
     * The generator tables a POM's plugins add, and the module-relative output roots the POM's
     * generators fill, each with what an {@code add-source} root inside it is (the build-helper row).
     */
    record Generators(
            @Nullable PluginConfig openapi,
            @Nullable PluginConfig protobuf,
            @Nullable PluginConfig localizer,
            @Nullable PluginConfig antlr,
            @Nullable PluginConfig taglib,
            @Nullable PluginConfig jenkinsTest,
            @Nullable PluginConfig avro,
            @Nullable PluginConfig jaxb,
            @Nullable PluginConfig jooq,
            @Nullable PluginConfig generate,
            @Nullable PluginConfig schemaRegistry,
            @Nullable PluginConfig jsonSchema,
            @Nullable PluginConfig asyncApi,
            /** The registry's credential table; null when the build sends none. */
            UserConfigEditor.@Nullable CredentialTable registryCredential,
            Map<String, String> outputRoots,
            /** Plugins another mapping consumed, which get no "not imported" row of their own. */
            Set<String> consumedPlugins) {

        /** Every table the POM's generators add, in declaration order, the absent ones left out. */
        List<PluginConfig> tables() {
            List<PluginConfig> tables = new ArrayList<>();
            for (PluginConfig table : new PluginConfig[] {
                openapi,
                protobuf,
                localizer,
                antlr,
                taglib,
                jenkinsTest,
                avro,
                jaxb,
                jooq,
                generate,
                schemaRegistry,
                jsonSchema,
                asyncApi
            }) {
                if (table != null) tables.add(table);
            }
            return tables;
        }
    }

    private static final String DGS_CODEGEN = "graphqlcodegen-maven-plugin";
    private static final String GRAPHQL_JAVA_CODEGEN = "graphql-codegen-maven-plugin";

    /** What an {@code add-source} root inside the OpenAPI output is, for the build-helper row. */
    private static final String OPENAPI_ADD_SOURCE_ROW = "the [java.openapi] output; no extra-src needed";

    /** The {@code <configuration>} children the preset's keys cover; anything else is a row. */
    private static final Set<String> COVERED = Set.of(
            "inputSpec",
            "generatorName",
            "output",
            "apiPackage",
            "modelPackage",
            "invokerPackage",
            "packageName",
            "configOptions",
            "additionalProperties",
            "library",
            "modelNamePrefix",
            "modelNameSuffix",
            "importMappings",
            "typeMappings");

    private static final String DEFAULT_OUTPUT = "target/generated-sources/openapi";

    private GeneratorPlugins() {}

    static Generators map(Model model, PomImporter.RemoteFile remote, ImportReport.Builder report) {
        Map<String, String> outputRoots = new LinkedHashMap<>();
        PluginConfig openapi = null;
        Optional<Plugin> plugin = PluginFacts.plugin(model, OPENAPI);
        if (plugin.isPresent()) {
            Path baseDir = model.getProjectDirectory() == null
                    ? null
                    : model.getProjectDirectory().toPath();
            List<Xpp3Dom> configs = generateConfigs(plugin.get(), report);
            String output = value(configs, "output");
            String outputRoot = output == null ? DEFAULT_OUTPUT : SourceTreePlugins.moduleRelative(output, baseDir);
            outputRoots.put(outputRoot, OPENAPI_ADD_SOURCE_ROW);
            openapi = mapOpenApi(plugin.get(), configs, baseDir, remote, report);
        }
        LocalizerPlugin.Mapped localizer = LocalizerPlugin.map(model, report);
        outputRoots.putAll(localizer.outputRoots());
        ProtobufPlugin.Mapped protobuf = ProtobufPlugin.map(model, report);
        outputRoots.putAll(protobuf.outputRoots());
        AntlrPlugin.Mapped antlr = AntlrPlugin.map(model, report);
        outputRoots.putAll(antlr.outputRoots());
        TaglibPlugin.Mapped taglib = TaglibPlugin.map(model, report);
        outputRoots.putAll(taglib.outputRoots());
        AvroPlugin.Mapped avro = AvroPlugin.map(model, report);
        outputRoots.putAll(avro.outputRoots());
        AsyncApiPlugins.Mapped asyncApi = AsyncApiPlugins.map(model, report);
        outputRoots.putAll(asyncApi.outputRoots());
        JsonSchemaPlugin.Mapped jsonSchema = JsonSchemaPlugin.map(model, report);
        outputRoots.putAll(jsonSchema.outputRoots());
        SchemaRegistryPlugin.Mapped registry = SchemaRegistryPlugin.map(model, report);
        PluginConfig avroTable = avro.table();
        // Schemas the registry plugin downloads come from the store; [java.avro] keeps its own root.
        if (avroTable != null
                && registry.output() != null
                && registry.output().equals(avroTable.values().get("src"))) {
            Map<String, Object> values = new LinkedHashMap<>(avroTable.values());
            values.remove("src");
            avroTable = new PluginConfig("avro", values);
        }
        JaxbPlugin.Mapped jaxb = JaxbPlugin.map(model, report);
        outputRoots.putAll(jaxb.outputRoots());
        JooqPlugin.Mapped jooq = JooqPlugin.map(model, report);
        outputRoots.putAll(jooq.outputRoots());
        WirePlugin.Mapped wire = WirePlugin.map(model, report);
        outputRoots.putAll(wire.outputRoots());
        PluginConfig generate = wire.entry() == null
                ? null
                : new PluginConfig("generator", Map.of(PluginConfig.ENTRIES, Map.of(WirePlugin.ENTRY, wire.entry())));
        reportGraphQl(model, report);
        Set<String> consumed = new LinkedHashSet<>(wire.consumed());
        consumed.addAll(taglib.consumed());
        consumed.addAll(protobuf.consumed());
        return new Generators(
                openapi,
                protobuf.table(),
                localizer.table(),
                antlr.table(),
                taglib.table(),
                taglib.testPlugins(),
                avroTable,
                jaxb.table(),
                jooq.table(),
                generate,
                registry.table(),
                jsonSchema.table(),
                asyncApi.table(),
                registry.credential(),
                Collections.unmodifiableMap(outputRoots),
                Collections.unmodifiableSet(consumed));
    }

    /** The GraphQL code generators: a row each naming where the step lands. */
    private static void reportGraphQl(Model model, ImportReport.Builder report) {
        if (PluginFacts.plugin(model, DGS_CODEGEN).isPresent()) {
            report.warning(DGS_CODEGEN + ": not imported; write a [java.generate.<name>] entry"
                    + " (docs/user/generate.md, GraphQL)");
        }
        if (PluginFacts.plugin(model, GRAPHQL_JAVA_CODEGEN).isPresent()) {
            report.warning(GRAPHQL_JAVA_CODEGEN + ": not imported; no CLI to run, keep it under jk mvn");
        }
    }

    /**
     * The plugin's configuration followed by its first {@code generate} execution's, so the
     * execution's values win; a second {@code generate} execution is a row, since one
     * {@code [java.openapi]} table runs the generator once.
     */
    private static List<Xpp3Dom> generateConfigs(Plugin plugin, ImportReport.Builder report) {
        List<Xpp3Dom> configs = new ArrayList<>();
        if (plugin.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        List<String> others = new ArrayList<>();
        boolean taken = false;
        for (PluginExecution execution : plugin.getExecutions()) {
            if (!execution.getGoals().contains("generate")) continue;
            if (taken) {
                others.add(execution.getId());
                continue;
            }
            taken = true;
            if (execution.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        }
        if (!others.isEmpty()) {
            report.warning(OPENAPI + " executions " + String.join(", ", others)
                    + ": not imported; [java.openapi] is one run, add a [java.generate.<name>] entry each");
        }
        return configs;
    }

    private static @Nullable PluginConfig mapOpenApi(
            Plugin plugin,
            List<Xpp3Dom> configs,
            @Nullable Path baseDir,
            PomImporter.RemoteFile remote,
            ImportReport.Builder report) {
        String inputSpec = value(configs, "inputSpec");
        String generator = value(configs, "generatorName");
        if (inputSpec == null || generator == null) {
            report.error(OPENAPI + ": no resolvable <"
                    + (inputSpec == null ? "inputSpec" : "generatorName")
                    + ">; no [java.openapi] written");
            return null;
        }
        Map<String, Object> values = new LinkedHashMap<>();
        values.put("spec", spec(inputSpec, baseDir, remote, report));
        values.put("generator", generator);
        values.putAll(packages(configs, report));
        String version = PluginFacts.usable(plugin.getVersion());
        if (version != null) {
            values.put("version", version);
        } else {
            report.warning(OPENAPI + ": no version; [java.openapi] version = latest, pinned by jk lock");
        }
        Map<String, String> options = options(configs);
        if (!options.isEmpty()) values.put("options", options);
        for (String[] key : new String[][] {
            {"library", "library"}, {"modelNamePrefix", "model-name-prefix"}, {"modelNameSuffix", "model-name-suffix"}
        }) {
            String v = value(configs, key[0]);
            if (v != null) values.put(key[1], v);
        }
        Map<String, String> imports = mappings(configs, "importMappings");
        if (!imports.isEmpty()) values.put("import-mappings", imports);
        Map<String, String> types = mappings(configs, "typeMappings");
        if (!types.isEmpty()) values.put("type-mappings", types);
        reportUncovered(configs, report);
        if ("spring".equals(generator)) {
            report.warning(
                    "[java.openapi] spring generator: JumpKick's defaults drop springdoc, swagger and JsonNullable;"
                            + " set them in options if needed");
        }
        return new PluginConfig("openapi", values);
    }

    /**
     * The module-relative spec path. A {@code file} path is relativized; an {@code http(s)} URL is
     * fetched into {@code api/<file>} beside the manifest (kept when already there), and the row
     * says so — or says what to download when the fetch fails.
     */
    private static String spec(
            String inputSpec, @Nullable Path baseDir, PomImporter.RemoteFile remote, ImportReport.Builder report) {
        String lower = inputSpec.toLowerCase(Locale.ROOT);
        if (!lower.startsWith("http://") && !lower.startsWith("https://")) {
            return SourceTreePlugins.moduleRelative(inputSpec, baseDir);
        }
        String file = inputSpec.substring(inputSpec.lastIndexOf('/') + 1);
        if (file.isBlank() || file.contains("?")) file = "openapi.yaml";
        String spec = "api/" + file;
        if (baseDir != null && Files.exists(baseDir.resolve(spec))) {
            report.warning("<inputSpec> " + inputSpec + ": using existing " + spec + "; URL not fetched");
            return spec;
        }
        try {
            byte[] body = remote.fetch(URI.create(inputSpec));
            if (baseDir == null) throw new IOException("the POM has no directory to write into");
            Path target = baseDir.resolve(spec);
            Files.createDirectories(target.getParent());
            Files.write(target, body);
            report.warning("<inputSpec> " + inputSpec + ": fetched to " + spec + "; check it in");
        } catch (IOException e) {
            report.error("<inputSpec> " + inputSpec + ": fetch failed (" + e.getMessage() + "); save it to " + spec
                    + " before building");
        }
        return spec;
    }

    /**
     * {@code package} is the root: the model package without its {@code .model}, else the api
     * package, else the invoker package. An api, model or invoker package that root does not
     * derive is written as its own key; a {@code <packageName>} the root does not equal is a row.
     */
    private static Map<String, String> packages(List<Xpp3Dom> configs, ImportReport.Builder report) {
        String api = value(configs, "apiPackage");
        String model = value(configs, "modelPackage");
        String invoker = value(configs, "invokerPackage");
        String packageName = value(configs, "packageName");
        String pkg = model == null ? null : model.endsWith(".model") ? model.substring(0, model.length() - 6) : model;
        if (pkg == null) pkg = api;
        if (pkg == null) pkg = invoker != null ? invoker : packageName;
        Map<String, String> keys = new LinkedHashMap<>();
        if (pkg == null) return keys;
        keys.put("package", pkg);
        if (api != null && !api.equals(pkg)) keys.put("api-package", api);
        if (model != null && !model.equals(pkg + ".model")) keys.put("model-package", model);
        if (invoker != null && !invoker.equals(pkg)) keys.put("invoker-package", invoker);
        if (packageName != null && !packageName.equals(pkg)) {
            report.warning("<packageName> " + packageName + ": not imported; package is " + pkg);
        }
        return keys;
    }

    /** {@code <configOptions>} children and {@code <additionalProperties>} pairs, in declaration order. */
    private static Map<String, String> options(List<Xpp3Dom> configs) {
        Map<String, String> options = new LinkedHashMap<>();
        for (Xpp3Dom config : configs) {
            Xpp3Dom configOptions = config.getChild("configOptions");
            if (configOptions != null) {
                for (Xpp3Dom option : configOptions.getChildren()) {
                    String value = PluginFacts.usable(option.getValue());
                    if (value != null) options.put(option.getName(), value);
                }
            }
            String additional = PluginFacts.child(config, "additionalProperties");
            if (additional == null) continue;
            for (String pair : additional.split(",")) {
                int eq = pair.indexOf('=');
                if (eq > 0)
                    options.put(
                            pair.substring(0, eq).trim(), pair.substring(eq + 1).trim());
            }
        }
        return options;
    }

    /**
     * {@code <importMappings>} / {@code <typeMappings>}: {@code name=value} children, or one
     * comma-separated value, in declaration order.
     */
    private static Map<String, String> mappings(List<Xpp3Dom> configs, String element) {
        Map<String, String> out = new LinkedHashMap<>();
        for (Xpp3Dom config : configs) {
            Xpp3Dom list = config.getChild(element);
            if (list == null) continue;
            List<String> entries = new ArrayList<>();
            for (Xpp3Dom child : list.getChildren()) {
                String v = PluginFacts.usable(child.getValue());
                if (v != null) entries.add(v);
            }
            String inline = PluginFacts.usable(list.getValue());
            if (list.getChildCount() == 0 && inline != null) entries.add(inline);
            for (String entry : entries) {
                for (String pair : entry.split(",")) {
                    int eq = pair.indexOf('=');
                    if (eq > 0)
                        out.put(
                                pair.substring(0, eq).trim(),
                                pair.substring(eq + 1).trim());
                }
            }
        }
        return out;
    }

    /** Every configuration element the preset has no key for, as one row. */
    private static void reportUncovered(List<Xpp3Dom> configs, ImportReport.Builder report) {
        Set<String> names = new LinkedHashSet<>();
        for (Xpp3Dom config : configs) {
            for (Xpp3Dom child : config.getChildren()) {
                if (!COVERED.contains(child.getName())) names.add("<" + child.getName() + ">");
            }
        }
        if (names.isEmpty()) return;
        report.warning(OPENAPI + " " + String.join(", ", names)
                + ": not imported; use a [java.generate.<name>] entry for other arguments");
    }

    /** The last usable value of {@code name} across {@code configs}, so an execution's wins over the plugin's. */
    private static @Nullable String value(List<Xpp3Dom> configs, String name) {
        String found = null;
        for (Xpp3Dom config : configs) {
            String v = PluginFacts.child(config, name);
            if (v != null) found = v;
        }
        return found;
    }
}
