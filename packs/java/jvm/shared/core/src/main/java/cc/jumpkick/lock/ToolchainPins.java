// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.config.TomlFile;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The workspace lock's {@code [jdk]} / {@code [graal]} toolchain pins and its {@code [node]} version
 * and package manager ({@code pnpm@10.18.1}), read from the lock's head ({@link TomlFile#head}) — not {@link LockfileReader} —
 * because the lockfile can be large and callers include the per-prompt shell hook. A table naming
 * neither a vendor nor a version reads as absent.
 */
public record ToolchainPins(
        @Nullable JdkPin jdk,
        @Nullable GraalPin graal,
        @Nullable String node,
        @Nullable String nodePackageManager) {

    public static final ToolchainPins NONE = new ToolchainPins(null, null, null, null);

    private static final List<String> FIELDS =
            List.of("suggested-vendor", "suggested-version", "required-vendor", "required-version");

    /** Pins of the lock owning {@code projectDir} (workspace-aware); {@link #NONE} without a lock. */
    public static ToolchainPins scan(Path projectDir) {
        Path lockPath = LockPaths.lockFile(projectDir);
        if (!Files.isRegularFile(lockPath)) return NONE;
        int n = FIELDS.size();
        String[] keys = new String[n * 2 + 2];
        for (int i = 0; i < n; i++) {
            keys[i] = "jdk." + FIELDS.get(i);
            keys[n + i] = "graal." + FIELDS.get(i);
        }
        keys[n * 2] = "node.version";
        keys[n * 2 + 1] = "node.package-manager";
        TomlFile scan = TomlFile.head(lockPath);
        String node = ToolchainPin.blankToEmpty(scan.get("node.version"));
        String pm = ToolchainPin.blankToEmpty(scan.get("node.package-manager"));
        return new ToolchainPins(
                pin(scan, "jdk", JdkPin::new),
                pin(scan, "graal", GraalPin::new),
                node.isEmpty() ? null : node,
                node.isEmpty() || pm.isEmpty() ? null : pm);
    }

    private static <T extends ToolchainPin> @Nullable T pin(TomlFile scan, String table, Pins<T> factory) {
        T pin = factory.of(
                ToolchainPin.blankToEmpty(scan.get(table + ".suggested-vendor")),
                ToolchainPin.blankToEmpty(scan.get(table + ".suggested-version")),
                ToolchainPin.blankToEmpty(scan.get(table + ".required-vendor")),
                ToolchainPin.blankToEmpty(scan.get(table + ".required-version")));
        return pin.isEmpty() ? null : pin;
    }

    /** The four-argument constructor shared by {@link JdkPin} and {@link GraalPin}. */
    private interface Pins<T> {
        T of(String suggestedVendor, String suggestedVersion, String requiredVendor, String requiredVersion);
    }
}
