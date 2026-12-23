// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * Parsed {@code [java.train]} / {@code [[java.train.profile]]} from {@code jk.toml}.
 *
 * <p>See {@code docs/features/dynamic-surface.md}. Training is opt-in ({@code jk train}); default
 * {@code jk build} never runs it.
 */
public record TrainConfig(
        @Nullable String command,
        @Nullable String commitTo,
        boolean requireFresh,
        boolean aotCache,
        List<Profile> profiles) {

    public static final TrainConfig EMPTY = new TrainConfig(null, null, false, false, List.of());

    public TrainConfig {
        profiles = profiles == null || profiles.isEmpty() ? List.of() : List.copyOf(profiles);
    }

    /** One observation configuration: env, system properties, and process args. */
    public record Profile(String name, Map<String, String> env, Map<String, String> properties, List<String> args) {
        public Profile {
            Objects.requireNonNull(name, "name");
            if (name.isBlank()) throw new IllegalArgumentException("profile name must not be blank");
            env = env == null || env.isEmpty() ? Map.of() : Map.copyOf(new LinkedHashMap<>(env));
            properties =
                    properties == null || properties.isEmpty() ? Map.of() : Map.copyOf(new LinkedHashMap<>(properties));
            args = args == null || args.isEmpty() ? List.of() : List.copyOf(args);
        }
    }
}
