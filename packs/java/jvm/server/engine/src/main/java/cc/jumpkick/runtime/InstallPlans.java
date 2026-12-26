// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HeldOpen;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.publish.PublishablePom;
import cc.jumpkick.repo.M2CompatWriter;
import cc.jumpkick.repo.M2InstallMemo;
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.resolver.LockGraph;
import cc.jumpkick.wire.runtime.ModuleOutcome;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.Deque;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What {@code jk install} and {@code jk publish} to a Maven repository on this machine do with a
 * built module: the repository's slot policy, and the jar and POM put into their slot.
 */
public final class InstallPlans {

    private InstallPlans() {}

    /** An install the policy refuses; the message says what to do. */
    private static final class Refusal extends IOException {
        Refusal(String message) {
            super(message);
        }
    }

    /** True for a Maven snapshot version, the one kind a repository slot may be replaced in. */
    static boolean isSnapshot(String version) {
        return version.endsWith("-SNAPSHOT");
    }

    /**
     * Installs {@code jar}, its POM and {@code attachments} (the {@code -sources} and {@code
     * -javadoc} jars, named as they go into the slot) into the Maven repository at {@code m2Root},
     * under jk's slot policy ({@link #checkSlot}): a slot another tool wrote, or a release with
     * other bytes, is refused. Public for the pack host, whose install action holds these files as
     * action outputs rather than under jk's {@link BuildLayout}.
     */
    public static ModuleOutcome.Installed installToM2(
            Coordinate coord, Path jar, byte[] pomBytes, List<Path> attachments, Path m2Root) throws IOException {
        String jarRelPath = MavenLayout.artifactPath(coord);
        String pomRelPath = MavenLayout.pomPath(coord);
        InstallDestination destination = InstallDestination.M2;
        Path m2Jar = m2Root.resolve(jarRelPath);
        Path m2Pom = m2Root.resolve(pomRelPath);
        String jarSha = Hashing.sha256Hex(jar);
        String pomSha = Hashing.sha256Hex(pomBytes);
        ModuleOutcome.Installed.Change change = checkSlot(coord, m2Root, jarSha, pomSha);
        for (Path source : attachments) {
            Path dest = m2Jar.resolveSibling(source.getFileName());
            if (!Files.exists(dest) || Files.mismatch(dest, source) == -1) continue;
            Path slot = Objects.requireNonNull(m2Jar.getParent());
            if (!M2InstallMemo.installedByJk(dest)) throw new Refusal(foreignSlot(coord, slot));
            if (!isSnapshot(coord.version())) throw new Refusal(releaseSlot(coord, slot));
        }
        if (change != ModuleOutcome.Installed.Change.UNCHANGED) {
            // Maven marks what its own install wrote with an empty repository id; any other id makes
            // a build without that repository refuse the file as one it cannot re-verify. That mark
            // and each file's sidecars go before the file: an install that ends between two files
            // leaves a slot jk still knows as its own (checkSlot), not one it refuses for good.
            Path slot = Files.createDirectories(Objects.requireNonNull(m2Jar.getParent()));
            M2CompatWriter.writeRemoteRepositories(slot, "", m2Jar.getFileName().toString());
            M2CompatWriter.writeRemoteRepositories(slot, "", m2Pom.getFileName().toString());
            M2CompatWriter.writeMavenSidecars(m2Jar, Hashing.fileHex("SHA-1", jar), Hashing.fileHex("MD5", jar));
            HeldOpen.replace(m2Jar, () -> M2CompatWriter.copyToM2AndHash(jar, m2Jar, m2Root));
            M2CompatWriter.writeMavenSidecars(m2Pom, hex("SHA-1", pomBytes), hex("MD5", pomBytes));
            HeldOpen.replace(m2Pom, () -> M2CompatWriter.writeBytesToM2(pomBytes, m2Pom, m2Root));
        }
        for (Path source : attachments) {
            Path dest = m2Jar.resolveSibling(source.getFileName());
            if (Files.exists(dest) && Files.mismatch(dest, source) == -1 && M2InstallMemo.installedByJk(dest)) {
                continue;
            }
            M2CompatWriter.MavenHashes hashes =
                    HeldOpen.replace(dest, () -> M2CompatWriter.copyToM2AndHash(source, dest, m2Root));
            M2CompatWriter.writeMavenSidecars(dest, hashes.sha1(), hashes.md5());
            M2CompatWriter.writeRemoteRepositories(
                    Objects.requireNonNull(dest.getParent()),
                    "",
                    dest.getFileName().toString());
        }
        recordOwnership(m2Root, coord, jarSha, pomSha);
        return new ModuleOutcome.Installed(coord.toGav(), jarSha, pomSha, destination, change);
    }

    /**
     * The install policy for a Maven-local slot, given the bytes about to be written. A slot with
     * other bytes than ours is refused unless the version is a snapshot and jk wrote what the slot
     * holds; a slot jk did not write is never replaced. A file is jk's when jk's own memo names its
     * bytes, or (the store that keeps the memo was wiped, another jk home did the install, or the
     * last install ended before its memo) when it speaks for itself: it still bears the sidecar and
     * {@code _remote.repositories} line jk install writes ({@link M2InstallMemo#installedByJk}).
     *
     * @return {@code NEW} to write, {@code UNCHANGED} when both files already hold these bytes,
     *     {@code REPLACED} to overwrite a snapshot slot jk owns
     */
    private static ModuleOutcome.Installed.Change checkSlot(Coordinate coord, Path m2Root, String jarSha, String pomSha)
            throws IOException {
        Path m2Jar = m2Root.resolve(MavenLayout.artifactPath(coord));
        Path m2Pom = m2Root.resolve(MavenLayout.pomPath(coord));
        String jarOnDisk = Files.isRegularFile(m2Jar) ? Hashing.sha256Hex(m2Jar) : null;
        String pomOnDisk = Files.isRegularFile(m2Pom) ? Hashing.sha256Hex(m2Pom) : null;
        boolean differs = (jarOnDisk != null && !jarOnDisk.equalsIgnoreCase(jarSha))
                || (pomOnDisk != null && !pomOnDisk.equalsIgnoreCase(pomSha));
        if (differs) {
            M2InstallMemo memo = M2InstallMemo.read(M2InstallMemo.file(JkStores.store(), m2Root, coord))
                    .orElse(null);
            boolean owned = (memo != null && memo.owns(jarOnDisk, null)
                            || jarOnDisk == null
                            || M2InstallMemo.installedByJk(m2Jar))
                    && (memo != null && memo.owns(null, pomOnDisk)
                            || pomOnDisk == null
                            || M2InstallMemo.installedByJk(m2Pom));
            Path dir = Objects.requireNonNull(m2Jar.getParent());
            if (!owned) throw new Refusal(foreignSlot(coord, dir));
            if (!isSnapshot(coord.version())) throw new Refusal(releaseSlot(coord, dir));
            return ModuleOutcome.Installed.Change.REPLACED;
        }
        return jarOnDisk != null && pomOnDisk != null
                ? ModuleOutcome.Installed.Change.UNCHANGED
                : ModuleOutcome.Installed.Change.NEW;
    }

    private static String hex(String algorithm, byte[] bytes) {
        return Hashing.hex(Hashing.newDigest(algorithm).digest(bytes));
    }

    /** Remember that jk wrote {@code coord}'s files in {@code m2Root} with these bytes. */
    private static void recordOwnership(Path m2Root, Coordinate coord, String jarSha, String pomSha)
            throws IOException {
        new M2InstallMemo(coord.toGav(), jarSha, pomSha).write(M2InstallMemo.file(JkStores.store(), m2Root, coord));
    }

    private static String releaseSlot(Coordinate coord, Path dir) {
        return coord.toGav() + " is already installed in " + dir + " with other contents;"
                + " raise the version in jk.toml, or use jk install while you iterate";
    }

    private static String foreignSlot(Coordinate coord, Path dir) {
        return coord.toGav() + " is already in " + dir + ", but JumpKick did not install it;"
                + " delete that directory to let jk install replace it";
    }

    /**
     * The POM a module installs with, its lock in hand: the lock's pins and runtime closure, with
     * {@code siblings} ({@code group:artifact}) as the workspace's.
     */
    public static byte[] renderedPomBytes(JkBuild project, @Nullable Lockfile lock, Set<String> siblings) {
        return PublishablePom.render(project, null, siblings, lockPins(lock), lockClosure(project, lock))
                .xml()
                .getBytes(StandardCharsets.UTF_8);
    }

    /**
     * The runtime closure the lock resolved for {@code forPom}: every artifact reachable from its
     * MAIN / RUNTIME / EXPORT declarations along the lock's dependency edges, at the locked
     * version. The installed POM manages these versions so a classpath rebuilt from it — a worker
     * launch — is the closure the module was compiled and tested against, not whatever each
     * transitive POM asks for. Empty when the module is unlocked or declares nothing the lock
     * carries.
     */
    static List<Coordinate> lockClosure(JkBuild forPom, @Nullable Lockfile lock) {
        if (lock == null) return List.of();
        LockGraph graph = LockGraph.forLock(lock);
        Map<String, Coordinate> out = new LinkedHashMap<>();
        Deque<Lockfile.Artifact> queue = new ArrayDeque<>();
        for (Scope scope : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)) {
            for (Dependency d : forPom.dependencies().of(scope)) {
                if (d.isWorkspace()) continue;
                Lockfile.Artifact root = graph.artifact(d.packageKey());
                if (root == null) root = graph.artifact(d.module());
                if (root != null && !out.containsKey(root.name())) {
                    out.put(root.name(), root.coordinate());
                    queue.add(root);
                }
            }
        }
        while (!queue.isEmpty()) {
            Lockfile.Artifact current = queue.poll();
            for (String child : graph.forward(current.name())) {
                Lockfile.Artifact next = graph.artifact(child);
                if (next == null || out.containsKey(next.name())) continue;
                out.put(next.name(), next.coordinate());
                queue.add(next);
            }
        }
        return List.copyOf(out.values());
    }

    static Map<String, String> lockPins(@Nullable Lockfile lock) {
        if (lock == null) return Map.of();
        Map<String, String> out = new LinkedHashMap<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (a.name() != null
                    && !a.name().isBlank()
                    && a.version() != null
                    && !a.version().isBlank()) {
                out.put(a.name(), a.version());
            }
        }
        return out;
    }
}
