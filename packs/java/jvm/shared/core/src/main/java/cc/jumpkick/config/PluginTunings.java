// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlTable;

/**
 * The project's {@code [java.jvm]} laid over the client's {@link PluginTuning} ({@link
 * #overlayProject}) at worker-fork time.
 *
 * <p>The {@code JK_JVM_*} variables are the shell's spelling of {@code --jvm-arg} and
 * {@code --ram-percent}: read once, client-side, where the process really is the caller's shell,
 * and carried on the request beside the flags. The engine is a daemon whose own environment is
 * whichever shell started it, so nothing on its side reads them — a resident engine that did kept
 * the first terminal's worker-JVM flags for every later one until {@code jk engine stop}.
 */
public final class PluginTunings {

    private PluginTunings() {}

    /**
     * Overlay {@code high} onto {@code low}: high's non-null scalars win; args concatenate (low
     * first).
     */
    private static PluginTuning overlay(PluginTuning high, PluginTuning low) {
        List<String> args = new ArrayList<>(low.extraArgs());
        args.addAll(high.extraArgs());
        return new PluginTuning(
                high.maxRamPercent() != null ? high.maxRamPercent() : low.maxRamPercent(),
                high.gc() != null ? high.gc() : low.gc(),
                high.stringDedup() != null ? high.stringDedup() : low.stringDedup(),
                args);
    }

    /**
     * Overlay {@code base} (the client's flag/env layers) onto {@code projectDir/jk.toml [java.jvm]}:
     * base's scalars win; the table's args run first. Engine-side only (tomlj).
     */
    public static PluginTuning overlayProject(PluginTuning base, Path projectDir) {
        PluginTuning eff = base == null ? PluginTuning.NONE : base;
        return projectDir == null ? eff : overlay(eff, JkBuildParser.jvmTuning(ManifestPaths.manifestIn(projectDir)));
    }

    /** The keys {@code [java.jvm]} reads; any other is refused. */
    static final List<String> KEYS = List.of("max-ram-percent", "gc", "string-dedup", "args");

    /**
     * The collectors {@code [java.jvm] gc} names, in any case: {@code default} and {@code none} leave the
     * choice to the JVM.
     */
    static final List<String> GC_NAMES = List.of("default", "none", "g1", "zgc", "parallel", "serial");

    /**
     * The {@code [java.jvm]} table of a parsed {@code jk.toml}, or {@link PluginTuning#NONE} when it is
     * absent. Reached through {@link JkBuildParser#jvmTuning(Path)}, which owns the read, and run by
     * every full parse for its checks. An unknown key, a value of the wrong type, a {@code
     * max-ram-percent} outside {@code --ram-percent}'s range or a collector no fork knows fails the
     * parse at the key; {@code max-ram-percent} takes a TOML integer or float.
     */
    static PluginTuning fromToml(TomlTable java) {
        TomlTable jvm = TomlTableReader.optionalTable(java, "jvm", "`java.jvm`");
        if (jvm == null) return PluginTuning.NONE;
        TomlTableReader.rejectUnknownKeys(jvm, KEYS, "[java.jvm]");
        String gc = TomlTableReader.optionalString(jvm, "gc", "java.jvm.gc");
        if (gc != null && !GC_NAMES.contains(gc.toLowerCase(Locale.ROOT))) {
            throw JkBuildParseException.at(jvm, "gc", "java.jvm.gc must be one of " + String.join(", ", GC_NAMES));
        }
        return new PluginTuning(
                maxRamPercent(jvm),
                gc,
                TomlTableReader.optionalBool(jvm, "string-dedup", "java.jvm.string-dedup"),
                JkBuildParser.optionalStringList(jvm, "args", "java.jvm.args"));
    }

    /** {@code max-ram-percent}, a number above 0 and at most 100 as {@code --ram-percent} takes; null when absent. */
    private static @Nullable Double maxRamPercent(TomlTable jvm) {
        Object value = jvm.get(List.of("max-ram-percent"));
        if (value == null) return null;
        double pct = value instanceof Long n ? n : value instanceof Double d ? d : Double.NaN;
        if (pct > 0 && pct <= 100) return pct;
        throw JkBuildParseException.at(
                jvm, "max-ram-percent", "java.jvm.max-ram-percent must be a number above 0 and at most 100");
    }
}
