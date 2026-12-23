// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import cc.jumpkick.model.Jlink;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.regex.Pattern;
import org.tomlj.TomlTable;

/** {@code [java.jlink]}: present (even empty) means the module packages a custom runtime image. */
final class ManifestJlink {

    static final String TABLE = "jlink";

    static final String MODULES = "modules";
    static final String STRIP_DEBUG = "strip-debug";
    static final String AOT_CACHE = "aot-cache";
    static final String JVM_ARGS = "jvm-args";
    static final String ARGS = "args";
    static final String START_TIMEOUT = "start-timeout";
    static final String TEST_START = "test-start";
    static final String TRAINING_ENV = "training-env";

    static final List<String> KEYS =
            List.of(MODULES, STRIP_DEBUG, AOT_CACHE, JVM_ARGS, ARGS, START_TIMEOUT, TEST_START, TRAINING_ENV);

    /** A JDK module name: dotted Java identifiers. */
    private static final Pattern MODULE_NAME = Pattern.compile("[A-Za-z_$][\\w$]*(\\.[A-Za-z_$][\\w$]*)*");

    private ManifestJlink() {}

    static Optional<Jlink> parse(TomlTable java) {
        if (java.contains(TABLE) && !java.isTable(TABLE)) {
            throw new JkBuildParseException(
                    "`java.jlink` must be a table: write [java.jlink], optionally with its keys");
        }
        TomlTable table = java.getTable(TABLE);
        if (table == null) return Optional.empty();
        rejectUnknownKeys(table, KEYS, "[java.jlink]");
        List<String> modules = JkBuildParser.optionalStringList(table, MODULES, "java.jlink." + MODULES);
        for (String module : modules) {
            if (!MODULE_NAME.matcher(module).matches()) {
                throw new JkBuildParseException(
                        "[java.jlink] modules are JDK module names, such as \"jdk.crypto.ec\"; got \"" + module + "\"");
            }
        }
        boolean stripDebug = bool(table, STRIP_DEBUG, true);
        Jlink.AotCache aot = aotCache(table);
        boolean testStart = bool(table, TEST_START, true);
        if (!testStart && aot != Jlink.AotCache.OFF) {
            throw new JkBuildParseException(
                    "[java.jlink] test-start = false leaves nothing to train the startup cache with;"
                            + " add aot-cache = false as well");
        }
        int timeout = Jlink.DEFAULT_START_TIMEOUT;
        if (table.contains(START_TIMEOUT)) {
            Long seconds = table.isLong(START_TIMEOUT) ? table.getLong(START_TIMEOUT) : null;
            if (seconds == null || seconds <= 0 || seconds > 3600) {
                throw new JkBuildParseException("[java.jlink] start-timeout is a number of seconds between 1 and 3600");
            }
            timeout = seconds.intValue();
        }
        return Optional.of(new Jlink(
                modules,
                stripDebug,
                aot,
                JkBuildParser.optionalStringList(table, JVM_ARGS, "java.jlink." + JVM_ARGS),
                JkBuildParser.optionalStringList(table, ARGS, "java.jlink." + ARGS),
                timeout,
                testStart,
                trainingEnv(table)));
    }

    private static boolean bool(TomlTable table, String key, boolean fallback) {
        if (!table.contains(key)) return fallback;
        if (!table.isBoolean(key)) throw new JkBuildParseException("[java.jlink] " + key + " must be true or false");
        return Boolean.TRUE.equals(table.getBoolean(key));
    }

    /** {@code true} (the default), {@code false}, or {@code "cds"}. */
    private static Jlink.AotCache aotCache(TomlTable table) {
        if (!table.contains(AOT_CACHE)) return Jlink.AotCache.AUTO;
        if (table.isBoolean(AOT_CACHE)) {
            return Boolean.TRUE.equals(table.getBoolean(AOT_CACHE)) ? Jlink.AotCache.AUTO : Jlink.AotCache.OFF;
        }
        if ("cds".equals(table.get(List.of(AOT_CACHE)))) return Jlink.AotCache.CDS;
        throw new JkBuildParseException("[java.jlink] aot-cache is true (an AOT cache on JDK 25+, a CDS archive below),"
                + " false, or \"cds\" (a CDS archive on any JDK)");
    }

    private static Map<String, String> trainingEnv(TomlTable table) {
        if (!table.contains(TRAINING_ENV)) return Map.of();
        if (!table.isTable(TRAINING_ENV)) {
            throw new JkBuildParseException(
                    "[java.jlink] training-env is a table of variables: [java.jlink.training-env] NAME = \"value\"");
        }
        TomlTable env = table.getTable(TRAINING_ENV);
        Map<String, String> out = new LinkedHashMap<>();
        if (env == null) return out;
        for (String name : env.keySet()) {
            Object value = env.get(List.of(name));
            if (!(value instanceof String) && !(value instanceof Long) && !(value instanceof Boolean)) {
                throw new JkBuildParseException("[java.jlink.training-env] " + name + " must be a string");
            }
            out.put(name, String.valueOf(value));
        }
        return out;
    }
}
