// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * Lenient TOML coercion for config views: wrong type / blank / absent → empty {@link Optional},
 * never throws. Works on root {@link TomlParseResult} and nested {@link TomlTable}s alike.
 */
public final class TomlValues {

    private TomlValues() {}

    /** A non-blank string value; absent table/key, blank, or wrong type → empty. */
    public static Optional<String> optString(@Nullable TomlTable table, String key) {
        if (table == null) return Optional.empty();
        return (table.get(key) instanceof String s && !s.isBlank()) ? Optional.of(s) : Optional.empty();
    }

    /**
     * A TOML array of strings; absent table/key or non-array → empty list. Non-string elements are
     * skipped rather than failing the whole list.
     */
    public static List<String> stringList(TomlTable table, String key) {
        if (table == null || !(table.getArray(key) instanceof TomlArray arr)) return List.of();
        List<String> out = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            if (arr.get(i) instanceof String s) out.add(s);
        }
        return out;
    }
}
