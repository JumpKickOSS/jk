// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.engine.plugin.PluginJar;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The SDK floor a pinned third-party plugin forks with: {@code jk-plugin-sdk} and {@code jk-host}
 * at the plugin's SDK version, riding in the consumer's lock as ordinary {@link Scope#PLUGIN} rows
 * resolved from the consumer's declared repositories. The fork classpath is the plugin's jar plus
 * these rows; nothing of the module's own compiles or runs with them.
 *
 * <p>The version is the one the plugin's manifest names ({@code [plugin] sdk}); a manifest
 * without it is pinned at the running jk's version, and the lock says so in its notes.
 */
public final class PluginSdkFloor {

    private PluginSdkFloor() {}

    /** The SDK floor's artifacts, in classpath order. */
    public static final List<String> ARTIFACTS = List.of("jk-plugin-sdk", "jk-host");

    /** True for a {@code [java.plugins]} declaration that forks third-party code: any pin that is not first-party. */
    public static boolean needsFloor(PluginDeclaration decl) {
        return !PluginJar.GROUP.equals(decl.group());
    }

    /**
     * The jars a plugin pinned by coordinate at {@code root} runs on besides its own, from its POMs
     * (resolved as a tool's runtime closure), in classpath order. Its SDK is among them when its POM
     * names it at run time. A jar whose classifier names the platform is there for each of {@code
     * platforms}.
     */
    public static List<ClosureJar> closure(RepoGroup repos, Coordinate root, List<Platform> platforms)
            throws IOException, InterruptedException {
        List<ClosureJar> out = new ArrayList<>();
        for (ClosureJar jar : ToolClosures.runtimeJars(root, platforms, repos)) {
            if (!jar.jar().module().equals(root.module())) out.add(jar);
        }
        return List.copyOf(out);
    }

    /** The SDK floor's jars at {@code version}, in classpath order. */
    public static List<Coordinate> floor(String version) {
        List<Coordinate> out = new ArrayList<>();
        for (String artifact : ARTIFACTS) out.add(Coordinate.of(PluginJar.GROUP, artifact, version));
        return List.copyOf(out);
    }

    /** The SDK version a plugin's floor pins: the manifest's {@code sdk}, else the running jk's. */
    public static String version(@Nullable PluginDescriptor manifest) {
        return manifest == null || manifest.sdk() == null ? JkVersion.VERSION : manifest.sdk();
    }

    /** The one sentence for a plugin of whose SDK floor no declared repository serves {@code jar}. */
    public static String missing(String coordinate, Coordinate jar) {
        return coordinate + " needs " + jar.toGav()
                + ", which no repository serves; add one to [java.repositories] and run jk lock";
    }
}
