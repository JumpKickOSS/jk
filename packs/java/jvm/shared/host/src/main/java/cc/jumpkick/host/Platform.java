// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.jspecify.annotations.Nullable;

/**
 * An operating system and architecture a lock covers, written {@code <os>-<arch>} in Go's words:
 * {@code linux-amd64}, {@code darwin-arm64}, {@code windows-amd64}. A dependency whose classifier
 * names the platform (OpenJFX's {@code ${javafx.platform}}, os-maven-plugin's {@code
 * ${os.detected.classifier}}) has one artifact per platform; a lock holds each covered platform's,
 * and a build takes the running host's.
 *
 * <p>The host is read from {@code os.name} and {@code os.arch}, unless {@link #ENV} names another
 * platform: a test builds as another host with it, and nothing else should set it.
 */
public record Platform(String os, String arch) {

    /** Names the platform this process builds for in place of the running host's. */
    public static final String ENV = "JK_PACK_JAVA_PLATFORM";

    /** Every platform jk releases for, the platforms a lock covers unless its manifest narrows them. */
    public static final List<Platform> ALL = List.of(
            new Platform("linux", "amd64"),
            new Platform("linux", "arm64"),
            new Platform("darwin", "amd64"),
            new Platform("darwin", "arm64"),
            new Platform("windows", "amd64"),
            new Platform("windows", "arm64"));

    public Platform {
        if (!List.of("linux", "darwin", "windows").contains(os)
                || !List.of("amd64", "arm64").contains(arch)) {
            throw new IllegalArgumentException("unknown platform `" + os + "-" + arch + "`");
        }
    }

    /** {@code <os>-<arch>}. */
    public String word() {
        return os + "-" + arch;
    }

    @Override
    public String toString() {
        return word();
    }

    /** The platform {@code word} names ({@code linux-amd64}); refused naming the words there are. */
    public static Platform parse(String word) {
        for (Platform p : ALL) {
            if (p.word().equals(word)) return p;
        }
        throw new IllegalArgumentException("unknown platform `" + word + "` (expected one of " + words(ALL) + ")");
    }

    /** The words of {@code platforms}, comma-separated, in their order. */
    public static String words(List<Platform> platforms) {
        List<String> out = new ArrayList<>(platforms.size());
        for (Platform p : platforms) out.add(p.word());
        return String.join(", ", out);
    }

    /**
     * The platform this process builds for: {@link #ENV}'s when set, else the running host's;
     * null on a host no lock covers (a riscv64 or FreeBSD machine).
     */
    public static @Nullable Platform host() {
        String named = ProcessEnv.get(ENV);
        if (named != null && !named.isBlank()) return parse(named.strip());
        return of(Os.name(), System.getProperty("os.arch"));
    }

    /** The platform of a host reporting {@code osName} and {@code osArch}, or null when no lock covers it. */
    public static @Nullable Platform of(@Nullable String osName, @Nullable String osArch) {
        String os =
                Os.isLinux(osName) ? "linux" : Os.isDarwin(osName) ? "darwin" : Os.isWindows(osName) ? "windows" : null;
        if (os == null || osArch == null) return null;
        String arch =
                switch (osArch.toLowerCase(Locale.ROOT)) {
                    case "amd64", "x86_64", "x64" -> "amd64";
                    case "aarch64", "arm64" -> "arm64";
                    default -> null;
                };
        return arch == null ? null : new Platform(os, arch);
    }
}
