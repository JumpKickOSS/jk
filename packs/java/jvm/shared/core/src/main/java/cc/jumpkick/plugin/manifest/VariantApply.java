// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Variants;
import cc.jumpkick.model.Variants.Selection;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * Folds selected {@code [java.variants]} overlays into a flat effective {@link JkBuild} (and plugin
 * configs). Precedence: custom dimensions in declaration order, then {@code build-type} last.
 * Dimensions without defaults must be selected, except on a guard run, where they take their first
 * declared value; undeclared dimension selections are ignored.
 *
 * <p>Signing sub-tables flatten to {@code signing.*}; {@code env:NAME} resolves client env then
 * process env. A {@code secret = true} key, top-level, in a group or in an entry, moves off the
 * values onto the plugin's own {@link PluginConfig#secrets}, as the variable it names: its value is
 * not read here.
 */
public final class VariantApply {

    private VariantApply() {}

    /** As {@link #apply(JkBuild, Path, Selection, Map)} with defaults — non-build consumers. */
    public static JkBuild applyDefaults(JkBuild build, Path moduleDir) {
        return apply(build, moduleDir, Selection.DEFAULTS, Map.of());
    }

    public static JkBuild apply(
            JkBuild build, Path moduleDir, Selection selection, @Nullable Map<String, String> clientEnv) {
        return apply(build, moduleDir, selection, clientEnv, false);
    }

    /** {@code build}, which declares no variants, with each plugin's secrets apart from its values. */
    public static JkBuild secretsApart(JkBuild build, Path moduleDir) {
        JkBuild out = build;
        for (PluginDescriptor manifest : PluginTableRegistry.manifestsFor(moduleDir, build.plugins())) {
            PluginConfig config = out.pluginConfig(manifest.id()).orElse(null);
            if (config == null) continue;
            Map<String, Object> values = new LinkedHashMap<>(config.values());
            Map<String, String> secrets = new LinkedHashMap<>(config.secrets());
            divertSecrets(manifest, values, secrets);
            if (secrets.equals(config.secrets())) continue;
            out = out.withPluginConfig(new PluginConfig(config.id(), values, secrets, config.env()));
        }
        return out;
    }

    private static JkBuild apply(
            JkBuild build,
            Path moduleDir,
            Selection selection,
            @Nullable Map<String, String> clientEnv,
            boolean lenient) {
        Variants decl = build.variants();

        // Resolve the selection: (dimension, value name, overlay) per declared dimension — custom
        // dimensions in declaration order, build-type last (AGP's precedence, now core's).
        List<Chosen> chosen = new ArrayList<>();
        for (Variants.Dimension dimension : decl.custom()) {
            Chosen c = chooseCustom(dimension, selection, lenient);
            if (c != null) chosen.add(c);
        }
        chosen.add(chooseBuildType(decl, selection));

        // Core folds: extra-src and per-scope dependency overlays.
        JkBuild out = build;
        List<String> extraSrc = new ArrayList<>();
        EnumMap<Scope, List<Dependency>> extraDeps = new EnumMap<>(Scope.class);
        for (Chosen c : chosen) {
            extraSrc.addAll(c.overlay().extraSrc());
            c.overlay()
                    .dependencies()
                    .forEach((scope, deps) -> extraDeps
                            .computeIfAbsent(scope, s -> new ArrayList<>())
                            .addAll(deps));
        }
        if (!extraSrc.isEmpty()) out = out.withBuild(out.build().withExtraSrc(extraSrc));
        if (!extraDeps.isEmpty()) {
            Map<Scope, List<Dependency>> merged = new EnumMap<>(Scope.class);
            out.dependencies().byScope().forEach((scope, deps) -> merged.put(scope, new ArrayList<>(deps)));
            extraDeps.forEach((scope, deps) ->
                    merged.computeIfAbsent(scope, s -> new ArrayList<>()).addAll(deps));
            out = out.withDependencyScopes(merged);
        }

        // Plugin folds: overlay keys onto each plugin config, inject the selected names, then
        // flatten named group references (signing) with env: resolution / secret diversion.
        for (PluginDescriptor manifest : PluginTableRegistry.manifestsFor(moduleDir, build.plugins())) {
            PluginConfig config = out.pluginConfig(manifest.id()).orElse(null);
            if (config == null) continue;
            out = out.withPluginConfig(effective(manifest, config, chosen, clientEnv, moduleDir));
        }
        return out;
    }

    /** One resolved dimension: its name, the selected value name, and that value's overlay. */
    private record Chosen(String dimension, String value, Variants.Value overlay) {}

    private static @Nullable Chosen chooseCustom(Variants.Dimension dimension, Selection selection, boolean lenient) {
        String name = selection.values().get(dimension.name());
        if (name == null) name = selection.values().get("*"); // bare --variant <value>
        if (name == null) name = dimension.defaultValue();
        if (name == null && selection.firstUnselected() && !dimension.values().isEmpty())
            name = dimension.values().keySet().iterator().next();
        if (name == null) {
            if (lenient) return null;
            throw new JkBuildParseException("[java.variants." + dimension.name() + "] declares values "
                    + dimension.values().keySet() + " — select one with --variant "
                    + dimension.name() + "=<value>");
        }
        Variants.Value overlay = dimension.values().get(name);
        if (overlay == null) {
            throw new JkBuildParseException("no value `" + name + "` in [java.variants." + dimension.name()
                    + "] (declared: " + dimension.values().keySet() + ")");
        }
        return new Chosen(dimension.name(), name, overlay);
    }

    private static Chosen chooseBuildType(Variants decl, Selection selection) {
        Variants.Dimension dimension = decl.dimension(Variants.BUILD_TYPE)
                .orElseGet(() -> new Variants.Dimension(Variants.BUILD_TYPE, null, Map.of()));
        String name = selection.buildType() != null ? selection.buildType() : dimension.defaultValue();
        if (name == null) name = "debug";
        Variants.Value overlay = dimension.values().get(name);
        if (overlay == null) {
            if (!Variants.BUILT_IN_BUILD_TYPES.contains(name)) {
                throw new JkBuildParseException("no build type `" + name + "` in [java.variants.build-type]"
                        + " (declared: " + dimension.values().keySet()
                        + ", built-in: " + Variants.BUILT_IN_BUILD_TYPES + ")");
            }
            overlay = Variants.Value.EMPTY;
        }
        return new Chosen(Variants.BUILD_TYPE, name, overlay);
    }

    private static PluginConfig effective(
            PluginDescriptor manifest,
            PluginConfig config,
            List<Chosen> chosen,
            @Nullable Map<String, String> clientEnv,
            Path moduleDir) {
        Map<String, Object> values = new LinkedHashMap<>();
        Map<String, String> secrets = new LinkedHashMap<>(config.secrets());
        Set<String> env = new TreeSet<>(config.env());
        for (Map.Entry<String, Object> e : config.values().entrySet()) {
            // Group DEFINITIONS never ride flat; a same-named string REFERENCE does.
            if (manifest.subTables().containsKey(e.getKey()) && e.getValue() instanceof Map) continue;
            values.put(e.getKey(), e.getValue());
        }

        for (Chosen c : chosen) {
            Map<String, Object> overlay = c.overlay().pluginOverlays().get(manifest.table());
            if (overlay != null) values.putAll(overlay);
            values.put(
                    Variants.BUILD_TYPE.equals(c.dimension()) ? Variants.BUILD_TYPE : "variant." + c.dimension(),
                    c.value());
        }

        divertSecrets(manifest, values, secrets);

        // Named-group references (signing = "release" → [java.android.signing.release] flattens to
        // signing.<key>, secrets diverted to the side channel).
        for (PluginDescriptor.SubTable group : manifest.subTables().values()) {
            Object ref = values.get(group.table());
            if (!(ref instanceof String name) || name.isBlank()) continue;
            Map<String, Object> entry = config.group(group.table()).get(name);
            if (entry == null) {
                throw new JkBuildParseException("[" + manifest.path() + "] references " + group.table() + " = \"" + name
                        + "\" but declares no [" + manifest.path() + "." + group.table() + "." + name + "]");
            }
            Map<String, PluginDescriptor.SchemaKey> subSchema =
                    manifest.subSchemas().getOrDefault(group.schema(), Map.of());
            String where = manifest.path() + "." + group.table() + "." + name + ".";
            for (Map.Entry<String, Object> e : entry.entrySet()) {
                Object value = e.getValue();
                PluginDescriptor.SchemaKey schemaKey = subSchema.get(e.getKey());
                String flatKey = group.table() + "." + e.getKey();
                if (schemaKey != null && schemaKey.secret()) {
                    Object kept = divert(value, flatKey, secrets);
                    if (kept != null) values.put(flatKey, kept);
                    continue;
                }
                if (value instanceof String s) {
                    if (s.startsWith(EnvRead.PLUGIN_PREFIX)) env.add(EnvRead.pluginName(s));
                    value = resolveEnv(s, clientEnv, moduleDir, where + e.getKey());
                }
                values.put(flatKey, value);
            }
        }
        return new PluginConfig(config.id(), values, secrets, env);
    }

    /**
     * Moves {@code manifest}'s secrets off {@code values}: a top-level one, as written or as a
     * variant overlays it, and an entry's ({@code [generate.api] secret-env}), under {@code
     * <entry>.<key>}.
     */
    private static void divertSecrets(
            PluginDescriptor manifest, Map<String, Object> values, Map<String, String> secrets) {
        divertSecrets(values, manifest.schema(), "", secrets);
        Map<String, PluginDescriptor.SchemaKey> entrySchema = manifest.entrySchema() == null
                ? Map.of()
                : manifest.subSchemas().getOrDefault(manifest.entrySchema(), Map.of());
        if (entrySchema.values().stream().anyMatch(PluginDescriptor.SchemaKey::secret)
                && values.get(PluginConfig.ENTRIES) instanceof Map<?, ?> entries) {
            Map<String, Object> diverted = new LinkedHashMap<>();
            for (Map.Entry<?, ?> e : entries.entrySet()) {
                String name = String.valueOf(e.getKey());
                if (!(e.getValue() instanceof Map<?, ?> raw)) {
                    diverted.put(name, e.getValue());
                    continue;
                }
                Map<String, Object> entry = new LinkedHashMap<>();
                raw.forEach((k, v) -> entry.put(String.valueOf(k), v));
                divertSecrets(entry, entrySchema, name + ".", secrets);
                diverted.put(name, entry);
            }
            values.put(PluginConfig.ENTRIES, diverted);
        }
    }

    /**
     * Moves each {@code secret = true} key of {@code schema} that {@code values} sets onto {@code
     * secrets} under {@code prefix + key}, as {@link #divert} does.
     */
    private static void divertSecrets(
            Map<String, Object> values,
            Map<String, PluginDescriptor.SchemaKey> schema,
            String prefix,
            Map<String, String> secrets) {
        for (PluginDescriptor.SchemaKey key : schema.values()) {
            Object value = key.secret() ? values.get(key.name()) : null;
            if (value == null) continue;
            Object kept = divert(value, prefix + key.name(), secrets);
            if (kept == null) values.remove(key.name());
            else values.put(key.name(), kept);
        }
    }

    /**
     * Puts the variable a secret names on {@code secrets} under {@code key} and returns what stays
     * in the values: nothing for a string; for a string-map, each of its variables goes under
     * {@code key.<variable>} and the map stays naming those keys, so a step knows which secret is
     * which variable while no config says where it comes from.
     */
    private static @Nullable Object divert(Object value, String key, Map<String, String> secrets) {
        if (!(value instanceof Map<?, ?> map)) {
            secrets.put(key, EnvRead.pluginName(String.valueOf(value)));
            return null;
        }
        Map<String, String> keys = new LinkedHashMap<>();
        for (Map.Entry<?, ?> e : map.entrySet()) {
            String variable = String.valueOf(e.getKey());
            String secretKey = key + "." + variable;
            secrets.put(secretKey, EnvRead.pluginName(String.valueOf(e.getValue())));
            keys.put(variable, secretKey);
        }
        return keys;
    }

    /**
     * {@code env:NAME} indirection via {@link BuildEnv} (request env + {@code .env} files).
     * An unresolvable reference fails loudly — a signing config must never silently sign with an
     * empty credential.
     */
    private static String resolveEnv(
            String raw, @Nullable Map<String, String> clientEnv, Path moduleDir, String where) {
        if (!raw.startsWith(EnvRead.PLUGIN_PREFIX)) return raw;
        String name = EnvRead.pluginName(raw);
        // Prefer the client-shipped map (caller's shell) then BuildEnv (.env + session + process).
        String v = clientEnv == null ? null : clientEnv.get(name);
        if (v == null && moduleDir != null) {
            v = BuildEnv.forModule(moduleDir).apply(name);
        }
        if (v == null) v = BuildEnv.get(name);
        if (v == null) {
            throw new JkBuildParseException("[" + where + "] references env:" + name + " but " + name + " is not set");
        }
        return v;
    }
}
