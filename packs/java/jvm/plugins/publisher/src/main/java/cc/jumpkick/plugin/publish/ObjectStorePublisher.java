// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.publish;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.Project;
import cc.jumpkick.plugin.publish.MavenPublisher.Artifact;
import cc.jumpkick.plugin.publish.MavenPublisher.Result;
import cc.jumpkick.repo.MavenMetadata;
import cc.jumpkick.repo.s3.ObjectStore;
import cc.jumpkick.repo.s3.ObjectStore.Held;
import cc.jumpkick.sigstore.Dsse;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.time.Clock;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A Maven publication to an {@link ObjectStore}, which has no server to keep a repository's rules: the
 * order of the writes and the condition on each keep them instead.
 *
 * <ul>
 *   <li>No file of a version is ever replaced: each is written only where nothing is. A file already
 *       there is this publish's own when it holds the same bytes (a run again, an answer that was
 *       lost), and otherwise ends the publish.
 *   <li>The POM is the last file of a version, since a resolve finds a version by its POM: one cut
 *       short is not there for it. The POM's checksum is the first, so of two publishes with
 *       different POMs one ends before it writes anything else.
 *   <li>{@code maven-metadata.xml} follows, and it and its checksums are replaced only while they are
 *       the copies that were read, else read and merged again: no other publish's version is lost.
 * </ul>
 */
public final class ObjectStorePublisher {

    /** How often a list others are writing too is read and merged again. */
    private static final int ROUNDS = 20;

    private static final String METADATA = "maven-metadata.xml";
    private static final String TEXT = "text/plain";

    private final URI repoBase;
    private final ObjectStore store;
    private final Clock clock;

    private final Map<String, Integer> results = new LinkedHashMap<>();
    private final Set<String> alreadyThere = new LinkedHashSet<>();
    private long bytes;

    /** One publication under {@code repoBase} (an {@code s3:} or {@code gs:} URL); {@code clock} stamps a snapshot's files. */
    public ObjectStorePublisher(URI repoBase, ObjectStore store, Clock clock) {
        this.repoBase = MavenPublisher.normalize(repoBase);
        this.store = store;
        this.clock = clock;
    }

    /** Upload {@code artifacts}, one of them the POM, for {@code project}; each is signed with {@code gpg} unless that is null. */
    public Result publish(Project project, List<Artifact> artifacts, @Nullable GpgSigner gpg)
            throws IOException, InterruptedException {
        for (Artifact a : artifacts) store.admit(a.file());
        Artifact pom = artifacts.stream()
                .filter(a -> a.filenameSuffix().equals(".pom"))
                .findFirst()
                .orElseThrow();
        List<Artifact> others = new ArrayList<>(artifacts);
        others.remove(pom);
        String group = project.group().replace('.', '/') + "/" + project.name() + "/";
        String dir = group + project.version() + "/";
        String list = group + METADATA;
        Merge versions = held -> addVersion(project, held);
        // Read first: a store that cannot be read, or a list that cannot be parsed, ends the publish here.
        versions.into(held(list));
        MavenPublisher.Snapshot snapshot = null;
        String stem = project.name() + "-" + project.version();
        if (project.version().endsWith(MavenPublisher.SNAPSHOT)) {
            int last = SnapshotMetadata.read(held(dir + METADATA), uri(dir + METADATA))
                    .build();
            snapshot = MavenPublisher.Snapshot.of(project, clock, last + 1);
            stem = project.name() + "-" + snapshot.stamped();
        }
        String pomPath = dir + stem + pom.filenameSuffix();
        Checksums.Set pomSums = claim(dir, pomPath, pom);
        for (Artifact a : others) release(dir, dir + stem + a.filenameSuffix(), a, gpg);
        checksums(dir, pomPath, pomSums);
        if (gpg != null) signature(dir, pomPath, pom, gpg);
        body(dir, pomPath, pom, pomSums);
        if (snapshot != null) {
            MavenPublisher.Snapshot built = snapshot;
            settle(dir + METADATA, held -> built.into(project, artifacts, held, uri(dir)));
        }
        settle(list, versions);
        return new Result(results, bytes, alreadyThere);
    }

    /**
     * The first write of a version, its POM's checksum: whoever has it publishes this version, and
     * only with this POM. Sent there twice more, it shows that the store keeps its conditions.
     */
    private Checksums.Set claim(String dir, String pomPath, Artifact pom) throws IOException, InterruptedException {
        Checksums.Set sums = Checksums.of(pom.file());
        Optional<String> there = store.sha256(uri(pomPath));
        if (there.isPresent() && !there.get().equals(sums.sha256())) throw otherBytes(dir, pomPath);
        // Read before it is written: the store is not known to keep conditions yet.
        Optional<String> claimed = heldChecksum(pomPath + ".sha1", sums.sha1().length());
        if (claimed.isPresent() && !claimed.get().equals(sums.sha1())) throw otherBytes(dir, pomPath + ".sha1");
        if (claimed.isEmpty()) checksum(dir, pomPath + ".sha1", sums.sha1());
        Held held = store.read(uri(pomPath + ".sha1"))
                .orElseThrow(() -> new IOException(
                        uri(pomPath + ".sha1") + " was deleted while it was being published; run the publish again"));
        store.checkConditions(uri(pomPath + ".sha1"), held, TEXT);
        return sums;
    }

    /** A file of the version other than its POM: the body, so that its checksums speak of what is there, then those, then its signature. */
    private void release(String dir, String path, Artifact a, @Nullable GpgSigner gpg)
            throws IOException, InterruptedException {
        Checksums.Set sums = Checksums.of(a.file());
        // Its checksum says it is there without a large file being sent to find out.
        Optional<String> held = heldChecksum(path + ".sha256", 64);
        if (held.isPresent() && held.get().equals(sums.sha256())) {
            alreadyThere.add(path);
        } else {
            sums = body(dir, path, a, sums);
        }
        checksums(dir, path, sums);
        if (gpg != null) signature(dir, path, a, gpg);
    }

    /** {@code a} at {@code path}, whose digests are {@code sums}; the digests of what is there now. */
    private Checksums.Set body(String dir, String path, Artifact a, Checksums.Set sums)
            throws IOException, InterruptedException {
        if (store.create(uri(path), a.file(), MavenPublisher.contentType(a.filenameSuffix()))) {
            stored(path, Files.size(a.file()));
            return sums;
        }
        alreadyThere.add(path);
        if (!a.envelope()) {
            Optional<String> there = store.sha256(uri(path));
            if (there.isEmpty() || !there.get().equals(sums.sha256())) throw otherBytes(dir, path);
            return sums;
        }
        // An envelope's signature differs from one signing to the next: over the same payload the held one stands.
        byte[] held = held(path).orElseThrow(() -> otherBytes(dir, path));
        if (!Dsse.samePayload(held, Files.readAllBytes(a.file()))) throw otherBytes(dir, path);
        Files.write(a.file(), held);
        return Checksums.of(held);
    }

    /** The signature of {@code a}; one already there stands, since a fresh one differs in its timestamp. */
    private void signature(String dir, String path, Artifact a, GpgSigner gpg)
            throws IOException, InterruptedException {
        String at = path + ".asc";
        byte[] made = gpg.signArmored(a.file());
        if (store.create(uri(at), made, MavenPublisher.contentType(".asc"))) {
            stored(at, made.length);
        } else {
            made = held(at).orElseThrow(() -> otherBytes(dir, at));
        }
        checksums(dir, at, Checksums.of(made));
    }

    private void checksums(String dir, String path, Checksums.Set sums) throws IOException, InterruptedException {
        for (String[] s : MavenPublisher.sidecars(sums)) checksum(dir, path + s[0], s[1]);
    }

    private void checksum(String dir, String path, String hex) throws IOException, InterruptedException {
        if (results.containsKey(path)) return;
        if (store.create(uri(path), hex.getBytes(StandardCharsets.US_ASCII), TEXT)) {
            stored(path, hex.length());
        } else if (!heldChecksum(path, hex.length()).equals(Optional.of(hex))) {
            throw otherBytes(dir, path);
        }
    }

    private Optional<String> heldChecksum(String path, int length) throws IOException, InterruptedException {
        return held(path).flatMap(b -> Hashing.checksumFromSidecar(new String(b, StandardCharsets.US_ASCII), length));
    }

    private IOException otherBytes(String dir, String path) {
        return new IOException(uri(path) + " is already published with other bytes, and was left as it is;"
                + " raise the version in jk.toml (or, if that version was never finished, delete " + uri(dir)
                + " and publish again)");
    }

    /** What a document of the repository becomes with this publish in it; the held bytes themselves when it is. */
    @FunctionalInterface
    private interface Merge {
        byte[] into(Optional<byte[]> held) throws IOException;
    }

    private byte[] addVersion(Project project, Optional<byte[]> held) throws IOException {
        try {
            if (held.isPresent()
                    && MavenMetadata.parse(held.get(), project.group(), project.name())
                            .versions()
                            .contains(project.version())) {
                return held.get();
            }
            return MavenPublisher.mergeVersions(project, held);
        } catch (IllegalArgumentException e) {
            throw new IOException(
                    "could not read " + uri(project.group().replace('.', '/') + "/" + project.name() + "/") + METADATA
                            + ": " + e.getMessage() + "\n  left it unchanged",
                    e);
        }
    }

    /**
     * {@code merge} in the document at {@code path}, and its checksums of the document that is there:
     * each replaced only while it is the copy that was read. Whoever writes last reads the document
     * once more after its checksums, so they agree when all are done.
     */
    private void settle(String path, Merge merge) throws IOException, InterruptedException {
        for (int round = 0; round < ROUNDS; round++) {
            if (round > 0) Thread.sleep(50L * round);
            Optional<Held> held = store.read(uri(path));
            byte[] body = merge.into(held.map(Held::bytes));
            if (held.isEmpty() || !Arrays.equals(body, held.get().bytes())) {
                if (!store.replace(uri(path), body, "application/xml", held.orElse(null))) continue;
                stored(path, body.length);
            }
            if (settled(path, Checksums.of(body))
                    && held(path).filter(b -> Arrays.equals(b, body)).isPresent()) return;
        }
        throw new IOException(uri(path) + " kept changing while this version was added to it: other publishes are"
                + " writing it; run the publish again");
    }

    private boolean settled(String path, Checksums.Set sums) throws IOException, InterruptedException {
        for (String[] s : MavenPublisher.sidecars(sums)) {
            Optional<Held> held = store.read(uri(path + s[0]));
            byte[] hex = s[1].getBytes(StandardCharsets.US_ASCII);
            if (held.filter(h -> Arrays.equals(h.bytes(), hex)).isPresent()) continue;
            if (!store.replace(uri(path + s[0]), hex, TEXT, held.orElse(null))) return false;
            stored(path + s[0], hex.length);
        }
        return true;
    }

    private Optional<byte[]> held(String path) throws IOException, InterruptedException {
        return store.read(uri(path)).map(Held::bytes);
    }

    private void stored(String path, long size) {
        results.put(path, 200);
        bytes += size;
    }

    private URI uri(String path) {
        return repoBase.resolve(path);
    }
}
