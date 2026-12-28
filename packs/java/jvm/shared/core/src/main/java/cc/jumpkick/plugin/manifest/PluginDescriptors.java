// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.JkVersion;
import java.nio.file.InvalidPathException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/** Parses {@code jk-plugin.toml} manifests (engine-side; tomlj). */
public final class PluginDescriptors {

    private PluginDescriptors() {}

    public static PluginDescriptor parse(String toml, String displayPath) {
        return parse(toml, displayPath, true);
    }

    /**
     * @param enforceJkCompat when false, {@code jk-compat} is recorded but not checked against
     *     this jk (lock writes the floor into {@code jk-min} instead).
     */
    public static PluginDescriptor parse(String toml, String displayPath, boolean enforceJkCompat) {
        TomlParseResult result = Toml.parse(toml);
        if (result.hasErrors()) {
            throw new JkBuildParseException(displayPath + " has invalid TOML: "
                    + result.errors().getFirst().getMessage());
        }
        TomlTable plugin = result.getTable("plugin");
        if (plugin == null) {
            throw new JkBuildParseException(displayPath + " is missing the required [plugin] table");
        }
        String id = requireString(plugin, "id", displayPath + ".plugin");
        String table = requireString(plugin, "table", displayPath + ".plugin");
        String version = plugin.getString("version");
        String jkCompat = plugin.getString("jk-compat");
        if (enforceJkCompat) requireJkCompat(id, jkCompat);
        String sdk = plugin.getString("sdk");
        if (sdk != null && sdk.isBlank()) {
            throw new JkBuildParseException(
                    displayPath + ".plugin.sdk must be a jk-plugin-sdk version, e.g. \"" + JkVersion.VERSION + "\"");
        }

        Map<String, PluginDescriptor.SchemaKey> schema =
                parseSchemaKeys(result.getTable("schema"), displayPath + ".schema");

        // [sub-schema.<name>]: named key sets for nested-table groups (build types, signing).
        Map<String, Map<String, PluginDescriptor.SchemaKey>> subSchemas = new LinkedHashMap<>();
        TomlTable subSchemaRoot = result.getTable("sub-schema");
        if (subSchemaRoot != null) {
            for (String name : subSchemaRoot.keySet()) {
                Object raw = subSchemaRoot.get(List.of(name));
                if (!(raw instanceof TomlTable spec)) {
                    throw new JkBuildParseException(displayPath + ".sub-schema." + name + " must be a table");
                }
                subSchemas.put(name, parseSchemaKeys(spec, displayPath + ".sub-schema." + name));
            }
        }

        // [sub-tables.<table>]: nested-table groups on the owned table; optionally variant axes.
        Map<String, PluginDescriptor.SubTable> subTables = new LinkedHashMap<>();
        TomlTable subTableRoot = result.getTable("sub-tables");
        if (subTableRoot != null) {
            for (String name : subTableRoot.keySet()) {
                Object raw = subTableRoot.get(List.of(name));
                if (!(raw instanceof TomlTable spec)) {
                    throw new JkBuildParseException(displayPath + ".sub-tables." + name + " must be a table");
                }
                String where = displayPath + ".sub-tables." + name;
                String schemaRef = spec.getString("schema");
                if (schemaRef == null || !subSchemas.containsKey(schemaRef)) {
                    throw new JkBuildParseException(
                            where + " requires schema = \"<name>\" naming a declared [sub-schema.<name>]");
                }
                // A same-named [schema] key is the REFERENCE spelling (signing = "release") — legal,
                // because TOML itself forbids one key being both a string and a table: a module
                // either declares [<table>.<group>.<name>] definitions or sets the string.
                if (schema.containsKey(name) && !stringShaped(schema.get(name).type())) {
                    throw new JkBuildParseException(where + " collides with a non-string [schema] key");
                }
                if (spec.contains("variant-axis") || spec.contains("dimensioned")) {
                    throw new JkBuildParseException(where + ": declare variant axes in [java.variants]");
                }
                subTables.put(name, new PluginDescriptor.SubTable(name, schemaRef));
            }
        }

        if (result.getTable("scaffold") != null) {
            throw new JkBuildParseException(displayPath
                    + ": [scaffold] is not supported; ship Giter8 trees under templates/<lang>/<framework>/<name>.g8/");
        }

        // [entries]: every [<table>.<name>] sub-table of the owned table is one entry of the
        // named sub-schema — a table of things ([generate.api], [generate.grammar]) rather than a
        // table of keys.
        String entrySchema = null;
        Set<String> entryKeys = null;
        TomlTable entries = result.getTable("entries");
        if (entries != null) {
            entrySchema = entries.getString("schema");
            Map<String, PluginDescriptor.SchemaKey> keys = entrySchema == null ? null : subSchemas.get(entrySchema);
            if (keys == null) {
                throw new JkBuildParseException(
                        displayPath + ".entries requires schema = \"<name>\" naming a declared [sub-schema.<name>]");
            }
            if (keys.containsKey(Interpolation.ENTRY_NAME)) {
                throw new JkBuildParseException(displayPath + ".sub-schema." + entrySchema + " declares `"
                        + Interpolation.ENTRY_NAME + "`, which is the entry's own table name (${entry.name})");
            }
            for (PluginDescriptor.SchemaKey key : keys.values()) {
                PluginDescriptor.SchemaKey shared = key.inherit() ? schema.get(key.name()) : null;
                if (key.inherit() && (shared == null || shared.type() != key.type())) {
                    throw new JkBuildParseException(displayPath + ".sub-schema." + entrySchema + "." + key.name()
                            + " inherits, so the [schema] must declare `" + key.name() + "` with the same type");
                }
            }
            entryKeys = keys.keySet();
        }

        PluginDescriptor.Contributions contributions =
                parseContributions(result, schema.keySet(), entryKeys, displayPath);
        schema = markSelectors(schema, contributions.versionVariables("config."));
        if (entrySchema != null) {
            subSchemas.put(
                    entrySchema,
                    markSelectors(
                            Objects.requireNonNull(subSchemas.get(entrySchema)),
                            contributions.versionVariables("entry.")));
        }
        PluginDescriptor.Code code = parseCode(result, displayPath);
        PluginDescriptor.Packaging packaging = parsePackaging(result, displayPath);
        List<PluginDescriptor.GradleImport> gradleImports = GradleImports.parse(result, displayPath);
        return new PluginDescriptor(
                id,
                table,
                version,
                jkCompat,
                sdk,
                schema,
                contributions,
                code,
                packaging,
                gradleImports,
                subSchemas,
                subTables,
                entrySchema,
                ManifestDefaults.minJava(plugin, displayPath));
    }

    /** {@code schema} with every string key {@code versionKeys} names marked a version selector. */
    private static Map<String, PluginDescriptor.SchemaKey> markSelectors(
            Map<String, PluginDescriptor.SchemaKey> schema, Set<String> versionKeys) {
        Map<String, PluginDescriptor.SchemaKey> out = new LinkedHashMap<>();
        schema.forEach((name, key) -> out.put(
                name,
                versionKeys.contains(name) && key.type() == PluginDescriptor.SchemaKey.Type.STRING
                        ? key.asSelector()
                        : key));
        return out;
    }

    /** Typed schema keys from one table of {@code key = { type = "…", … }} specs. */
    private static Map<String, PluginDescriptor.SchemaKey> parseSchemaKeys(
            @Nullable TomlTable schemaTable, String where) {
        Map<String, PluginDescriptor.SchemaKey> schema = new LinkedHashMap<>();
        if (schemaTable == null) return schema;
        for (String key : schemaTable.keySet()) {
            Object raw = schemaTable.get(List.of(key));
            if (!(raw instanceof TomlTable spec)) {
                throw new JkBuildParseException(where + "." + key + " must be a table (type = \"…\", …)");
            }
            String typeRaw = spec.getString("type");
            if (typeRaw == null) {
                throw new JkBuildParseException(where + "." + key + " requires `type`");
            }
            var type = PluginDescriptor.SchemaKey.Type.parse(typeRaw, where + "." + key);
            boolean required = Boolean.TRUE.equals(spec.getBoolean("required"));
            Object defaultValue = defaultFor(spec, type, where + "." + key);
            List<String> oneOf = stringList(spec, "one-of", where + "." + key);
            String minVersion = spec.getString("min-version");
            ManifestDefaults.checkStringConstraints(where + "." + key, type, defaultValue, oneOf, minVersion);
            boolean secret = Boolean.TRUE.equals(spec.getBoolean("secret"));
            if (secret
                    && type != PluginDescriptor.SchemaKey.Type.STRING
                    && type != PluginDescriptor.SchemaKey.Type.STRING_MAP) {
                throw new JkBuildParseException(
                        where + "." + key + ": secret = true needs type = \"string\" or \"string-map\"");
            }
            schema.put(
                    key,
                    new PluginDescriptor.SchemaKey(
                            key,
                            type,
                            required,
                            defaultValue,
                            spec.getString("example"),
                            spec.getString("hint"),
                            secret,
                            Boolean.TRUE.equals(spec.getBoolean("inherit")),
                            oneOf,
                            minVersion,
                            minVersion != null));
        }
        return schema;
    }

    /** The {@code [code]} table — the plugin's worker jar carrying step/packager bodies (P3). */
    private static PluginDescriptor.@Nullable Code parseCode(TomlParseResult result, String displayPath) {
        TomlTable code = result.getTable("code");
        if (code == null) return null;
        // `worker` names a registered first-party worker jar; a third-party plugin IS its own
        // worker (the [java.plugins]-declared jar), so the key is optional here — the built-in loader
        // enforces it for manifests shipped inside jk.
        String worker = code.getString("worker");
        if (worker != null && worker.isBlank()) worker = null;
        String prefix = code.getString("protocol-prefix");
        if (prefix == null || prefix.isBlank()) {
            throw new JkBuildParseException(
                    displayPath + ".code.protocol-prefix is required (the worker's protocol line marker)");
        }
        return new PluginDescriptor.Code(worker, prefix);
    }

    /** Parse the {@code [packaging]} table. */
    private static PluginDescriptor.@Nullable Packaging parsePackaging(TomlParseResult result, String displayPath) {
        TomlTable packaging = result.getTable("packaging");
        if (packaging == null) return null;
        List<PluginDescriptor.Packaging.Variant> variants = new ArrayList<>();
        var variantArray = packaging.getArray("variant");
        if (variantArray != null) {
            for (int i = 0; i < variantArray.size(); i++) {
                TomlTable v = variantArray.getTable(i);
                if (v == null) continue;
                TomlTable when = v.getTable("when");
                if (when == null || when.getString("config") == null || when.getString("equals") == null) {
                    throw new JkBuildParseException(
                            displayPath + ".packaging.variant needs when = { config = ..., equals = ... }");
                }
                variants.add(new PluginDescriptor.Packaging.Variant(
                        new PluginDescriptor.Condition.ConfigEquals(when.getString("config"), when.getString("equals")),
                        parsePackagingTable(v, displayPath, List.of())));
            }
        }
        return parsePackagingTable(packaging, displayPath, variants);
    }

    private static Map<String, String> runSystemProperties(TomlTable packaging, String displayPath) {
        TomlTable table = packaging.getTable("run-system-properties");
        if (table == null) return Map.of();
        Map<String, String> out = new LinkedHashMap<>();
        for (String key : table.keySet()) {
            if (!(table.get(List.of(key)) instanceof String value)) {
                throw new JkBuildParseException(
                        displayPath + ".packaging.run-system-properties." + key + " must be a string");
            }
            out.put(key, value);
        }
        return Map.copyOf(out);
    }

    /** {@code [packaging] development-only}: {@code group:artifact} modules. */
    private static List<String> modules(TomlTable packaging, String key, String displayPath) {
        List<String> modules = stringList(packaging, key, displayPath + ".packaging");
        for (String module : modules) {
            if (!module.matches("[^:\\s]+:[^:\\s]+"))
                throw new JkBuildParseException(
                        displayPath + ".packaging." + key + " lists group:artifact modules — got: \"" + module + "\"");
        }
        return modules;
    }

    /** {@code [packaging] unshipped-jars}: a jar manifest's main attribute to the values that keep the jar out. */
    private static Map<String, List<String>> unshippedJars(TomlTable packaging, String displayPath) {
        TomlTable table = packaging.getTable("unshipped-jars");
        if (table == null) return Map.of();
        Map<String, List<String>> out = new TreeMap<>();
        for (String attribute : table.keySet()) {
            out.put(attribute, stringList(table, attribute, displayPath + ".packaging.unshipped-jars"));
        }
        return Collections.unmodifiableMap(out);
    }

    private static PluginDescriptor.Packaging parsePackagingTable(
            TomlTable packaging, String displayPath, List<PluginDescriptor.Packaging.Variant> variants) {
        String execMode = packaging.getString("exec-mode");
        if (execMode == null) execMode = "classpath";
        if (!List.of("jar", "classpath", "binary", "device", "none").contains(execMode)) {
            throw new JkBuildParseException(displayPath
                    + ".packaging.exec-mode must be jar, classpath, binary, device, or none — got: " + execMode);
        }
        String deployCommand = packaging.getString("deploy-command");
        String nativeImageSources =
                relativeBelow(packaging, "native-image-sources", "the packager step's output", displayPath);
        String appDir = relativeBelow(packaging, "app-dir", "the module's target/", displayPath);
        String appJar = relativeBelow(packaging, "app-jar", "app-dir", displayPath);
        if (deployCommand != null && !"device".equals(execMode)) {
            throw new JkBuildParseException(
                    displayPath + ".packaging.deploy-command only applies to exec-mode = \"device\"");
        }
        String extension = packaging.getString("artifact-extension");
        if (extension == null) extension = "jar";
        if (!extension.matches("[a-z0-9]{1,8}")) {
            throw new JkBuildParseException(displayPath
                    + ".packaging.artifact-extension must be a short lowercase extension — got: " + extension);
        }
        return new PluginDescriptor.Packaging(
                packaging.getString("packager"),
                execMode,
                Boolean.TRUE.equals(packaging.getBoolean("self-contained")),
                Boolean.TRUE.equals(packaging.getBoolean("classes-run")),
                Boolean.TRUE.equals(packaging.getBoolean("main-scan")),
                Boolean.TRUE.equals(packaging.getBoolean("own-entry-point")),
                Boolean.TRUE.equals(packaging.getBoolean("layered-image")),
                extension,
                deployCommand == null ? "" : deployCommand,
                // Default true: a packager owns the module's artifact unless it says otherwise.
                !Boolean.FALSE.equals(packaging.getBoolean("main-artifact")),
                nativeImageSources,
                Objects.requireNonNullElse(packaging.getString("native-image-step"), ""),
                appDir,
                appJar,
                runSystemProperties(packaging, displayPath),
                modules(packaging, "development-only", displayPath),
                modules(packaging, "run-only", displayPath),
                unshippedJars(packaging, displayPath),
                Boolean.TRUE.equals(packaging.getBoolean("runs-provided")),
                shipsOptional(packaging, displayPath),
                Objects.requireNonNullElse(packaging.getString("exclude-key"), ""),
                variants);
    }

    /** {@code [packaging] ships-optional = { module = "g:a", below = "4.0" }}, or null without it. */
    private static PluginDescriptor.Packaging.@Nullable ShipsOptional shipsOptional(
            TomlTable packaging, String displayPath) {
        TomlTable t = packaging.getTable("ships-optional");
        if (t == null) return null;
        String module = t.getString("module");
        String below = t.getString("below");
        if (module == null || below == null || !t.keySet().equals(Set.of("module", "below"))) {
            throw new JkBuildParseException(displayPath
                    + ".packaging.ships-optional needs { module = \"group:artifact\", below = \"<version>\" }");
        }
        return new PluginDescriptor.Packaging.ShipsOptional(module, below);
    }

    /**
     * A {@code [packaging]} path, or empty when the key is absent. Each resolves against a
     * directory jk owns and names something read, shipped or run from it, so one that is absolute,
     * empty or {@code .}, or climbs out with {@code ..} is refused.
     */
    private static String relativeBelow(TomlTable packaging, String key, String root, String displayPath) {
        String rel = packaging.getString(key);
        if (rel == null) return "";
        boolean below;
        try {
            below = PathUtil.isStrictlyBelow(rel);
        } catch (InvalidPathException notAPath) {
            below = false;
        }
        if (!below) {
            throw new JkBuildParseException(
                    displayPath + ".packaging." + key + " must be a path under " + root + " — got: \"" + rel + "\"");
        }
        return rel;
    }

    // ---- [[contribute.*]] — the declarative layer (P2) --------------------------------------

    private static PluginDescriptor.Contributions parseContributions(
            TomlParseResult result, Set<String> schemaKeys, @Nullable Set<String> entryKeys, String displayPath) {
        TomlTable contribute = result.getTable("contribute");
        if (contribute == null) return PluginDescriptor.Contributions.NONE;
        // Table by table, in manifest order, so the first malformed table is the one reported.
        List<PluginDescriptor.PlatformDependency> platformDeps =
                parsePlatformDependencies(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.CompilerArgs> compilerArgs = parseCompilerArgs(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.NativeArgs> nativeArgs = parseNativeArgs(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.SourceRoot> sourceRoots = parseSourceRoots(contribute, displayPath);
        List<PluginDescriptor.KotlinPlugin> kotlinPlugins = parseKotlinPlugins(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.ProcessorDependency> processorDeps =
                parseProcessorDependencies(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.PackagerDependency> packagerDeps =
                parsePackagerDependencies(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.StepDependency> stepDeps =
                parseToolDependencies(contribute, "step-dependency", schemaKeys, entryKeys, displayPath);
        List<PluginDescriptor.StepDependency> commandDeps =
                parseToolDependencies(contribute, "command-dependency", schemaKeys, null, displayPath);
        for (PluginDescriptor.StepDependency cd : commandDeps) {
            if (stepDeps.stream().anyMatch(sd -> sd.artifact().equals(cd.artifact()))) {
                throw new JkBuildParseException(displayPath + ".contribute.command-dependency: `" + cd.artifact()
                        + "` is already a [[contribute.step-dependency]]; declare it once");
            }
        }
        List<PluginDescriptor.ProvidedClasspath> provided =
                parseProvidedClasspath(contribute, displayPath, schemaKeys, stepDeps, commandDeps);
        String jvmEnvironment = parseJvmEnvironment(contribute, displayPath);
        PluginDescriptor.JvmModules jvmModules = parseJvmModules(contribute, schemaKeys, displayPath);
        List<PluginDescriptor.LockClosure> lockClosures = parseLockClosures(contribute, displayPath);
        PluginDescriptor.ConditionalDependencies conditionalDependencies =
                parseConditionalDependencies(contribute, displayPath);
        return new PluginDescriptor.Contributions(
                platformDeps,
                compilerArgs,
                nativeArgs,
                kotlinPlugins,
                processorDeps,
                packagerDeps,
                stepDeps,
                commandDeps,
                provided,
                sourceRoots,
                jvmEnvironment,
                jvmModules,
                lockClosures,
                conditionalDependencies,
                ManifestDefaults.testSystemProperties(contribute, displayPath),
                ManifestDefaults.libDir(contribute, displayPath),
                ManifestDefaults.testPorts(contribute, displayPath));
    }

    /**
     * {@code [contribute.resolution.conditional-dependencies]}: the descriptor's path inside a jar
     * and the two keys it is read by, every one required.
     */
    private static PluginDescriptor.@Nullable ConditionalDependencies parseConditionalDependencies(
            TomlTable contribute, String displayPath) {
        TomlTable resolution = contribute.getTable("resolution");
        if (resolution == null) return null;
        TomlTable t = resolution.getTable("conditional-dependencies");
        if (t == null) return null;
        String where = displayPath + ".contribute.resolution.conditional-dependencies";
        return new PluginDescriptor.ConditionalDependencies(
                requireString(t, "descriptor", where),
                requireString(t, "dependencies", where),
                requireString(t, "condition", where));
    }

    /**
     * {@code [[contribute.lock-closure]]}: a {@code name} each, unique within the plugin, and the
     * steps that read it ({@code for-step}; none named is every step of the plugin).
     */
    private static List<PluginDescriptor.LockClosure> parseLockClosures(TomlTable contribute, String displayPath) {
        List<PluginDescriptor.LockClosure> out = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "lock-closure", displayPath)) {
            String where = displayPath + ".contribute.lock-closure";
            String name = requireString(t, "name", where);
            if (!name.matches("[a-z][a-z0-9-]*")) {
                throw new JkBuildParseException(
                        where + ".name must be lower-case letters, digits and `-` — got: " + name);
            }
            if (out.stream().anyMatch(c -> c.name().equals(name))) {
                throw new JkBuildParseException(where + ": `" + name + "` is declared twice");
            }
            String entries = t.getString("entries");
            if (entries == null) entries = PluginDescriptor.LockClosure.TEST_RUNTIME_ENTRIES;
            if (!entries.equals(PluginDescriptor.LockClosure.RUNTIME_ENTRIES)
                    && !entries.equals(PluginDescriptor.LockClosure.TEST_RUNTIME_ENTRIES)) {
                throw new JkBuildParseException(
                        where + ".entries must be \"runtime\" or \"test-runtime\" — got: " + entries);
            }
            out.add(new PluginDescriptor.LockClosure(
                    name,
                    parseForStep(t, "lock-closure", where),
                    entries.equals(PluginDescriptor.LockClosure.TEST_RUNTIME_ENTRIES)));
        }
        return out;
    }

    private static List<PluginDescriptor.PlatformDependency> parsePlatformDependencies(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        List<PluginDescriptor.PlatformDependency> platformDeps = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "platform-dependency", displayPath)) {
            String where = displayPath + ".contribute.platform-dependency";
            String coordinate = requireString(t, "coordinate", where);
            Interpolation.validate(coordinate, schemaKeys, where);
            PluginDescriptor.Condition when = PluginConditions.parse(t, where);
            if (when != null && when.readsClasspath()) {
                // Platform deps inject at parse time, before resolution — there is no
                // classpath to test yet. Fail at load, not mid-build.
                throw new JkBuildParseException(where
                        + ": classpath-has cannot gate a platform-dependency (it is evaluated" + " before resolution)");
            }
            platformDeps.add(new PluginDescriptor.PlatformDependency(coordinate, when));
        }
        return platformDeps;
    }

    private static List<PluginDescriptor.CompilerArgs> parseCompilerArgs(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        List<PluginDescriptor.CompilerArgs> compilerArgs = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "compiler-args", displayPath)) {
            String where = displayPath + ".contribute.compiler-args";
            List<String> javac = stringList(t, "javac", where);
            List<String> kotlin = stringList(t, "kotlin", where);
            List<String> groovy = stringList(t, "groovy", where);
            List<String> ksp = stringList(t, "ksp", where);
            for (String arg : javac) Interpolation.validate(arg, schemaKeys, where + ".javac");
            for (String arg : kotlin) Interpolation.validate(arg, schemaKeys, where + ".kotlin");
            for (String arg : groovy) Interpolation.validate(arg, schemaKeys, where + ".groovy");
            for (String arg : ksp) Interpolation.validate(arg, schemaKeys, where + ".ksp");
            compilerArgs.add(
                    new PluginDescriptor.CompilerArgs(javac, kotlin, groovy, ksp, PluginConditions.parse(t, where)));
        }
        return compilerArgs;
    }

    private static List<PluginDescriptor.NativeArgs> parseNativeArgs(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        // [[contribute.native-args]] — class-initialization policy and other native-image flags
        // the framework needs. Not reachability metadata: no amount of it expresses which types
        // may be initialized while the image is built.
        List<PluginDescriptor.NativeArgs> nativeArgs = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "native-args", displayPath)) {
            String where = displayPath + ".contribute.native-args";
            List<String> args = stringList(t, "args", where);
            for (String arg : args) Interpolation.validate(arg, schemaKeys, where + ".args");
            nativeArgs.add(new PluginDescriptor.NativeArgs(
                    args,
                    Boolean.TRUE.equals(t.getBoolean("application-resources")),
                    PluginConditions.parse(t, where)));
        }
        return nativeArgs;
    }

    private static List<PluginDescriptor.SourceRoot> parseSourceRoots(TomlTable contribute, String displayPath) {
        // [[contribute.source-roots]] — extra module input roots (Grails' grails-app tree).
        // Dirs must stay inside the module: absolute or ..-escaping entries fail at load.
        List<PluginDescriptor.SourceRoot> sourceRoots = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "source-roots", displayPath)) {
            String where = displayPath + ".contribute.source-roots";
            String dir = requireString(t, "dir", where);
            String normalized = dir.replace('\\', '/');
            if (normalized.startsWith("/") || normalized.matches("^[A-Za-z]:.*")) {
                throw new JkBuildParseException(where + ".dir must be module-relative — got: " + dir);
            }
            if (normalized.equals("..")
                    || normalized.startsWith("../")
                    || normalized.contains("/../")
                    || normalized.endsWith("/..")) {
                throw new JkBuildParseException(where + ".dir must not escape the module (`..`) — got: " + dir);
            }
            String kind = t.getString("kind");
            if (!"source".equals(kind) && !"resource".equals(kind)) {
                throw new JkBuildParseException(where + ".kind must be \"source\" or \"resource\" — got: " + kind);
            }
            PluginDescriptor.Condition when = PluginConditions.parse(t, where);
            if (when != null && when.readsClasspath()) {
                throw new JkBuildParseException(where + ": classpath-has cannot gate a source-root (roots are"
                        + " resolved before resolution)");
            }
            Object generated = t.get("generated");
            if (generated != null && !(generated instanceof Boolean)) {
                throw new JkBuildParseException(where + ".generated must be true or false — got: " + generated);
            }
            sourceRoots.add(new PluginDescriptor.SourceRoot(
                    normalized, "resource".equals(kind), Boolean.TRUE.equals(generated), when));
        }
        return sourceRoots;
    }

    private static List<PluginDescriptor.KotlinPlugin> parseKotlinPlugins(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        List<PluginDescriptor.KotlinPlugin> kotlinPlugins = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "kotlin-plugin", displayPath)) {
            String where = displayPath + ".contribute.kotlin-plugin";
            String id = requireString(t, "id", where);
            String coordinate = requireString(t, "coordinate", where);
            Interpolation.validate(coordinate, schemaKeys, where);
            List<String> options = stringList(t, "options", where);
            for (String opt : options) Interpolation.validate(opt, schemaKeys, where + ".options");
            kotlinPlugins.add(
                    new PluginDescriptor.KotlinPlugin(id, coordinate, options, PluginConditions.parse(t, where)));
        }
        return kotlinPlugins;
    }

    /**
     * {@code [[contribute.processor-dependency]]}: a {@code coordinate} each, at most once per
     * plugin, and the compiles it joins ({@code scope}: {@code main}, {@code test} or {@code both},
     * the default).
     */
    private static List<PluginDescriptor.ProcessorDependency> parseProcessorDependencies(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        List<PluginDescriptor.ProcessorDependency> out = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "processor-dependency", displayPath)) {
            String where = displayPath + ".contribute.processor-dependency";
            String coordinate = requireString(t, "coordinate", where);
            Interpolation.validate(coordinate, schemaKeys, where);
            if (coordinate.split(":").length != 3) {
                throw new JkBuildParseException(
                        where + ".coordinate must be \"group:artifact:version\" — got: " + coordinate);
            }
            if (out.stream().anyMatch(d -> d.coordinate().equals(coordinate))) {
                throw new JkBuildParseException(where + ": `" + coordinate + "` is declared twice");
            }
            String scope = t.getString("scope");
            if (scope == null) scope = "both";
            if (!List.of("main", "test", "both").contains(scope)) {
                throw new JkBuildParseException(where + ".scope must be `main`, `test` or `both` — got: " + scope);
            }
            out.add(new PluginDescriptor.ProcessorDependency(
                    coordinate, !scope.equals("test"), !scope.equals("main"), PluginConditions.parse(t, where)));
        }
        return out;
    }

    private static List<PluginDescriptor.PackagerDependency> parsePackagerDependencies(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        List<PluginDescriptor.PackagerDependency> packagerDeps = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "packager-dependency", displayPath)) {
            String where = displayPath + ".contribute.packager-dependency";
            String artifact = requireString(t, "artifact", where);
            String coordinate = requireString(t, "coordinate", where);
            Interpolation.validate(coordinate, schemaKeys, where);
            PluginDescriptor.Condition when = PluginConditions.parse(t, where);
            if (when != null && when.readsClasspath()) {
                throw new JkBuildParseException(
                        where + ": classpath-has cannot gate a packager-dependency (fetch decisions"
                                + " precede packaging classpath evaluation)");
            }
            String versionOf = t.getString("version-of");
            if ((versionOf == null ? 3 : 2) != coordinate.split(":").length) {
                throw new JkBuildParseException(where + ": `coordinate` is group:artifact:version, or group:artifact"
                        + " with `version-of`; got " + coordinate);
            }
            packagerDeps.add(new PluginDescriptor.PackagerDependency(artifact, coordinate, versionOf, when));
        }
        return packagerDeps;
    }

    /**
     * Every provided-classpath entry must name a declared step tool — a command-only tool never
     * joins a compile classpath — and only a tool that is a directory (unpacked, or a transitive
     * closure) can be globbed with {@code jars}.
     */
    private static List<PluginDescriptor.ProvidedClasspath> parseProvidedClasspath(
            TomlTable contribute,
            String displayPath,
            Set<String> schemaKeys,
            List<PluginDescriptor.StepDependency> stepDeps,
            List<PluginDescriptor.StepDependency> commandDeps) {
        List<PluginDescriptor.ProvidedClasspath> provided = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, "provided-classpath", displayPath)) {
            String where = displayPath + ".contribute.provided-classpath";
            String dependency = requireString(t, "dependency", where);
            PluginDescriptor.StepDependency tool = stepDeps.stream()
                    .filter(sd -> sd.artifact().equals(dependency))
                    .findFirst()
                    .orElse(null);
            List<String> jars = stringList(t, "jars", where);
            for (String glob : jars) Interpolation.validate(glob, schemaKeys, where + ".jars");
            if (!jars.isEmpty() && tool != null && !tool.unpack() && !tool.transitive()) {
                throw new JkBuildParseException(where + ": jars globs a directory — `" + dependency
                        + "` needs unpack = true (an archive) or transitive = true (a closure)");
            }
            String scope = t.getString("scope");
            if (scope != null
                    && !List.of("compile", "compile-only", "test", "test-runtime")
                            .contains(scope)) {
                throw new JkBuildParseException(
                        where + ": scope must be `compile`, `compile-only`, `test` or `test-runtime` — got: " + scope);
            }
            if (tool == null) {
                if (commandDeps.stream().anyMatch(cd -> cd.artifact().equals(dependency))) {
                    throw new JkBuildParseException(
                            where + ": `" + dependency
                                    + "` is a [[contribute.command-dependency]]; use [[contribute.step-dependency]] for a step");
                }
                throw new JkBuildParseException(where + ": `" + dependency
                        + "` does not name a declared [[contribute.step-dependency]] artifact");
            }
            provided.add(new PluginDescriptor.ProvidedClasspath(
                    dependency,
                    jars,
                    "test".equals(scope),
                    "compile-only".equals(scope),
                    "test-runtime".equals(scope),
                    PluginConditions.parse(t, where)));
        }
        return provided;
    }

    private static PluginDescriptor.@Nullable JvmModules parseJvmModules(
            TomlTable contribute, Set<String> schemaKeys, String displayPath) {
        TomlTable t = contribute.getTable("jvm-modules");
        if (t == null) return null;
        String where = displayPath + ".contribute.jvm-modules";
        String prefix = requireString(t, "module-prefix", where);
        if (prefix.isBlank()) throw new JkBuildParseException(where + ": module-prefix must not be blank");
        String addModules = requireString(t, "add-modules", where);
        Interpolation.validate(addModules, schemaKeys, where + ".add-modules");
        return new PluginDescriptor.JvmModules(prefix, addModules);
    }

    private static @Nullable String parseJvmEnvironment(TomlTable contribute, String displayPath) {
        // [contribute.resolution] — a single table (not an array): the GMM jvm-environment
        // this plugin's projects select KMP runtime variants for.
        String jvmEnvironment = null;
        TomlTable resolution = contribute.getTable("resolution");
        if (resolution != null) {
            jvmEnvironment = resolution.getString("jvm-environment");
            if (jvmEnvironment != null && !jvmEnvironment.equals("android") && !jvmEnvironment.equals("standard-jvm")) {
                throw new JkBuildParseException(displayPath
                        + ".contribute.resolution: jvm-environment must be `android` or `standard-jvm`"
                        + " — got: " + jvmEnvironment);
            }
        }
        return jvmEnvironment;
    }

    /**
     * One tool lane's entries — {@code [[contribute.step-dependency]]} and
     * {@code [[contribute.command-dependency]]} share this entry shape and every field rule; only
     * the lane they land in differs.
     */
    private static List<PluginDescriptor.StepDependency> parseToolDependencies(
            TomlTable contribute,
            String key,
            Set<String> schemaKeys,
            @Nullable Set<String> manifestEntryKeys,
            String displayPath) {
        List<PluginDescriptor.StepDependency> deps = new ArrayList<>();
        for (TomlTable t : tableArray(contribute, key, displayPath)) {
            String where = displayPath + ".contribute." + key;
            // per-entry: one tool per [entries] sub-table, its fields reachable as ${entry.<key>}.
            boolean perEntry = Boolean.TRUE.equals(t.getBoolean("per-entry"));
            if (perEntry && manifestEntryKeys == null) {
                throw new JkBuildParseException(where + ": per-entry needs an [entries] table on this manifest"
                        + (key.equals("step-dependency")
                                ? ""
                                : " and applies to a [[contribute.step-dependency]] only"));
            }
            Set<String> entryKeys = perEntry ? manifestEntryKeys : null;
            String artifact = requireString(t, "artifact", where);
            Interpolation.validate(artifact, schemaKeys, entryKeys, where + ".artifact");
            String coordinate = t.getString("coordinate");
            String sdkComponent = t.getString("sdk-component");
            String sdkPath = t.getString("sdk-path");
            String url = t.getString("url");
            int kinds = (coordinate == null ? 0 : 1) + (sdkComponent == null ? 0 : 1) + (url == null ? 0 : 1);
            if (kinds != 1) {
                throw new JkBuildParseException(where + " needs exactly one of `coordinate`, `sdk-component` or `url`");
            }
            if (coordinate != null) Interpolation.validate(coordinate, schemaKeys, entryKeys, where);
            if (sdkComponent != null) Interpolation.validate(sdkComponent, schemaKeys, where);
            if (url != null) Interpolation.validate(url, schemaKeys, entryKeys, where + ".url");
            if (sdkPath != null && sdkComponent == null) {
                throw new JkBuildParseException(where + ": sdk-path only applies to an sdk-component entry");
            }
            boolean transitive = Boolean.TRUE.equals(t.getBoolean("transitive"));
            if (transitive && coordinate == null) {
                throw new JkBuildParseException(where + ": transitive only applies to a coordinate entry");
            }
            boolean unpack = Boolean.TRUE.equals(t.getBoolean("unpack"));
            if (unpack && (sdkComponent != null || transitive)) {
                throw new JkBuildParseException(
                        where + ": unpack applies to one archive — a coordinate" + " without transitive, or a url");
            }
            List<String> unpackInclude = stringList(t, "unpack-include", where);
            if (!unpackInclude.isEmpty() && !unpack) {
                throw new JkBuildParseException(where + ": unpack-include only applies with unpack = true");
            }
            for (String glob : unpackInclude) {
                Interpolation.validate(glob, schemaKeys, entryKeys, where + ".unpack-include");
            }
            String managedBy = t.getString("managed-by");
            if (managedBy != null) {
                Interpolation.validate(managedBy, schemaKeys, entryKeys, where + ".managed-by");
                if (coordinate == null) {
                    throw new JkBuildParseException(where + ": managed-by only applies to a coordinate entry");
                }
                if (!transitive) {
                    throw new JkBuildParseException(where + ": managed-by requires transitive = true"
                            + " (BOM pins apply to the tool closure graph)");
                }
            }
            List<String> with = stringList(t, "with", where);
            for (String w : with) {
                Interpolation.validate(w, schemaKeys, entryKeys, where + ".with");
            }
            if (!with.isEmpty() && coordinate == null) {
                throw new JkBuildParseException(where + ": with only applies to a coordinate entry");
            }
            if (!with.isEmpty() && !transitive) {
                throw new JkBuildParseException(where + ": with requires transitive = true"
                        + " (extra roots join the same tool closure graph)");
            }
            List<String> forSteps = parseForStep(t, key, where);
            for (String step : forSteps) Interpolation.validate(step, schemaKeys, entryKeys, where + ".for-step");
            PluginDescriptor.Condition when = PluginConditions.parse(t, where);
            if (when != null && when.readsClasspath()) {
                throw new JkBuildParseException(where + ": classpath-has cannot gate a " + key
                        + " (tool fetches are decided from config/facts, not the resolved classpath)");
            }
            deps.add(new PluginDescriptor.StepDependency(
                    artifact,
                    coordinate,
                    transitive,
                    sdkComponent,
                    sdkPath,
                    managedBy,
                    with,
                    forSteps,
                    perEntry,
                    when,
                    url,
                    unpack,
                    unpackInclude));
        }
        return deps;
    }

    /**
     * {@code for-step}: one step or packager name, or an array of them. Step-lane only — a command
     * tool is fetched when its command runs and keys nothing, so there is no step to scope it to.
     */
    private static List<String> parseForStep(TomlTable t, String key, String where) {
        if (!t.contains("for-step")) return List.of();
        if (!key.equals("step-dependency") && !key.equals("lock-closure")) {
            throw new JkBuildParseException(
                    where + ": for-step applies only to [[contribute.step-dependency]] or [[contribute.lock-closure]]");
        }
        if (!t.isString("for-step") && !t.isArray("for-step")) {
            throw new JkBuildParseException(where + ".for-step must be a step name or an array of step names");
        }
        List<String> names =
                t.isString("for-step") ? List.of(t.getString("for-step")) : stringList(t, "for-step", where);
        if (names.isEmpty()) {
            throw new JkBuildParseException(where + ".for-step must name at least one step or packager");
        }
        Set<String> seen = new HashSet<>();
        for (String name : names) {
            if (name.isBlank()) {
                throw new JkBuildParseException(where + ".for-step must not contain a blank name");
            }
            if (!seen.add(name)) {
                throw new JkBuildParseException(where + ".for-step names `" + name + "` twice");
            }
        }
        return names;
    }

    private static List<TomlTable> tableArray(TomlTable contribute, String key, String displayPath) {
        if (!contribute.contains(key)) return List.of();
        TomlArray arr = contribute.getArray(key);
        if (arr == null) {
            throw new JkBuildParseException(
                    displayPath + ".contribute." + key + " must be an array of tables ([[contribute." + key + "]])");
        }
        List<TomlTable> out = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            if (!(arr.get(i) instanceof TomlTable t)) {
                throw new JkBuildParseException(displayPath + ".contribute." + key + " entries must be tables");
            }
            out.add(t);
        }
        return out;
    }

    private static List<String> stringList(TomlTable table, String key, String where) {
        Object value = table.get(List.of(key));
        if (value == null) return List.of();
        if (!(value instanceof TomlArray arr))
            throw new JkBuildParseException(where + "." + key + " must be an array of strings");
        List<String> out = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            Object v = arr.get(i);
            if (!(v instanceof String str)) {
                throw new JkBuildParseException(where + "." + key + " must be an array of strings");
            }
            out.add(str);
        }
        return out;
    }

    /** A key whose TOML value is a string: the plain string and the coordinate. */
    private static boolean stringShaped(PluginDescriptor.SchemaKey.Type type) {
        return type == PluginDescriptor.SchemaKey.Type.STRING || type == PluginDescriptor.SchemaKey.Type.COORDINATE;
    }

    private static @Nullable Object defaultFor(TomlTable spec, PluginDescriptor.SchemaKey.Type type, String where) {
        if (!spec.contains("default")) return null;
        return switch (type) {
            case STRING, COORDINATE -> Interpolation.pinnedDefault(spec.getString("default"));
            case BOOL -> spec.getBoolean("default");
            case INT -> spec.getLong("default");
            case STRING_LIST -> {
                TomlArray arr = spec.getArray("default");
                if (arr == null) throw new JkBuildParseException(where + ".default must be an array");
                List<String> out = new ArrayList<>(arr.size());
                for (int i = 0; i < arr.size(); i++) out.add(String.valueOf(arr.get(i)));
                yield out;
            }
            case STRING_MAP -> {
                TomlTable map = spec.getTable("default");
                if (map == null) throw new JkBuildParseException(where + ".default must be an inline table");
                Map<String, String> out = new LinkedHashMap<>();
                for (String k : map.keySet()) out.put(k, String.valueOf(map.get(List.of(k))));
                yield out;
            }
        };
    }

    /** {@code table}'s string {@code key}; {@code where} is the table's path, so the error names {@code where.key}. */
    private static String requireString(TomlTable table, String key, String where) {
        String v = table.getString(key);
        if (v == null || v.isBlank()) {
            throw new JkBuildParseException(where + "." + key + " is required");
        }
        return v;
    }
    /**
     * Enforce the plugin's jk floor ({@code jk-compat = ">=x.y"}): a jk below the floor refuses
     * the manifest at load with the upgrade error. Only the {@code >=} form exists; anything else
     * is a manifest error. Pre-release suffixes compare by their numeric core.
     */
    static void requireJkCompat(String id, @Nullable String jkCompat) {
        if (jkCompat == null || jkCompat.isBlank()) return;
        String spec = jkCompat.trim();
        if (!spec.startsWith(">=")) {
            throw new IllegalArgumentException(
                    "plugin " + id + ": unsupported jk-compat \"" + spec + "\" (only \">=x.y\" is supported)");
        }
        String floor = spec.substring(2).trim();
        String running = JkVersion.VERSION;
        if (compareNumericCore(running, floor) < 0) {
            throw new IllegalArgumentException("plugin " + id + " requires JumpKick " + floor
                    + " or newer but this JumpKick is " + running + " — upgrade with `jk self update`");
        }
    }

    /** Numeric core of a {@code >=x.y} spec, or null when unset. */
    public static @Nullable String jkCompatFloor(@Nullable String jkCompat) {
        if (jkCompat == null || jkCompat.isBlank()) return null;
        String spec = jkCompat.trim();
        if (!spec.startsWith(">=")) return null;
        String floor = spec.substring(2).trim();
        return floor.isEmpty() ? null : floor;
    }

    /** Higher of two {@code x.y[.z]} floors; nulls sort as lowest. */
    public static @Nullable String maxFloor(@Nullable String a, @Nullable String b) {
        if (a == null || a.isBlank()) return b;
        if (b == null || b.isBlank()) return a;
        return compareNumericCore(a, b) >= 0 ? a : b;
    }

    static int compareNumericCore(String a, String b) {
        String[] as = a.split("-", 2)[0].split("\\.");
        String[] bs = b.split("-", 2)[0].split("\\.");
        for (int i = 0; i < Math.max(as.length, bs.length); i++) {
            int ai = i < as.length ? parseIntSafe(as[i]) : 0;
            int bi = i < bs.length ? parseIntSafe(bs[i]) : 0;
            if (ai != bi) return Integer.compare(ai, bi);
        }
        return 0;
    }

    private static int parseIntSafe(String s) {
        try {
            return Integer.parseInt(s.trim());
        } catch (NumberFormatException e) {
            return 0;
        }
    }
}
