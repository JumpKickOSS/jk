// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import java.io.IOException;
import java.nio.file.DirectoryNotEmptyException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.Objects;
import java.util.Optional;

/**
 * Stable {@code <vendor>-<major>} handle under {@link JkDirs#jdks()} (symlink; Windows junction) that
 * tracks the current patch install so IDE {@code homePath}s survive point-release upgrades.
 * {@link #javaHome} does not resolve the link.
 *
 * <p>The pointer and the install it aims at are two different things on disk, and this type never
 * confuses them: it will create, re-aim and retire the <em>pointer</em>, and it will not delete an
 * install to do so. Removing a JDK belongs to an explicit {@code jk jdk} verb. Where an install is
 * sitting on the pointer name it is moved aside, never removed — see {@link #ensureMovingAside}.
 */
public final class StableJdkPointer {

    private final Path jdksRoot;

    public StableJdkPointer(Path jdksRoot) {
        this.jdksRoot = Objects.requireNonNull(jdksRoot, "jdksRoot");
    }

    /** Pointer rooted at jk's default managed JDK directory. */
    public static StableJdkPointer atDefaultRoot() {
        return new StableJdkPointer(JkDirs.jdks());
    }

    /**
     * {@code <jdksRoot>/<pointerName>} — the pointer path (link or, degenerate, the install itself).
     */
    public Path pointerDir(String pointerName) {
        return jdksRoot.resolve(pointerName);
    }

    /**
     * Stable {@code JAVA_HOME} for the pointer, resolving the macOS {@code Contents/Home} bundle
     * layout but <em>not</em> the link itself, so the returned path stays {@code
     * <jdksRoot>/<pointerName>[/Contents/Home]}.
     */
    public Path javaHome(String pointerName) {
        return IntellijJdkDir.javaHome(pointerDir(pointerName));
    }

    /**
     * Ensure {@code <jdksRoot>/<pointerName>} resolves to {@code installDir}. Idempotent: a no-op
     * when the link already resolves there, or when the pointer name already <em>is</em> the install
     * dir (a vendor whose version is its bare major, e.g. {@code graalvm-25}). A no-op when {@code
     * installDir} doesn't exist.
     *
     * <p>When some OTHER install holds the name — the bare-major case again, one release later —
     * this refuses and leaves it there: the install may be the home of a running build, test JVM or
     * IDE, and renaming it under them belongs to an explicit verb ({@link #ensureMovingAside}).
     */
    public void ensure(String pointerName, Path installDir) throws IOException {
        ensure(pointerName, installDir, false);
    }

    /**
     * {@link #ensure}, except that an install jk owns holding the name is moved aside to a name of
     * its own so the pointer can aim at {@code installDir}. For {@code jk jdk install} and {@code jk
     * jdk update}, where the user asked for the change; anything jk did not install still refuses.
     */
    public void ensureMovingAside(String pointerName, Path installDir) throws IOException {
        ensure(pointerName, installDir, true);
    }

    private void ensure(String pointerName, Path installDir, boolean moveAside) throws IOException {
        Objects.requireNonNull(pointerName, "pointerName");
        Objects.requireNonNull(installDir, "installDir");
        if (!Files.exists(installDir)) return;

        Path pointer = jdksRoot.resolve(pointerName);
        Path canonicalInstall = installDir.toRealPath();

        if (Files.exists(pointer, LinkOption.NOFOLLOW_LINKS)) {
            try {
                // toRealPath resolves a symlink OR a Windows junction; if it
                // already lands on the install (or IS the install dir), done.
                if (pointer.toRealPath().equals(canonicalInstall)) return;
            } catch (IOException dangling) {
                // fall through and recreate
            }
            freeTheName(pointer, moveAside);
        }

        Files.createDirectories(jdksRoot);
        DirLinks.replace(pointer, installDir);
    }

    /**
     * The pointer name for an install identifier — {@code temurin-25.0.4} → {@code temurin-25}, and
     * empty when the identifier carries no vendor or no major.
     *
     * <p>Owned here because the pointer name is this type's rule. It was being re-derived at the
     * call site, which is one rename away from an update repointing a name nothing else uses.
     */
    public static Optional<String> pointerNameFor(String identifier) {
        JdkSelector.FlexibleQuery q = JdkSelector.parseFlexible(identifier);
        if (q.majorOpt().isEmpty() || q.hints().isEmpty()) return Optional.empty();
        return Optional.of(q.hints().get(0) + "-" + q.majorOpt().get());
    }

    /**
     * Free the pointer name for a re-aim: drop a link or an empty directory, and, when {@code
     * moveAside}, move an install that is sitting on the name out to a name of its own.
     *
     * <p>An install can hold the stable name because a feed reports some releases with no point
     * version at all — {@code jdk_version} is {@code "25"} for Oracle GraalVM 25, and {@code "27"}
     * for six other JDKs — so {@code <vendor>-<version>} and {@code <vendor>-<major>} come out the
     * same string and the first install of a major lands on its own pointer. Nothing was wrong
     * until the second one arrived: the pointer could then never be re-aimed, and because
     * {@code JdkInstaller} treats a pointer as a convenience it failed silently, leaving the stable
     * name — the one an IDE is configured with — on the older install.
     */
    private void freeTheName(Path pointer, boolean moveAside) throws IOException {
        try {
            Files.delete(pointer);
        } catch (NoSuchFileException alreadyGone) {
            // nothing to free
        } catch (DirectoryNotEmptyException install) {
            if (!JdkOwnership.isJkOwned(pointer)) throw populatedInstall(pointer);
            if (!moveAside) {
                throw new IOException("left " + pointer.getFileName() + " where it is: an install holds the name;"
                        + " jk jdk update moves it aside");
            }
            displace(pointer);
        }
    }

    /**
     * Move the install sitting on the pointer name out to a free name of its own.
     *
     * <p>Only a tree jk installed is moved, and it is moved, never deleted — an install costs
     * minutes to re-download, and an alien one in a shared root is refused exactly as before.
     *
     * <p>The new name is the old one with a counter: {@code graalvm-25} becomes {@code
     * graalvm-25-1}. Deliberately NOT a version. This release calls itself {@code 25} in the feed
     * and {@code JAVA_VERSION="25"} in its own {@code release} file, so writing {@code 25.0.0} on
     * disk would state a version nothing else claims — {@code GRAALVM_VERSION} says {@code 25.0.0},
     * the runtime build says {@code 25+37}, and a reader would have to guess which is real. A
     * counter claims nothing except the order the trees arrived in. It also stays legible to the
     * rest of jk: {@link JdkSelector#parseFlexible} reads {@code graalvm-25-1} as graalvm major 25,
     * so the displaced install is still found by spec and still maps back to this pointer through
     * {@link #pointerNameFor}.
     */
    private void displace(Path install) throws IOException {
        Path aside = freeNameBeside(install);
        String oldId = install.getFileName().toString();
        Files.move(install, aside);
        try {
            JdkInventory.of(jdksRoot).rename(oldId, aside.getFileName().toString(), IntellijJdkDir.javaHome(aside));
        } catch (IOException bookkeeping) {
            // The tree moved and the row did not. `jk jdk repair` reconciles the two, and the
            // install itself is intact either way — this must not undo a move that succeeded.
            Log.warn(
                    "moved " + oldId + " to " + aside.getFileName() + " but could not rename its inventory row",
                    bookkeeping);
        }
    }

    /** {@code <name>-1}, {@code <name>-2}, … — the first that nothing is using. */
    private static Path freeNameBeside(Path install) throws IOException {
        Path parent = install.getParent();
        if (parent == null) throw new IOException("cannot move " + install + ": it has no parent directory");
        String base = install.getFileName().toString();
        for (int n = 1; n <= MAX_DISPLACED; n++) {
            Path candidate = parent.resolve(base + "-" + n);
            if (!Files.exists(candidate, LinkOption.NOFOLLOW_LINKS)) return candidate;
        }
        throw new IOException("cannot free the stable pointer name " + base + ": " + MAX_DISPLACED
                + " displaced installs already sit beside it");
    }

    /**
     * A ceiling on the counter so a loop cannot run away. Reaching it means dozens of installs of
     * one major are stacked up in the root, which is a housekeeping problem to report, not to
     * silently work around.
     */
    private static final int MAX_DISPLACED = 64;

    private static IOException populatedInstall(Path pointer) {
        return new IOException("refusing to replace " + pointer + ": it is a JDK JumpKick did not install;"
                + " remove it with jk jdk uninstall");
    }
}
