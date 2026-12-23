// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.util.List;

/**
 * Merges file layers and {@code JK_*} env into a {@link JkConfig}. CLI flags are applied by the
 * caller. Reads only the {@code [config]} table.
 */
public final class JkConfigLoader {

    private JkConfigLoader() {}

    /** The {@code [config]} table, in {@code ~/.jk/config.toml} and a project's {@code jk.toml} alike. */
    public static final UserConfigTable CONFIG = UserConfigTable.of("config");

    /** The keys of a {@code [config]} table; a project's {@code jk.toml} refuses any other. */
    public static final List<String> KEYS =
            CONFIG.keys().stream().map(UserConfigTable.Key::name).toList();
}
