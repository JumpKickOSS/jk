// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.host.Platform;
import cc.jumpkick.model.Coordinate;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * One jar of a tool's or plugin's locked closure, written {@code group:artifact:version[:classifier]}
 * and, for a jar whose classifier names the platform, {@code  for <platform>[,<platform>]} after it:
 * the closure holds every locked platform's, and a build loads its host's.
 *
 * @param platforms the platforms that load it, sorted; empty for a jar every platform loads
 */
public record ClosureJar(Coordinate jar, List<String> platforms) {

    private static final String FOR = " for ";

    public ClosureJar {
        Objects.requireNonNull(jar, "jar");
        platforms = platforms.stream().sorted().toList();
        for (String platform : platforms) Platform.parse(platform);
    }

    /** {@code jar}, loaded on every platform. */
    public static ClosureJar everywhere(Coordinate jar) {
        return new ClosureJar(jar, List.of());
    }

    public static ClosureJar parse(String line) {
        int at = line.indexOf(FOR);
        if (at < 0) return everywhere(Coordinate.parse(line));
        return new ClosureJar(
                Coordinate.parse(line.substring(0, at)),
                List.of(line.substring(at + FOR.length()).split(",")));
    }

    /** Whether a build on {@code host} (null: a host no lock covers) loads it. */
    public boolean on(@Nullable Platform host) {
        return platforms.isEmpty() || (host != null && platforms.contains(host.word()));
    }

    /**
     * The jars of {@code closure} a build on {@code host} loads, in order. A module the closure holds
     * for other platforms alone is refused, naming it: without its jar {@code what} fails later and
     * less plainly.
     */
    public static List<ClosureJar> forHost(String what, List<ClosureJar> closure, @Nullable Platform host)
            throws IOException {
        List<ClosureJar> out = new ArrayList<>();
        for (ClosureJar jar : closure) {
            if (jar.on(host)) out.add(jar);
        }
        for (ClosureJar other : closure) {
            if (other.on(host)) continue;
            String module = other.jar().module();
            boolean held = out.stream()
                    .anyMatch(o -> !o.platforms().isEmpty() && o.jar().module().equals(module));
            if (held) continue;
            String on = host == null ? "this host" : host.word();
            throw new IOException(
                    what + " runs on " + module + " " + other.jar().version()
                            + ", published per platform, and jk-lock.toml pins none for " + on + " (it has "
                            + closure.stream()
                                    .filter(o -> o.jar().module().equals(module))
                                    .map(o -> o.jar().classifier() + "")
                                    .collect(Collectors.joining(", "))
                            + "); where one is published, add " + on
                            + " to [java.resolve] lock-platforms if it is narrowed, and run jk lock");
        }
        return List.copyOf(out);
    }

    @Override
    public String toString() {
        return platforms.isEmpty() ? jar.toString() : jar + FOR + String.join(",", platforms);
    }
}
