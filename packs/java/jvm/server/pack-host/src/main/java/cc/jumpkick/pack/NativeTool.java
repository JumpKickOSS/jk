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

    /**
     * The launcher, the GraalVM it belongs to, what of that the image is keyed on, and what of the
     * caller's settings the search passed over, or null.
     */
    record Found(
            Path launcher,
            Path home,
            String identity,
            @Nullable String passedOver) {}

    /**
     * The launcher for a member on the JDK at {@code javaHome}, in the caller's {@code env}. The
     * files the answer depends on, absent ones included, go to {@code reads}: a GraalVM installed
     * where the search looked, or replaced in place, plans the image again.
     *
     * @throws IOException naming every home searched, and how to install a GraalVM; or the launcher
     *     found, when it is in no GraalVM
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
        Path real = launcher.toRealPath();
        read(reads, real);
        Path home = home(launcher, real);
        Path release = home.resolve("release");
        read(reads, release);
        return new Found(launcher, home, Hashing.sha256Hex(release), passedOver(javaHome, named, home));
    }

    /**
     * The GraalVM {@code launcher}, which is {@code real}, belongs to: what the image is keyed on.
     * A version manager's shim is in none and tells nothing: it runs whichever GraalVM its own
     * settings name that day, and what one linked would be served for another.
     */
    private static Path home(Path launcher, Path real) throws IOException {
        Path home = GraalLauncher.homeOf(real).orElse(null);
        if (home != null && Files.isRegularFile(home.resolve("release"))) return home;
        throw new IOException(launcher + " is not in a GraalVM's home, so which GraalVM it runs cannot be told (a"
                + " version manager's shim?); set GRAALVM_HOME to the home of the one to link with");
    }

    /** That {@code $GRAALVM_HOME} named a directory without a launcher and {@code home} serves, or null. */
    private static @Nullable String passedOver(Path javaHome, @Nullable String named, Path home) {
        if (named == null || named.isBlank()) return null;
        if (GraalLauncher.in(javaHome).isPresent()
                || GraalLauncher.in(Path.of(named)).isPresent()) return null;
        return "GRAALVM_HOME=" + named + " has no " + GraalLauncher.NAME + " (looked in " + GraalLauncher.searchedDirs()
                + "); linked with " + home + ", found on PATH";
    }

    private static void read(Set<String> reads, @Nullable Path p) {
        if (p != null && p.isAbsolute()) reads.add(p.normalize().toString());
    }
}
