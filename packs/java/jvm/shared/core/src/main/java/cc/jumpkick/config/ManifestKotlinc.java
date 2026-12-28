// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.model.KotlincConfig;
import java.util.List;
import org.tomlj.TomlTable;

/**
 * {@code [java.kotlinc]}, the arguments the Kotlin compiles are given:
 *
 * <pre>
 * [java.kotlinc]
 * args = ["-opt-in=kotlin.contracts.ExperimentalContracts", "-Werror"]
 *
 * [java.kotlinc.test]
 * args = []
 * </pre>
 *
 * The tests compile with the main ones unless {@code [java.kotlinc.test]} says others, which then
 * replace them. What jk sets itself is refused with the key to write ({@link KotlincArgs}).
 */
public final class ManifestKotlinc {

    private ManifestKotlinc() {}

    static final String TABLE = "kotlinc";

    /** The keys {@code [java.kotlinc]} may carry. */
    public static final List<String> KEYS = List.of("args", "test");

    /** The keys {@code [java.kotlinc.test]} may carry. */
    public static final List<String> TEST_KEYS = List.of("args");

    static KotlincConfig parse(TomlTable java) {
        String at = "[" + JavaTable.key(TABLE) + "]";
        TomlTable main = TomlTableReader.optionalTable(java, TABLE, "`" + JavaTable.key(TABLE) + "`");
        if (main == null) return KotlincConfig.EMPTY;
        String testAt = "[" + JavaTable.key(TABLE) + ".test]";
        TomlTable test = TomlTableReader.optionalTable(main, "test", "`" + JavaTable.key(TABLE) + ".test`");
        return new KotlincConfig(
                args(main, KEYS, at), test == null ? null : new KotlincConfig(args(test, TEST_KEYS, testAt), null));
    }

    private static List<String> args(TomlTable table, List<String> known, String at) {
        TomlTableReader.rejectUnknownKeys(table, known, at);
        List<String> args = JkBuildParser.optionalStringList(table, "args", at + " args");
        KotlincArgs.check(args, at + " args");
        return args;
    }
}
