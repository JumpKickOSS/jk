// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.tool.NativeImageDriver;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The {@code native-image} launcher a member's image is linked with: the JDK the member builds on,
 * else the caller's {@code GRAALVM_HOME}, else the caller's {@code PATH} ({@link
 * NativeImageDriver#resolve}). Found while planning, so the action names the launcher it runs, its
 * key names the GraalVM (the member's toolchain is another JDK when the environment supplied it),
 * and a machine without one is told before anything compiles.
 */
final class NativeTool {

    private NativeTool() {}

    /** The launcher, and what of it the image is keyed on. */
    record Found(Path launcher, String identity) {}

    /**
     * The launcher for a member on the JDK at {@code javaHome}, in the caller's {@code env}. The
     * files the answer depends on, absent ones included, go to {@code reads}: a GraalVM installed
     * where the search looked, or replaced in place, plans the image again.
     *
     * @throws IOException naming every home searched, and how to install a GraalVM
     */
    static Found find(Path javaHome, Map<String, String> env, Set<String> reads) throws IOException {
        List<NativeImageDriver.Candidate> homes = new ArrayList<>();
        homes.add(new NativeImageDriver.Candidate("the JDK the module builds with", javaHome));
        String named = env.get("GRAALVM_HOME");
        if (named != null && !named.isBlank())
            homes.add(new NativeImageDriver.Candidate("$GRAALVM_HOME", Path.of(named)));
        for (NativeImageDriver.Candidate c : homes) {
            for (Path p : GraalLauncher.candidatesIn(c.home())) read(reads, p);
        }
        for (String entry : SearchPath.entries(env.get("PATH"))) {
            Path dir = SearchPath.path(entry);
            if (dir == null) continue;
            for (String name : GraalLauncher.filenames()) read(reads, dir.resolve(name));
        }
        Path launcher =
                NativeImageDriver.resolve(javaHome, env::get).orElseThrow(() -> NativeImageDriver.notFoundError(homes));
        return new Found(launcher, identity(launcher, reads));
    }

    /** The GraalVM {@code launcher} belongs to, by its release file; the launcher's own content without one. */
    private static String identity(Path launcher, Set<String> reads) throws IOException {
        Path real = launcher.toRealPath();
        read(reads, real);
        Path home = GraalLauncher.homeOf(real).orElse(null);
        Path release = home == null ? null : home.resolve("release");
        if (release != null) read(reads, release);
        return Hashing.sha256Hex(release != null && Files.isRegularFile(release) ? release : real);
    }

    private static void read(Set<String> reads, @Nullable Path p) {
        if (p != null && p.isAbsolute()) reads.add(p.normalize().toString());
    }
}
