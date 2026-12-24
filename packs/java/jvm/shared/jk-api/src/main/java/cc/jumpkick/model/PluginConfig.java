// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;

/**
 * Schema-validated plugin-owned {@code jk.toml} table on the project model. Values: String,
 * Boolean, Long, List, or nested group maps (via {@link #group}). Insertion order preserved.
 *
 * <p>The worker SPI keeps a same-shape {@code cc.jumpkick.plugin.PluginConfig} for forked
 * plugins (JDK 17). This type is the front-end/engine model so {@code :jk-api} does not
 * depend on {@code :plugin-sdk}.
 *
 * @param secrets the resolved values of the schema's {@code secret = true} keys, by key ({@code
 *     signing.store-password} for one in a named group): never in {@link #values}, so never in a
 *     describe request, a config token or {@link #toString}; a step or packager of this plugin alone
 *     receives them
 * @param env the caller's variables whose values stand in {@link #values} ({@code env:NAME} in a
 *     key that is no secret): a key made of the values says so
 */
public record PluginConfig(String id, Map<String, Object> values, Map<String, String> secrets, Set<String> env) {

    public PluginConfig {
        Objects.requireNonNull(id, "id");
        values = values == null || values.isEmpty()
                ? Map.of()
                : Collections.unmodifiableMap(new LinkedHashMap<>(values));
        secrets = secrets == null || secrets.isEmpty()
                ? Map.of()
                : Collections.unmodifiableMap(new LinkedHashMap<>(secrets));
        env = env == null ? Set.of() : Set.copyOf(env);
    }

    /** A config with no secrets that took nothing from the environment. */
    public PluginConfig(String id, Map<String, Object> values) {
        this(id, values, Map.of(), Set.of());
    }

    /** This config with other values made of its own. */
    public PluginConfig withValues(Map<String, Object> changed) {
        return new PluginConfig(id, changed, secrets, env);
    }

    /** The id and values; a secret shows by its key alone. */
    @Override
    public String toString() {
        return "PluginConfig[id=" + id + ", values=" + values + ", secrets=" + secrets.keySet() + "]";
    }

    /** A required-by-schema string — the schema guarantees presence, so absent is a bug. */
    public String string(String key) {
        Object v = values.get(key);
        if (v instanceof String s) return s;
        throw new IllegalStateException("[java." + id + "]." + key + " missing — schema should have required it");
    }

    /** An optional string, empty when the key is absent. */
    public Optional<String> stringOpt(String key) {
        return values.get(key) instanceof String s ? Optional.of(s) : Optional.empty();
    }

    /** A tri-state bool: empty when unset (no default in the schema). */
    public Optional<Boolean> bool(String key) {
        return values.get(key) instanceof Boolean b ? Optional.of(b) : Optional.empty();
    }

    /** A bool with a call-site fallback (schema defaults are already applied at parse). */
    public boolean bool(String key, boolean fallback) {
        return bool(key).orElse(fallback);
    }

    /** A string list; empty when absent. */
    @SuppressWarnings("unchecked")
    public List<String> stringList(String key) {
        return values.get(key) instanceof List<?> l ? (List<String>) l : List.of();
    }

    /**
     * A nested-table group ({@code [java.android.signing.<name>]} entries): entry name → its
     * validated key/value map. Empty when the group is absent.
     */
    @SuppressWarnings("unchecked")
    public Map<String, Map<String, Object>> group(String key) {
        Object v = values.get(key);
        if (!(v instanceof Map<?, ?> m)) return Map.of();
        return (Map<String, Map<String, Object>>) m;
    }

    public long intValue(String key, long fallback) {
        return values.get(key) instanceof Long l ? l : fallback;
    }

    /** A {@code string-map} key ({@code options = { a = "1" }}); empty when absent. */
    @SuppressWarnings("unchecked")
    public Map<String, String> stringMap(String key) {
        return values.get(key) instanceof Map<?, ?> m ? (Map<String, String>) m : Map.of();
    }

    /**
     * The key the owned table's {@code [entries]} ride under: entry name → its validated values.
     * Not a bare TOML key, so no schema key or entry name can collide with it.
     */
    public static final String ENTRIES = "*";

    /** The {@code [<table>.<name>]} entries, in declaration order; empty when the table has none. */
    public Map<String, Map<String, Object>> entries() {
        return group(ENTRIES);
    }
}
