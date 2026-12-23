// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import java.util.ArrayList;
import java.util.List;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/**
 * The {@code [java.jar]} table: what the module's jar leaves out of its classes, as a build's jar task
 * declares it (Gradle's {@code jar { exclude(...) }}, Maven's jar plugin {@code <excludes>}).
 */
final class ManifestJar {

    static final String TABLE = "jar";

    static final List<String> KEYS = List.of("exclude");

    private static final String SHAPE =
            "[java.jar] exclude must be an array of globs over entry names: exclude = [\"org/acme/internal/**\"]";

    private ManifestJar() {}

    /** {@code [java.jar] exclude}, in manifest order; empty when the table or key is absent. */
    static List<String> exclude(TomlTable java) {
        if (java.contains(TABLE) && !java.isTable(TABLE)) {
            throw new JkBuildParseException("`java.jar` must be a table — use [java.jar]");
        }
        TomlTable table = java.getTable(TABLE);
        if (table == null) return List.of();
        rejectUnknownKeys(table, KEYS, "[java.jar]");
        if (!table.contains("exclude")) return List.of();
        if (!(table.get("exclude") instanceof TomlArray values))
            throw JkBuildParseException.at(table, "exclude", SHAPE);
        List<String> out = new ArrayList<>();
        for (int i = 0; i < values.size(); i++) {
            if (!(values.get(i) instanceof String glob) || glob.isBlank()) {
                throw JkBuildParseException.at(table, "exclude", SHAPE);
            }
            String g = glob.trim();
            if (g.startsWith("/")) throw JkBuildParseException.at(table, "exclude", SHAPE + " (no leading /)");
            if (!out.contains(g)) out.add(g);
        }
        return List.copyOf(out);
    }
}
