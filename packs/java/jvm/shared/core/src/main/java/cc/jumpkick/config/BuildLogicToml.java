// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Where a project's build logic lives: {@code [java.build].logic}, else {@value #DEFAULT_DIR}/.
 *
 * <p>{@value #JK_DIR}/ holds a project's checked-in jk state, one subdirectory per concern; only
 * {@value #DEFAULT_DIR}/ is build logic. A script left at the top of {@value #JK_DIR}/ is not read.
 *
 * <p>One answer for every caller: the engine that runs the logic, the plan that lists its tasks and
 * the keys that hash its scripts ask here, so none of them can name a directory another does not.
 */
public final class BuildLogicToml {

    /** A project's checked-in jk state: one subdirectory per concern, none of it generated. */
    public static final String JK_DIR = ".jk";

    /** The build scripts' directory, the default {@code [java.build].logic}. */
    public static final String DEFAULT_DIR = JK_DIR + "/scripts";

    private static final String LOGIC = JavaTable.key("build.logic");

    private BuildLogicToml() {}

    /** A project's resolved build-logic directory. */
    public record Logic(Path dir) {}

    /**
     * Resolve build logic for {@code projectDir}: empty when it is switched off
     * ({@code logic = false} / {@code no} / {@code 0} / {@code off} / {@code none} / {@code
     * disable}) or when the directory does not exist.
     *
     * @throws IllegalStateException when {@code [java.build].logic} points outside the project root
     */
    public static Optional<Logic> resolve(Path projectDir) {
        if (projectDir == null) return Optional.empty();
        Path root = projectDir.toAbsolutePath().normalize();
        TomlFile scan = TomlFile.read(ManifestPaths.manifestIn(root));

        String declared = scan.get(LOGIC);
        if (declared != null && !declared.isBlank()) {
            if (isOff(declared)) return Optional.empty();
            return Optional.ofNullable(declaredDir(root, declared.trim()));
        }
        Path dir = root.resolve(DEFAULT_DIR);
        return Files.isDirectory(dir) ? Optional.of(new Logic(dir)) : Optional.empty();
    }

    /**
     * The directory {@link #resolve} reads for {@code projectDir}, whether or not it exists yet:
     * {@code [java.build].logic}'s, else {@value #DEFAULT_DIR}; empty when build logic is switched off
     * or the declared directory is refused. For a reader that must see the directory appear (a
     * cached plan's inputs).
     */
    public static Optional<Path> watched(Path projectDir) {
        if (projectDir == null) return Optional.empty();
        Path root = projectDir.toAbsolutePath().normalize();
        String declared = TomlFile.read(ManifestPaths.manifestIn(root)).get(LOGIC);
        if (declared == null || declared.isBlank()) return Optional.of(root.resolve(DEFAULT_DIR));
        if (isOff(declared)) return Optional.empty();
        Path dir = root.resolve(declared.trim()).normalize();
        return dir.startsWith(root) ? Optional.of(dir) : Optional.empty();
    }

    /** {@code logicDir} as a project spells it: {@code .jk/scripts} for the default, else its own name. */
    public static String shown(Path logicDir) {
        Path parent = logicDir.getParent();
        String name = String.valueOf(logicDir.getFileName());
        boolean underJk = parent != null
                && parent.getFileName() != null
                && parent.getFileName().toString().equals(JK_DIR);
        return underJk ? JK_DIR + "/" + name : name;
    }

    /**
     * The build-logic directory of {@code moduleDir} as a list: the one {@link #resolve} finds, or
     * none. For a reader that hashes or scans it; a {@code [java.build].logic} that {@link #resolve}
     * refuses is refused by the build itself, with its message.
     */
    public static List<Path> dirs(Path moduleDir) {
        try {
            return resolve(moduleDir).map(l -> List.of(l.dir())).orElse(List.of());
        } catch (IllegalStateException refused) {
            return List.of();
        }
    }

    /**
     * The off spellings. {@link EnvValues#parseBool} owns the general truth set; {@code none} and
     * {@code disable} are this key's own two extras.
     */
    private static boolean isOff(String raw) {
        String n = raw.trim().toLowerCase(Locale.ROOT);
        return EnvValues.parseBool(n).filter(on -> !on).isPresent() || n.equals("none") || n.equals("disable");
    }

    private static @Nullable Logic declaredDir(Path root, String logicRel) {
        Path dir = root.resolve(logicRel).normalize();
        if (!dir.startsWith(root)) {
            throw new IllegalStateException("[java.build].logic must stay under the project root: " + logicRel);
        }
        if (!Files.isDirectory(dir)) return null;
        return new Logic(dir);
    }
}
