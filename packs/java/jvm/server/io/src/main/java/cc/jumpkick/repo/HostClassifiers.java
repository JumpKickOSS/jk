// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.host.Platform;
import java.util.LinkedHashMap;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The properties Maven builds spell a platform classifier with, valued for one platform. OpenJFX's
 * parent sets {@code javafx.platform} from an OS-activated profile ({@code linux}, {@code
 * linux-aarch64}, {@code mac}, {@code mac-aarch64}, {@code win}); os-maven-plugin exports {@code
 * os.detected.name}, {@code os.detected.arch} and {@code os.detected.classifier} ({@code
 * linux-x86_64}, {@code osx-aarch_64}, {@code windows-x86_64}, …). Neither exists in a POM jk
 * reads on its own, so an effective model fills them for the platform this process builds for
 * ({@link Platform#host}), a POM that defines one itself keeping its own value, and a lock values
 * them once per platform it covers.
 */
public final class HostClassifiers {

    private HostClassifiers() {}

    /** The table for the platform this process builds for ({@link Platform#host}); empty on a host no lock covers. */
    public static Map<String, String> properties() {
        Platform host = Platform.host();
        return host == null ? Map.of() : properties(host);
    }

    /**
     * The table for {@code platform}: os-maven-plugin's three words always, OpenJFX's when it
     * publishes for the pair (it publishes nothing for Windows on arm64).
     */
    public static Map<String, String> properties(Platform platform) {
        String os =
                switch (platform.os()) {
                    case "darwin" -> "osx";
                    default -> platform.os();
                };
        String arch = "arm64".equals(platform.arch()) ? "aarch_64" : "x86_64";
        Map<String, String> out = new LinkedHashMap<>();
        out.put("os.detected.name", os);
        out.put("os.detected.arch", arch);
        out.put("os.detected.classifier", os + "-" + arch);
        String javafx = javafxPlatform(os, arch);
        if (javafx != null) out.put("javafx.platform", javafx);
        return Map.copyOf(out);
    }

    /** True when {@code name} is one of the properties this table values. */
    public static boolean names(String name) {
        return switch (name) {
            case "javafx.platform", "os.detected.name", "os.detected.arch", "os.detected.classifier" -> true;
            default -> false;
        };
    }

    /** OpenJFX's word for the pair; {@code null} for a pair OpenJFX does not publish. */
    private static @Nullable String javafxPlatform(String os, String arch) {
        boolean arm = "aarch_64".equals(arch);
        return switch (os) {
            case "linux" -> arm ? "linux-aarch64" : "linux";
            case "osx" -> arm ? "mac-aarch64" : "mac";
            case "windows" -> arm ? null : "win";
            default -> null;
        };
    }
}
