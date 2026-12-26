// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.NullnessConfig;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

/**
 * What a plugin step generated is not the module's to fix. {@code [java.nullness]} takes a class
 * marked {@code @Generated} for unannotated code ({@link NullnessConfig#GENERATED_CODE}), but Avro
 * and JAXB mark none of theirs, so the directories the steps wrote are kept from Error Prone, whose
 * plugin NullAway is.
 */
final class GeneratedSources {

    private static final String ERROR_PRONE = Planner.PLUGIN_FLAG + NullnessConfig.PLUGIN + " ";

    /** Error Prone's flag: one pattern, the last given, over a source file's whole path. */
    private static final String EXCLUDED = "-XepExcludedPaths:";

    private GeneratedSources() {}

    /**
     * {@code args}, with {@code dirs} added to the paths Error Prone skips when the arguments hold
     * {@code [java.nullness]}'s checks; as they are otherwise. A pattern the module set stays.
     */
    static List<String> unchecked(List<String> args, List<Path> dirs) {
        if (dirs.isEmpty()) return args;
        List<String> out = new ArrayList<>(args.size());
        for (String arg : args) out.add(arg.startsWith(ERROR_PRONE) ? unchecked(arg, dirs) : arg);
        return out;
    }

    private static String unchecked(String plugin, List<Path> dirs) {
        List<String> options = new ArrayList<>(List.of(plugin.split(" ")));
        if (!options.containsAll(NullnessConfig.GENERATED_CODE)) return plugin;
        List<String> patterns = new ArrayList<>();
        options.stream()
                .filter(o -> o.startsWith(EXCLUDED))
                .reduce((earlier, last) -> last)
                .ifPresent(o -> patterns.add(o.substring(EXCLUDED.length())));
        options.removeIf(o -> o.startsWith(EXCLUDED));
        for (Path dir : dirs) patterns.add(under(dir));
        options.add(EXCLUDED + "(?:" + String.join(")|(?:", patterns) + ")");
        return String.join(" ", options);
    }

    /**
     * A pattern of every file under {@code dir}. The plugin's options are one argument split at
     * spaces and a Windows path reads {@code /C:/...}, so any character but a plain one is any.
     */
    private static String under(Path dir) {
        return ".*" + dir.toAbsolutePath().normalize().toString().replaceAll("[^A-Za-z0-9_-]", ".") + "/.*";
    }
}
