// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.ToolchainSpec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The {@code native-image} launcher a member's image is linked with: the JDK the member builds on,
 * else the caller's {@code GRAALVM_HOME}, else the caller's {@code PATH}, else the GraalVM jkd
 * binds for the role {@value #ROLE}, installing one when the machine has none ({@link Ask}). The
 * first that serves {@code [java.native] graal} is taken. Found while planning, so the action names
 * the launcher it runs, its key names the GraalVM (the member's toolchain is another JDK), and a
 * machine without one is told before anything compiles.
 */
final class NativeTool {

    private NativeTool() {}

    /** The role of the request ({@code ToolchainRequest.role}). */
    static final String ROLE = "native";

    /** The GraalVM the remedy installs for a member of an older level: the LTS with the longest life left. */
    private static final int INSTALLABLE = 25;

    /**
     * What a member asks of the GraalVM: {@code [java.native] graal}, and the level its classes are
     * compiled for, which the image builder must read.
     */
    record Ask(ToolchainSpec graal, int release) {

        /** Whether the table binds, rather than suggests. */
        boolean required() {
            return !graal.requiredVendor().isEmpty() || !graal.requiredVersion().isEmpty();
        }

        /** Why the GraalVM {@code identity} of Java {@code java} does not serve, or null when it does. */
        @Nullable
        String refuses(String identity, int java) {
            if (java != 0 && java < release)
                return "is Java " + java + ", and the code is compiled for Java " + release;
            if (!required()) return null;
            int at = identity.lastIndexOf('-');
            String vendor = JdkToolchain.vendorNamed(graal.requiredVendor());
            boolean ok = (vendor.isEmpty() || vendor.equals(at < 0 ? "" : identity.substring(0, at)))
                    && JdkTable.admits(identity.substring(at + 1), graal.requiredVersion());
            return ok
                    ? null
                    : "is " + identity + ", and [java.native] graal requires "
                            + request().substring(1);
        }

        /**
         * The request jkd binds: with nothing named, GraalVM Community of the member's level or later,
         * whose licence asks nothing of the user; a vendor alone, its GraalVM of that level or later;
         * exact when the table binds.
         */
        String request() {
            String vendor = JdkToolchain.vendorNamed(graal.vendor());
            String version = graal.version();
            if (vendor.isEmpty() && !required()) vendor = JdkToolchain.GRAALVM_CE;
            String asked;
            if (version.isEmpty()) asked = vendor + " >=" + release;
            else if (version.startsWith(">="))
                asked = (vendor + " " + version + " <" + (JdkTable.major(version) + 1)).strip();
            else asked = vendor.isEmpty() ? version : vendor + "-" + version;
            return required() ? "=" + asked : asked;
        }

        /** What {@code jk toolchain install jdk} takes to install one that serves. */
        String installable() {
            if (graal.isEmpty()) return "=" + JdkToolchain.GRAALVM_CE + "-" + Math.max(release, INSTALLABLE);
            return required() ? request() : "=" + request();
        }

        /** {@code member}'s request for its GraalVM (PlanResult.needs). */
        Map<String, Object> need(String member) {
            return J.obj(
                    "member",
                    member,
                    "request",
                    J.obj(
                            "kind",
                            JdkToolchain.KIND,
                            "role",
                            ROLE,
                            "request",
                            request(),
                            "level",
                            Integer.toString(release),
                            "features",
                            J.list(GraalLauncher.NAME)));
        }
    }

    /**
     * The launcher, the GraalVM it belongs to by home and name, what of that the image is keyed on,
     * and what of the caller's settings the search passed over, each with why (the member's own JDK is none).
     */
    record Found(Path launcher, Path home, String name, String identity, List<String> passedOver) {}

    /** No GraalVM serves: every place looked in, and how to have one. */
    static final class None extends IOException {
        private static final long serialVersionUID = 1L;

        None(String message) {
            super(message);
        }
    }

    /**
     * The launcher for a member on the JDK at {@code javaHome} that asks {@code ask}, in the
     * caller's {@code env}, {@code bound} being the GraalVM jkd bound for it, or null. The files the
     * answer depends on, absent ones included, go to {@code reads}: a GraalVM installed where the
     * search looked, or replaced in place, plans the image again.
     *
     * @throws None when none serves
     */
    static Found find(Path javaHome, Map<String, String> env, @Nullable Path bound, Ask ask, Set<String> reads)
            throws IOException {
        List<String> looked = new ArrayList<>();
        Found own = in(javaHome, ask, reads, "the JDK the module builds with, " + javaHome + ",", looked);
        if (own != null) return own;
        List<String> passed = new ArrayList<>();
        String named = env.get("GRAALVM_HOME");
        if (named != null && !named.isBlank()) {
            Found f = in(Path.of(named), ask, reads, "GRAALVM_HOME=" + named, passed);
            if (f != null) return f;
        }
        for (String entry : SearchPath.entries(env.get("PATH"))) {
            Path dir = SearchPath.path(entry);
            if (dir == null) continue;
            for (String name : GraalLauncher.filenames()) read(reads, dir.resolve(name));
            Optional<Path> launcher = GraalLauncher.onPathEntry(dir);
            if (launcher.isEmpty()) continue;
            Found f = serving(launcher.get(), ask, reads, launcher.get() + ", found on PATH,", passed);
            if (f != null) return f;
        }
        if (bound != null) {
            Found f = in(bound, ask, reads, bound.toString(), passed);
            if (f != null) return f;
        }
        looked.addAll(passed);
        if (named == null || named.isBlank()) looked.add("GRAALVM_HOME is not set");
        throw new None("no GraalVM to link with: " + String.join("; ", looked)
                + ". Install one with `jk toolchain install jdk \"" + ask.installable()
                + "\"`, or set GRAALVM_HOME to the home of one");
    }

    /** The launcher in {@code home} when it serves; else null, {@code passed} saying why of {@code origin}. */
    private static @Nullable Found in(Path home, Ask ask, Set<String> reads, String origin, List<String> passed)
            throws IOException {
        for (Path p : GraalLauncher.candidatesIn(home)) read(reads, p);
        Optional<Path> launcher = GraalLauncher.in(home);
        if (launcher.isPresent()) return serving(launcher.get(), ask, reads, origin, passed);
        passed.add(origin + " has no " + GraalLauncher.NAME + " (looked in " + GraalLauncher.searchedDirs() + ")");
        return null;
    }

    private static @Nullable Found serving(
            Path launcher, Ask ask, Set<String> reads, String origin, List<String> passed) throws IOException {
        Path real = launcher.toRealPath();
        read(reads, real);
        Path home = GraalLauncher.homeOf(real).orElse(null);
        if (home != null) read(reads, home.resolve("release"));
        String why;
        if (home == null || !Files.isRegularFile(home.resolve("release"))) {
            // A version manager's shim runs whichever GraalVM its own settings name that day: what one
            // linked would be served for another.
            why = "is not in a GraalVM's home, so which GraalVM it runs cannot be told (a version manager's shim?)";
        } else {
            String name = JdkToolchain.identityOf(home);
            why = ask.refuses(name, Planner.feature(home));
            if (why == null)
                return new Found(launcher, home, name, Hashing.sha256Hex(home.resolve("release")), List.copyOf(passed));
        }
        passed.add(origin + " " + why);
        return null;
    }

    private static void read(Set<String> reads, @Nullable Path p) {
        if (p != null && p.isAbsolute()) reads.add(p.normalize().toString());
    }
}
