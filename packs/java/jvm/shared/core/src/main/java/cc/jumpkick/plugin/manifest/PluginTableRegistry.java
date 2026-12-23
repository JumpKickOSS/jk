// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.ManifestSelectors;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.host.Log;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.run.SourceLocation;
import cc.jumpkick.util.Suggest;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Function;
import java.util.function.Supplier;
import java.util.stream.Collectors;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/**
 * Installed plugins keyed by owned jk.toml table (built-ins + third-party). {@link #validate}
 * schema-checks a raw table into a {@link PluginConfig}.
 *
 * <p>Production built-ins come from self-describing plugin jars ({@code jk-plugin.toml} at the
 * zip root). The engine installs them via {@link #putBuiltIn}. {@code :core} main and the native
 * CLI see an empty set. Tests load the same files from {@code cc/jumpkick/plugin/manifest/} on
 * the test classpath, or — when that tree is absent — from {@code -Djk.<id>.plugin.jar} and
 * {@code plugins/<id>/jk-plugin.toml} in the enclosing workspace. The workspace walk runs only
 * when this class was loaded from jk-core (or the test-runner host) so a resident engine or
 * native CLI started from this repo does not pick up source manifests.
 */
public final class PluginTableRegistry {

    private static final String TEST_RUNNER_PLUGIN_CLASS = "cc.jumpkick.testrunner.TestRunner";
    private static final String BUILT_IN_SUFFIX = ".jk-plugin.toml";

    /** The engine fat jar: the only shipped artifact that embeds {@code :core}. */
    private static final String ENGINE_FAT_JAR_PREFIX = "jk-engine";

    /** A first-party plugin: its id (the {@code jk-<id>} worker it ships in) and the table it owns. */
    private record BuiltIn(String id, String table) {}

    /**
     * Every first-party plugin, with the top-level table it owns. The table is written here as well
     * as in the plugin's own {@code jk-plugin.toml} because a cold store has no manifest to read
     * yet: an unowned {@code [generate]} must still name {@code jk-generator} to fetch.
     * {@code PluginTableRegistryTest} holds each pair to the shipped manifest.
     */
    private static final List<BuiltIn> BUILT_INS = List.of(
            new BuiltIn("spring-boot", "spring-boot"),
            new BuiltIn("grails", "grails"),
            new BuiltIn("quarkus", "quarkus"),
            new BuiltIn("android", "android"),
            new BuiltIn("protobuf", "protobuf"),
            new BuiltIn("generator", "generate"),
            new BuiltIn("openapi", "openapi"),
            new BuiltIn("localizer", "localizer"),
            new BuiltIn("antlr", "antlr"),
            new BuiltIn("taglib", "taglib"),
            new BuiltIn("jenkins-test", "jenkins-test"),
            new BuiltIn("avro", "avro"),
            new BuiltIn("schema-registry", "schema-registry"),
            new BuiltIn("json-schema", "json-schema"),
            new BuiltIn("asyncapi", "asyncapi"),
            new BuiltIn("jaxb", "jaxb"),
            new BuiltIn("jooq", "jooq"),
            new BuiltIn("lint", "lint"),
            new BuiltIn("minified", "minified"),
            new BuiltIn("micronaut", "micronaut"),
            new BuiltIn("hibernate", "hibernate"),
            new BuiltIn("intellij", "intellij"),
            new BuiltIn("javafx", "javafx"),
            new BuiltIn("helidon", "helidon"));

    private static final List<String> BUILT_IN =
            BUILT_INS.stream().map(b -> b.id() + BUILT_IN_SUFFIX).toList();

    /** The built-in manifest filenames — the only names the resources strip may delete. */
    public static List<String> builtInManifestNames() {
        return BUILT_IN;
    }

    /**
     * The id of the first-party plugin named by {@code idOrTable}, which may be either: the
     * plugin's id ({@code generator}) or the table it owns ({@code generate}). Empty for a name no
     * built-in answers to.
     */
    public static Optional<String> builtInId(String idOrTable) {
        for (BuiltIn b : BUILT_INS) {
            if (b.table().equals(idOrTable)) return Optional.of(b.id());
        }
        for (BuiltIn b : BUILT_INS) {
            if (b.id().equals(idOrTable)) return Optional.of(b.id());
        }
        return Optional.empty();
    }

    /** Built-in plugin id → the table it owns, in catalog order. */
    public static Map<String, String> builtInTables() {
        Map<String, String> out = new LinkedHashMap<>();
        for (BuiltIn b : BUILT_INS) out.put(b.id(), b.table());
        return out;
    }

    /** Load a plugin resource relative to its manifest ({@code <id>/<relPath>}). */
    public static String resourceText(PluginDescriptor manifest, String relPath) {
        Path archive = ARCHIVES.get(manifest.id());
        if (archive != null) {
            try {
                String text = zipEntryText(archive, relPath);
                if (text == null) {
                    throw new JkBuildParseException(
                            "plugin " + manifest.id() + " names a missing resource: " + relPath);
                }
                return text;
            } catch (IOException e) {
                throw new JkBuildParseException(
                        "plugin " + manifest.id() + " resource " + relPath + " is unreadable: " + e.getMessage());
            }
        }
        String resource = manifest.id() + "/" + relPath;
        try (InputStream in = openBuiltIn(resource)) {
            if (in == null) {
                throw new JkBuildParseException("plugin " + manifest.id() + " names a missing resource: " + relPath);
            }
            return new String(in.readAllBytes(), StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new JkBuildParseException(
                    "plugin " + manifest.id() + " resource " + relPath + " is unreadable: " + e.getMessage());
        }
    }

    /** Plugin id → jar that owns {@code jk-plugin.toml} and {@code templates/}. */
    private static final Map<String, Path> ARCHIVES = new ConcurrentHashMap<>();

    private static volatile Map<String, PluginDescriptor> BY_TABLE = loadBuiltIns();

    /** Jar the plugin was installed from, or {@code null} when the manifest is test-classpath only. */
    public static @Nullable Path archive(String pluginId) {
        return pluginId == null ? null : ARCHIVES.get(pluginId);
    }

    /** Manifest whose {@code id} or {@code table} equals {@code name}. */
    public static @Nullable PluginDescriptor byIdOrTable(String name) {
        if (name == null || name.isBlank()) return null;
        for (PluginDescriptor m : BY_TABLE.values()) {
            if (name.equals(m.id()) || name.equals(m.table())) return m;
        }
        return null;
    }

    /**
     * Load {@code jk-plugin.toml} from a self-describing plugin jar and {@link #putBuiltIn}.
     * Jars without that root entry are ignored.
     */
    public static void installFromJar(Path jar) {
        Objects.requireNonNull(jar, "jar");
        try {
            String toml = zipEntryText(jar, ManifestPaths.PLUGIN_MANIFEST);
            if (toml == null || toml.isBlank()) return;
            PluginDescriptor manifest = PluginDescriptors.parse(toml, jar + "!" + ManifestPaths.PLUGIN_MANIFEST);
            putBuiltIn(manifest, jar);
        } catch (IOException e) {
            throw new UncheckedIOException("failed to read plugin manifest from " + jar, e);
        }
    }

    /**
     * Register or replace a built-in manifest loaded from a self-describing plugin jar.
     * {@code archive} is the zip {@link #resourceText} reads plugin resources from.
     */
    /**
     * Put {@code manifest} back exactly as an earlier {@link #putBuiltIn} left it, archive
     * included — a {@code null} archive means the entry had none. The registry is process-wide,
     * so a caller that replaced a built-in and is done must hand it back, or every later reader in
     * the process sees the replacement.
     */
    public static void restoreBuiltIn(PluginDescriptor manifest, @Nullable Path archive) {
        putBuiltIn(manifest, archive);
        if (archive == null) ARCHIVES.remove(manifest.id());
    }

    public static void putBuiltIn(PluginDescriptor manifest, @Nullable Path archive) {
        Objects.requireNonNull(manifest, "manifest");
        synchronized (PluginTableRegistry.class) {
            Map<String, PluginDescriptor> next = new LinkedHashMap<>(BY_TABLE);
            // Replace on id OR table, matching manifestsFor: an override whose table differs
            // from the built-in's must not leave both manifests installed under one id.
            next.values()
                    .removeIf(existing -> existing.id().equals(manifest.id())
                            || existing.table().equals(manifest.table()));
            next.put(manifest.table(), manifest);
            BY_TABLE = byTableOrder(next);
        }
        if (archive != null) ARCHIVES.put(manifest.id(), archive);
    }

    /**
     * Take {@code manifest} out, exactly as {@link #putBuiltIn} put it in: its table entry, when it
     * is still the one registered there, and its archive. Whatever it displaced comes back only
     * through {@link #restoreBuiltIn}.
     */
    public static void unregister(PluginDescriptor manifest) {
        Objects.requireNonNull(manifest, "manifest");
        synchronized (PluginTableRegistry.class) {
            if (!manifest.equals(BY_TABLE.get(manifest.table()))) return;
            Map<String, PluginDescriptor> next = new LinkedHashMap<>(BY_TABLE);
            next.remove(manifest.table());
            BY_TABLE = byTableOrder(next);
            ARCHIVES.remove(manifest.id());
        }
    }

    private PluginTableRegistry() {}

    /**
     * An immutable snapshot iterated in table-name order, so every listing of the installed
     * plugins (error messages, {@link #manifests}) reads the same on every run.
     */
    private static Map<String, PluginDescriptor> byTableOrder(Map<String, PluginDescriptor> byTable) {
        return Collections.unmodifiableSortedMap(new TreeMap<>(byTable));
    }

    /**
     * Engine-registered hook that brings the user-config ({@code ~/.jk/config.toml [plugins]})
     * path pins in the registry in step with the file, run before every manifest parse so a pin
     * edited while the engine runs validates the next parse. Unset outside the engine.
     */
    private static volatile @Nullable Runnable USER_PIN_SYNC;

    public static void userPinSync(@Nullable Runnable sync) {
        USER_PIN_SYNC = sync;
    }

    /**
     * Run the {@link #userPinSync} hook, when one is registered.
     *
     * @throws JkBuildParseException when a pin in the file cannot be honored
     */
    public static void syncUserPins() {
        Runnable sync = USER_PIN_SYNC;
        if (sync != null) sync.run();
    }

    /**
     * Engine-registered hook: given an unowned table name, fetch + install the built-in plugin
     * that owns it (network allowed), returning {@code null} on success or irrelevance and a
     * human-readable failure detail otherwise. Unset outside the engine (CLI, plain tests), where
     * parses must never reach the network.
     */
    private static volatile @Nullable Function<String, @Nullable String> MISSING_BUILT_IN_FETCHER;

    public static void missingBuiltInFetcher(@Nullable Function<String, @Nullable String> fetcher) {
        MISSING_BUILT_IN_FETCHER = fetcher;
    }

    /**
     * One chance to lazily install the built-in owning {@code table} before the unowned-table
     * error: returns a failure detail to surface, or {@code null} (caller rechecks the registry).
     */
    public static @Nullable String tryFetchMissingBuiltIn(String table) {
        Function<String, @Nullable String> fetcher = MISSING_BUILT_IN_FETCHER;
        return fetcher == null ? null : fetcher.apply(table);
    }

    /** Every installed manifest, ordered by table name. */
    public static List<PluginDescriptor> manifests() {
        return List.copyOf(BY_TABLE.values());
    }

    /** True when {@code id} names a first-party manifest shipped inside jk itself. */
    public static boolean isBuiltIn(String id) {
        for (PluginDescriptor m : BY_TABLE.values()) {
            if (m.id().equals(id)) return true;
        }
        return false;
    }

    /**
     * The manifests a build of {@code moduleDir} sees: built-ins plus every {@code [java.plugins]}
     * declaration whose manifest is locked + materialized ({@link PluginDescriptorStore}). An
     * unresolved declaration is silently absent — its table validates on the next parse after the
     * engine materializes (sync/lock/build pre-flight). An explicit declaration may <em>replace</em>
     * a built-in with the same id or table; two declarations colliding with each other is an error.
     */
    public static List<PluginDescriptor> manifestsFor(@Nullable Path moduleDir, List<PluginDeclaration> decls) {
        if (decls == null || decls.isEmpty()) return manifests();
        List<PluginDescriptor> out = new ArrayList<>(manifests());
        Set<String> ids = new HashSet<>();
        Set<String> tables = new HashSet<>();
        for (PluginDescriptor m : out) {
            ids.add(m.id());
            tables.add(m.table());
        }
        Set<String> declaredIds = new HashSet<>();
        Set<String> declaredTables = new HashSet<>();
        for (PluginDeclaration decl : decls) {
            PluginDescriptor m =
                    PluginDescriptorStore.manifestFor(moduleDir, decl).orElse(null);
            if (m == null) continue;
            if (!declaredIds.add(m.id())) {
                throw new JkBuildParseException("plugin " + decl.coordinateWithVersion() + " declares id `" + m.id()
                        + "`, which is already provided by another [java.plugins] entry");
            }
            if (!declaredTables.add(m.table())) {
                throw new JkBuildParseException("plugin " + decl.coordinateWithVersion() + " claims table [" + m.path()
                        + "], which is already owned by another [java.plugins] entry");
            }
            out.removeIf(existing -> {
                boolean hit = existing.id().equals(m.id()) || existing.table().equals(m.table());
                if (hit) {
                    ids.remove(existing.id());
                    tables.remove(existing.table());
                }
                return hit;
            });
            ids.add(m.id());
            tables.add(m.table());
            out.add(m);
        }
        return out;
    }

    /** The manifest owning jk.toml table {@code table}, when a plugin declares it. */
    /**
     * The packaging of the module's active packager, its config-conditional variant resolved
     * ({@code [[packaging.variant]]}: an {@code [java.android]} library packages an AAR, an app an APK),
     * or empty when no plugin it configures packages it. Manifest data only, no fork.
     */
    public static Optional<PluginDescriptor.Packaging> packaging(JkBuild project, Path moduleDir) {
        for (PluginDescriptor m : manifestsFor(moduleDir, project.plugins())) {
            PluginDescriptor.Packaging packaging = m.packaging();
            if (packaging == null) continue;
            Optional<PluginConfig> config = project.pluginConfig(m.id());
            if (config.isPresent()) return Optional.of(packaging.resolve(config.get()));
        }
        return Optional.empty();
    }

    public static Optional<PluginDescriptor> byTable(String table) {
        return Optional.ofNullable(BY_TABLE.get(table));
    }

    /** Schema-validate {@code table} (the raw {@code [<manifest.table>]} TOML) into a config. */
    public static PluginConfig validate(PluginDescriptor manifest, TomlTable table) {
        return validate(manifest, table, null);
    }

    /**
     * As {@link #validate(PluginDescriptor, TomlTable)}, with {@code at} where the manifest writes the
     * table: a required key that is missing has no place of its own, so its refusal is located there.
     */
    public static PluginConfig validate(PluginDescriptor manifest, TomlTable table, @Nullable SourceLocation at) {
        rejectUnknownKeys(manifest, table);
        Map<String, Object> values = new LinkedHashMap<>();
        for (PluginDescriptor.SchemaKey key : manifest.schema().values()) {
            // A schema key sharing its name with a sub-table group: the TOML value decides which
            // spelling this module used — a nested table is the group (handled below), a string
            // is the reference read here.
            if (manifest.subTables().containsKey(key.name()) && readTable(table, key.name()) != null) continue;
            Object value = read(manifest.path(), key, table);
            if (value == null) value = key.normalizedDefault();
            if (value == null || (key.required() && isEmptyList(value))) {
                if (key.required()) throw new JkBuildParseException(requiredMessage(manifest.path(), key), at);
                continue; // tri-state: absent stays absent
            }
            values.put(key.name(), value);
        }
        // Declared nested-table groups ([sub-tables.<name>]): each entry validates against its
        // sub-schema and rides the config as a nested map, resolved by name from a schema key
        // (signing = "release") and flattened into the effective config by VariantApply.
        for (PluginDescriptor.SubTable group : manifest.subTables().values()) {
            TomlTable groupTable = readTable(table, group.table());
            if (groupTable == null) continue;
            Map<String, PluginDescriptor.SchemaKey> subSchema =
                    manifest.subSchemas().getOrDefault(group.schema(), Map.of());
            String whereBase = manifest.path() + "." + group.table();
            Map<String, Map<String, Object>> entries = new LinkedHashMap<>();
            for (String entry : groupTable.keySet()) {
                TomlTable entryTable = readTable(groupTable, entry);
                if (entryTable == null) {
                    throw JkBuildParseException.at(
                            groupTable, entry, "[" + whereBase + "]." + entry + " must be a table");
                }
                entries.put(
                        entry,
                        validateSub(
                                whereBase + "." + entry,
                                subSchema,
                                entryTable,
                                JkBuildParseException.positionOf(groupTable, entry)));
            }
            values.put(group.table(), entries);
        }
        // [entries]: every remaining sub-table is one entry of the entry schema, by name.
        if (manifest.entrySchema() != null) {
            Map<String, PluginDescriptor.SchemaKey> entrySchema =
                    manifest.subSchemas().getOrDefault(manifest.entrySchema(), Map.of());
            Map<String, Map<String, Object>> entries = new LinkedHashMap<>();
            for (String key : table.keySet()) {
                TomlTable entryTable = readTable(table, key);
                if (entryTable == null || manifest.subTables().containsKey(key)) continue;
                PluginDescriptor.SchemaKey schemaKey = manifest.schema().get(key);
                if (schemaKey != null) {
                    // A string-map key is an inline table by nature: the schema pass read it already.
                    if (schemaKey.type() == PluginDescriptor.SchemaKey.Type.STRING_MAP) continue;
                    throw JkBuildParseException.at(
                            table,
                            key,
                            "[" + manifest.path() + "." + key + "] is a [" + manifest.path()
                                    + "] key, not an entry name");
                }
                entries.put(
                        key,
                        validateSub(
                                manifest.path() + "." + key,
                                entrySchema,
                                entryTable,
                                JkBuildParseException.positionOf(table, key)));
            }
            if (!entries.isEmpty()) values.put(PluginConfig.ENTRIES, entries);
        }
        return new PluginConfig(manifest.id(), values);
    }

    /**
     * Schema-validate a variant overlay ({@code [java.variants.<dim>.<value>.<plugin-table>]}) — the
     * partial-table cousin of {@link #validate}: keys coerce against the plugin's top-level
     * schema, but nothing is required and no defaults apply (an overlay only carries what it
     * sets). Nested groups (signing definitions) don't belong in overlays — reference them by
     * name via their schema key instead ({@code signing = "release"}).
     */
    public static Map<String, Object> validateOverlay(PluginDescriptor manifest, String where, TomlTable table) {
        Map<String, Object> values = new LinkedHashMap<>();
        for (String raw : table.keySet()) {
            // Group DEFINITIONS don't belong in overlays; the string REFERENCE spelling does.
            if (manifest.subTables().containsKey(raw) && readTable(table, raw) != null) {
                throw JkBuildParseException.at(
                        table,
                        raw,
                        "[" + where + "." + raw + "]: define [" + manifest.path() + "." + raw + ".<name>] and write "
                                + raw + " = \"<name>\" here");
            }
            PluginDescriptor.SchemaKey key = manifest.schema().get(raw);
            if (key == null) {
                throw JkBuildParseException.at(
                        table,
                        raw,
                        "[" + where + "]." + raw + " is not a [" + manifest.path() + "] key"
                                + closestKey(raw, manifest.schema().keySet()));
            }
            Object value = read(where, key, table);
            if (value != null) values.put(key.name(), value);
        }
        return values;
    }

    /**
     * A key the plugin's schema does not declare is refused at the key, as an overlay's is: a key
     * nothing reads would otherwise pass for a setting that takes effect. Sub-table groups and, under
     * an entry schema, entry tables are the table's other legal members.
     */
    private static void rejectUnknownKeys(PluginDescriptor manifest, TomlTable table) {
        for (String raw : table.keySet()) {
            if (manifest.schema().containsKey(raw) || manifest.subTables().containsKey(raw)) continue;
            if (manifest.entrySchema() != null && readTable(table, raw) != null) continue;
            throw JkBuildParseException.at(
                    table,
                    raw,
                    "[" + manifest.path() + "]." + raw + " is not a [" + manifest.path() + "] key"
                            + closestKey(raw, manifest.schema().keySet()));
        }
    }

    /** {@code ; did you mean <key>?} when one known key is close to {@code raw}, else every known key. */
    private static String closestKey(String raw, Set<String> known) {
        return Suggest.closest(raw, known)
                .map(name -> "; did you mean " + name + "?")
                .orElse(" (keys: " + String.join(", ", known) + ")");
    }

    private static @Nullable TomlTable readTable(TomlTable parent, String key) {
        Object raw = parent.contains(key) ? parent.get(key) : null;
        return raw instanceof TomlTable t ? t : null;
    }

    /**
     * One nested entry against its sub-schema — same coercion + required semantics as the table, and
     * a key the sub-schema does not declare is refused at that key, as the table's own are. A
     * missing required key is refused at {@code at}, where the entry's table is written.
     */
    private static Map<String, Object> validateSub(
            String where,
            Map<String, PluginDescriptor.SchemaKey> subSchema,
            TomlTable entryTable,
            @Nullable SourceLocation at) {
        for (String raw : entryTable.keySet()) {
            if (subSchema.containsKey(raw)) continue;
            throw JkBuildParseException.at(
                    entryTable,
                    raw,
                    "[" + where + "]." + raw + " is not a key of this entry" + closestKey(raw, subSchema.keySet()));
        }
        Map<String, Object> out = new LinkedHashMap<>();
        for (PluginDescriptor.SchemaKey key : subSchema.values()) {
            Object value = read(where, key, entryTable);
            if (value == null) value = key.normalizedDefault();
            if (value == null || (key.required() && isEmptyList(value))) {
                if (key.required()) {
                    throw new JkBuildParseException(
                            "[" + where + "] requires `" + key.name() + "`"
                                    + (key.example() != null ? " (e.g. " + exampleAssignment(key) + ")" : ""),
                            at);
                }
                continue;
            }
            out.put(key.name(), value);
        }
        return out;
    }

    /** A {@code one-of} key's value must be one of the listed values. */
    private static void checkOneOf(TomlTable table, String where, PluginDescriptor.SchemaKey key, String value) {
        if (key.oneOf().isEmpty() || key.oneOf().contains(value)) return;
        throw JkBuildParseException.at(
                table,
                key.name(),
                where + " = \"" + value + "\" must be one of "
                        + key.oneOf().stream().map(v -> "\"" + v + "\"").collect(Collectors.joining(", ")));
    }

    /**
     * A {@code min-version} key's selector must be anchored at or above the floor: {@code 4.3.0}
     * and {@code ^4} are refused under a floor of 27, and {@code latest}, which names no anchor,
     * passes.
     */
    private static void checkMinVersion(
            TomlTable table, String tableName, PluginDescriptor.SchemaKey key, String value) {
        String floor = key.minVersion();
        if (floor == null) return;
        String where = "[" + tableName + "]." + key.name() + " = \"" + value + "\"";
        String anchor;
        try {
            anchor = switch (VersionSelector.parse(value)) {
                case VersionSelector.Exact e -> e.version();
                case VersionSelector.Caret c -> c.version();
                case VersionSelector.Tilde t -> t.version();
                default -> null;
            };
        } catch (IllegalArgumentException e) {
            throw JkBuildParseException.at(table, key.name(), where + ": " + e.getMessage());
        }
        if (anchor == null || Versions.compare(anchor, floor) >= 0) return;
        throw JkBuildParseException.at(
                table,
                key.name(),
                where + " is older than " + floor + ", the oldest release jk supports here — set " + key.name()
                        + " = \"" + (key.example() != null ? key.example() : floor) + "\"");
    }

    /** {@code key}'s value in {@code table}, coerced to its schema type; a value of the wrong shape is refused at the key. */
    private static @Nullable Object read(String tableName, PluginDescriptor.SchemaKey key, TomlTable table) {
        if (!table.contains(key.name())) return null;
        String name = key.name();
        String where = "[" + tableName + "]." + name;
        return switch (key.type()) {
            case STRING -> {
                String v = getOr(table, name, () -> table.getString(name), where + " must be a string");
                if (v == null || v.isBlank()) yield null;
                checkOneOf(table, where, key, v);
                if (key.selector()) ManifestSelectors.checked(VersionSelector.parse(v), table, name, where);
                checkMinVersion(table, tableName, key, v);
                yield v;
            }
            case COORDINATE -> {
                String v = getOr(table, name, () -> table.getString(name), where + " must be a string");
                if (v == null || v.isBlank()) yield null;
                if (!Coordinates.wellFormed(v)) {
                    throw JkBuildParseException.at(
                            table,
                            name,
                            where + " = \"" + v
                                    + "\" must be a group:artifact:version coordinate (a classifier and !type may follow)");
                }
                yield v;
            }
            case BOOL -> {
                Boolean v = getOr(table, name, () -> table.getBoolean(name), where + " must be a boolean");
                if (v == null) throw JkBuildParseException.at(table, name, where + " must be a boolean");
                yield v;
            }
            case INT -> {
                Long v = getOr(table, name, () -> table.getLong(name), where + " must be an integer");
                if (v == null) throw JkBuildParseException.at(table, name, where + " must be an integer");
                yield v;
            }
            case STRING_LIST -> {
                // A bare string is the one-element list: `src = "proto"` reads as `src = ["proto"]`.
                if (table.isString(name)) {
                    String one = Objects.requireNonNull(table.getString(name));
                    yield one.isBlank() ? List.of() : List.of(one);
                }
                String refusal = where + " must be an array of strings";
                TomlArray arr = getOr(table, name, () -> table.getArray(name), refusal);
                if (arr == null) throw JkBuildParseException.at(table, name, refusal);
                List<String> out = new ArrayList<>(arr.size());
                for (int i = 0; i < arr.size(); i++) {
                    if (!(arr.get(i) instanceof String str)) throw JkBuildParseException.at(table, name, refusal);
                    out.add(str);
                }
                yield out;
            }
            case STRING_MAP -> {
                String refusal = where + " must be a table of strings";
                TomlTable map = getOr(table, name, () -> table.getTable(name), refusal);
                if (map == null) throw JkBuildParseException.at(table, name, refusal);
                Map<String, String> out = new LinkedHashMap<>();
                for (String k : map.keySet()) {
                    // By path, not by name: a quoted key holding dots is one key, not a walk.
                    Object val = map.get(List.of(k));
                    if (!(val instanceof String str)) {
                        throw JkBuildParseException.at(map, k, where + "." + k + " must be a string");
                    }
                    out.put(k, str);
                }
                yield out;
            }
        };
    }

    /** tomlj throws {@code TomlInvalidTypeException} on a mistyped key: refuse it at the key instead. */
    private static <T> T getOr(TomlTable table, String key, Supplier<T> read, String refusal) {
        try {
            return read.get();
        } catch (org.tomlj.TomlInvalidTypeException e) {
            throw JkBuildParseException.at(table, key, refusal);
        }
    }

    /** Message parity with the old hand-written parsers: example + hint when the schema has them. */
    private static String requiredMessage(String tableName, PluginDescriptor.SchemaKey key) {
        StringBuilder sb = new StringBuilder("[" + tableName + "]." + key.name() + " is required");
        if (key.type() == PluginDescriptor.SchemaKey.Type.STRING_LIST) sb.append(", with at least one entry");
        if (key.example() != null)
            sb.append(" (e.g. ").append(exampleAssignment(key)).append(')');
        if (key.hint() != null) sb.append(" — ").append(key.hint());
        return sb.toString();
    }

    /**
     * {@code key = example} as a manifest would spell it: a string's example quoted, any other
     * type's (a list, a number, a boolean) written as the TOML literal it already is.
     */
    private static String exampleAssignment(PluginDescriptor.SchemaKey key) {
        boolean quoted = key.type() == PluginDescriptor.SchemaKey.Type.STRING
                || key.type() == PluginDescriptor.SchemaKey.Type.COORDINATE;
        return key.name() + " = " + (quoted ? "\"" + key.example() + "\"" : key.example());
    }

    /** A list value with no elements: what a required list key may not be. */
    private static boolean isEmptyList(Object value) {
        return value instanceof List<?> list && list.isEmpty();
    }

    /**
     * Test-classpath fixtures live under {@code cc/jumpkick/plugin/manifest/}, not next to this
     * class in {@code :core} main. Try the class, then the context loader, then the defining
     * loader with the full path.
     */
    private static @Nullable InputStream openBuiltIn(String resource) {
        InputStream in = PluginTableRegistry.class.getResourceAsStream(resource);
        if (in != null) return in;
        String full = "cc/jumpkick/plugin/manifest/" + resource;
        ClassLoader ctx = Thread.currentThread().getContextClassLoader();
        if (ctx != null) {
            in = ctx.getResourceAsStream(full);
            if (in != null) return in;
        }
        ClassLoader def = PluginTableRegistry.class.getClassLoader();
        return def == null ? null : def.getResourceAsStream(full);
    }

    private static Map<String, PluginDescriptor> loadBuiltIns() {
        Map<String, PluginDescriptor> fromClasspath = new LinkedHashMap<>();
        for (String resource : BUILT_IN) {
            try (InputStream in = openBuiltIn(resource)) {
                if (in == null) continue;
                PluginDescriptor manifest =
                        tryParseBuiltIn(new String(in.readAllBytes(), StandardCharsets.UTF_8), resource);
                if (manifest != null) fromClasspath.put(manifest.table(), manifest);
            } catch (IOException e) {
                throw new UncheckedIOException("failed to load built-in plugin manifest " + resource, e);
            }
        }
        // A complete classpath catalog is a test-fixture tree. A partial set is leftover
        // extra-resources copies in main classes (some still parse, stale [scaffold] files do not).
        // Drop it: production stays empty until putBuiltIn; tests fall through to workspace
        // sources / -Djk.*.plugin.jar. Class init must not die on a poisoned partial tree.
        fromClasspath = acceptClasspathCatalog(fromClasspath);

        Map<String, PluginDescriptor> byTable = new LinkedHashMap<>(fromClasspath);
        // Test JVMs loading this class from jk-core overlay workspace sources and optional
        // -Djk.<id>.plugin.jar props (a suite may wire only a subset of workers). Never apply
        // those overlays inside the engine fat jar. A partial -Djk.*.plugin.jar set is normal
        // (suites name only the workers they fork); BuiltInPluginJars.install fills the rest.
        if (shouldLoadWorkspacePluginSources()) {
            byTable.putAll(loadFromWorkspacePluginSources(discoverTestWorkspaceRoot()));
            byTable.putAll(loadFromPluginJarProperties());
        }
        return byTableOrder(byTable);
    }

    /**
     * Keep a classpath catalog only when it is empty or names every built-in. A partial tree is
     * discarded rather than loaded or treated as a hard error.
     *
     * <p>Accepted residual: a COMPLETE leftover catalog from the same era — all current
     * built-ins present and parseable, content stale — passes this gate and seeds BY_TABLE at
     * class init. The engine replaces entries per plugin via {@code putBuiltIn} at install time;
     * only catalog-less CLI/test JVMs would validate tables against the stale schemas until the
     * next build's copy-resources refresh. The manifests carry no jk-version stamp to compare
     * against, stamping one would touch fixture generation for a window this narrow, and the
     * PlannerResources strip plus drift detection already remove leftovers from main classes —
     * so the gap is documented rather than closed.
     */
    static Map<String, PluginDescriptor> acceptClasspathCatalog(Map<String, PluginDescriptor> loaded) {
        if (loaded.isEmpty() || loaded.size() == BUILT_IN.size()) return loaded;
        return Map.of();
    }

    /**
     * Parse one built-in manifest; {@code null} when the bytes are not a current catalog (stale
     * {@code [scaffold]} copies, truncated fixtures). Class init must not die on leftovers.
     */
    static @Nullable PluginDescriptor tryParseBuiltIn(String toml, String displayPath) {
        try {
            return parseBuiltIn(toml, displayPath);
        } catch (RuntimeException e) {
            return null;
        }
    }

    private static PluginDescriptor parseBuiltIn(String toml, String displayPath) {
        PluginDescriptor manifest = PluginDescriptors.parse(toml, displayPath);
        if (manifest.code() != null && manifest.code().worker() == null) {
            throw new IllegalStateException(
                    "built-in plugin manifest " + displayPath + " must name its registered worker jar ([code] worker)");
        }
        return manifest;
    }

    /**
     * Workspace sources are a test-classpath substitute, not a production catalog. Load them
     * unless this class came from a shipped artifact, or the test-runner host set
     * {@code jk.plugin.class}.
     *
     * <p>The effective guard is {@link #isFirstPartyPluginCheckout}, which only finds sources when
     * the code source sits inside a checkout that ships {@code plugins/<id>/jk-plugin.toml}. No
     * shipped layout does: the native CLI has no filesystem code source, and an installed worker
     * resolves {@code :core} out of the store. This method excludes the engine fat jar (prefix
     * {@code jk-engine}), the one shipped artifact that both embeds {@code :core} and can run from
     * inside a checkout; that jar seeds via {@link #putBuiltIn} instead. Match on that prefix, not
     * {@code :core}'s published {@code jk-core-*.jar} name.
     */
    private static boolean shouldLoadWorkspacePluginSources() {
        if (TEST_RUNNER_PLUGIN_CLASS.equals(System.getProperty("jk.plugin.class"))) return true;
        try {
            var src = PluginTableRegistry.class.getProtectionDomain().getCodeSource();
            if (src == null || src.getLocation() == null) return false;
            Path loc = Path.of(src.getLocation().toURI()).toAbsolutePath().normalize();
            if (Files.isDirectory(loc)) {
                return "classes".equals(pathFileName(loc));
            }
            return !pathFileName(loc).startsWith(ENGINE_FAT_JAR_PREFIX);
        } catch (Exception e) {
            return false;
        }
    }

    private static String pathFileName(Path path) {
        Path name = path.getFileName();
        return name == null ? "" : name.toString();
    }

    private static String idOfResource(String resource) {
        return resource.endsWith(BUILT_IN_SUFFIX)
                ? resource.substring(0, resource.length() - BUILT_IN_SUFFIX.length())
                : resource;
    }

    /**
     * Manifests from {@code -Djk.<id>.plugin.jar} (the same props {@code [java.build] test-plugin-jars}
     * hands the test JVM). Missing properties are skipped so a module can name only the workers
     * its tests fork.
     */
    static Map<String, PluginDescriptor> loadFromPluginJarProperties() {
        Map<String, PluginDescriptor> byTable = new LinkedHashMap<>();
        for (String resource : BUILT_IN) {
            String id = idOfResource(resource);
            String override = System.getProperty("jk." + id + ".plugin.jar");
            if (override == null || override.isBlank()) continue;
            Path jar = Path.of(override);
            if (!Files.isRegularFile(jar)) continue;
            try {
                String toml = zipEntryText(jar, ManifestPaths.PLUGIN_MANIFEST);
                if (toml == null || toml.isBlank()) continue;
                PluginDescriptor manifest = parseBuiltIn(toml, jar + "!" + ManifestPaths.PLUGIN_MANIFEST);
                byTable.put(manifest.table(), manifest);
                ARCHIVES.put(manifest.id(), jar);
            } catch (IOException e) {
                throw new UncheckedIOException("failed to load plugin manifest from " + jar, e);
            }
        }
        return byTable;
    }

    /**
     * First-party {@code plugins/<id>/jk-plugin.toml} under {@code root}. Empty when {@code root}
     * is null or none of the files exist; incomplete trees (some present, some not) fail closed.
     */
    static Map<String, PluginDescriptor> loadFromWorkspacePluginSources(@Nullable Path root) {
        if (root == null) return Map.of();
        Map<String, PluginDescriptor> byTable = new LinkedHashMap<>();
        int missing = 0;
        for (String resource : BUILT_IN) {
            Path toml = root.resolve("plugins").resolve(idOfResource(resource)).resolve(ManifestPaths.PLUGIN_MANIFEST);
            if (!Files.isRegularFile(toml)) {
                missing++;
                continue;
            }
            try {
                PluginDescriptor manifest = parseBuiltIn(Files.readString(toml, StandardCharsets.UTF_8), resource);
                byTable.put(manifest.table(), manifest);
            } catch (IOException e) {
                throw new UncheckedIOException("failed to load built-in plugin manifest " + resource, e);
            }
        }
        if (missing == BUILT_IN.size()) return Map.of();
        if (missing > 0) {
            throw new IllegalStateException("missing built-in plugin manifest sources ("
                    + missing
                    + "/"
                    + BUILT_IN.size()
                    + "; first-party manifests live under plugins/<id>/jk-plugin.toml)");
        }
        return byTable;
    }

    /**
     * Workspace root that owns the running tests. {@code user.dir} is tried first (module root
     * when the launcher sets it); otherwise walk up from this class's code source, which sits
     * under the checkout.
     */
    static @Nullable Path discoverTestWorkspaceRoot() {
        Path fromCwd = workspaceRootOwning(
                Path.of(System.getProperty("user.dir", ".")).toAbsolutePath().normalize());
        if (fromCwd != null) return fromCwd;
        return workspaceRootFromCodeSource();
    }

    private static @Nullable Path workspaceRootOwning(Path dir) {
        if (dir == null) return null;
        var owned = WorkspaceScan.findRoot(dir);
        if (owned.isPresent() && isFirstPartyPluginCheckout(owned.get())) return owned.get();
        if (WorkspaceScan.isWorkspaceRoot(dir) && isFirstPartyPluginCheckout(dir)) return dir;
        var enclosing = WorkspaceScan.findEnclosingWorkspace(dir);
        if (enclosing.isPresent() && isFirstPartyPluginCheckout(enclosing.get())) return enclosing.get();
        return null;
    }

    private static @Nullable Path workspaceRootFromCodeSource() {
        try {
            var src = PluginTableRegistry.class.getProtectionDomain().getCodeSource();
            if (src == null || src.getLocation() == null) return null;
            Path loc = Path.of(src.getLocation().toURI()).toAbsolutePath().normalize();
            if (Files.isRegularFile(loc)) loc = loc.getParent();
            for (int i = 0; i < 10 && loc != null; i++, loc = loc.getParent()) {
                if (isFirstPartyPluginCheckout(loc)) return loc;
            }
        } catch (Exception e) {
            // not a filesystem class location
            Log.debug("workspaceRootFromCodeSource: not a filesystem class location", e);
        }
        return null;
    }

    /** True when {@code dir} is a jk checkout that ships first-party {@code plugins/<id>/jk-plugin.toml}. */
    private static boolean isFirstPartyPluginCheckout(Path dir) {
        return Files.isRegularFile(dir.resolve(ManifestPaths.MANIFEST))
                && Files.isRegularFile(dir.resolve("plugins")
                        .resolve(idOfResource(BUILT_IN.getFirst()))
                        .resolve(ManifestPaths.PLUGIN_MANIFEST));
    }

    private static @Nullable String zipEntryText(Path jar, String entry) throws IOException {
        try (ZipFile zip = new ZipFile(jar.toFile())) {
            ZipEntry e = zip.getEntry(entry);
            if (e == null) return null;
            try (InputStream in = zip.getInputStream(e)) {
                return new String(in.readAllBytes(), StandardCharsets.UTF_8);
            }
        }
    }
}
