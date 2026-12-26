// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.run.JkThreads;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import org.jspecify.annotations.Nullable;

/**
 * The checksum sidecars a Maven repository publishes beside an artifact, strongest first: {@code
 * .sha256}, then {@code .sha1}, then {@code .md5} as the last resort. The two SHA sidecars are read
 * at once, on a thread each, so a caller can start them beside the artifact download and pay one
 * round trip for the three files instead of three in a row; the {@code .md5} is asked for only when
 * both are absent. A sidecar whose body is not a digest of the expected length (an HTML error page
 * under HTTP 200) counts as absent. A body fetch that fails {@linkplain #cancel cancels} the two
 * reads, so a repository that stopped answering is not held to for the request timeout twice over.
 *
 * <p>With a {@code first} URL (Central's mirror's copy of the artifact) each sidecar is asked there
 * first, anonymously, and beside {@code artifact} only when the mirror has none or does not answer:
 * the repository is asked only for what its mirror lacks.
 *
 * <p>Every read runs under the host's permit ({@link DownloadLeg#rateLimited}), so the three files
 * of one artifact count against the host cap like any other request. The limiter is a plain
 * semaphore: a caller must not hold the host's permit while it joins a read.
 */
final class ChecksumSidecars {

    /** A digest algorithm a repository publishes a sidecar for. */
    enum Algorithm {
        SHA256(".sha256", 64, "SHA-256", "sha256"),
        SHA1(".sha1", 40, "SHA-1", "sha1"),
        MD5(".md5", 32, "MD5", "md5");

        final String suffix;
        final int hexLength;
        /** The {@link java.security.MessageDigest} name. */
        final String jca;
        /** The word a diagnostic uses. */
        final String label;

        Algorithm(String suffix, int hexLength, String jca, String label) {
            this.suffix = suffix;
            this.hexLength = hexLength;
            this.jca = jca;
            this.label = label;
        }
    }

    /** One published digest: which algorithm, its lower-case hex, and the URL that answered with it. */
    record Published(Algorithm algorithm, String hex, URI from) {

        /** The form an artifact's memo keeps it in: {@code <algorithm>:<hex>}. */
        String kept() {
            return algorithm.label + ":" + hex;
        }

        /** The digest a memo kept ({@link #kept}) for the file at {@code from}; empty when it is not one. */
        static Optional<Published> ofKept(String kept, URI from) {
            int colon = kept.indexOf(':');
            if (colon < 0) return Optional.empty();
            String label = kept.substring(0, colon);
            for (Algorithm algorithm : Algorithm.values()) {
                if (!algorithm.label.equals(label)) continue;
                return Hashing.checksumFromSidecar(kept.substring(colon + 1), algorithm.hexLength)
                        .map(hex -> new Published(algorithm, hex, from));
            }
            return Optional.empty();
        }
    }

    private final RepoTransport transport;
    private final RepoCredential credential;
    private final URI artifact;
    /** Where each sidecar is asked first (the mirror's copy of {@code artifact}), or null. */
    private final @Nullable URI first;
    /** Null in {@linkplain #startSha1First sha1-first} mode, where it is read only when no {@code .sha1} is. */
    private final @Nullable Future<Optional<Published>> sha256;

    private final Future<Optional<Published>> sha1;

    private ChecksumSidecars(
            RepoTransport transport, RepoCredential credential, URI artifact, @Nullable URI first, boolean sha1First) {
        this.transport = transport;
        this.credential = credential;
        this.artifact = artifact;
        this.first = first;
        this.sha256 = sha1First ? null : JkThreads.platform().submit(() -> read(Algorithm.SHA256));
        this.sha1 = JkThreads.platform().submit(() -> read(Algorithm.SHA1));
    }

    /** Start reading the {@code .sha256} and {@code .sha1} beside {@code artifact}. */
    static ChecksumSidecars start(RepoTransport transport, RepoCredential credential, URI artifact) {
        return new ChecksumSidecars(transport, credential, artifact, null, false);
    }

    /** {@link #startSha1First}, each sidecar asked at {@code first} (the mirror's copy) before beside {@code artifact}. */
    static ChecksumSidecars startSha1First(
            RepoTransport transport, RepoCredential credential, URI artifact, @Nullable URI first) {
        return new ChecksumSidecars(transport, credential, artifact, first, true);
    }

    /** The strongest SHA digest published, or empty when the repository publishes neither. */
    Optional<Published> strongestSha() throws IOException, InterruptedException {
        return firstPublished(shaReads());
    }

    /** The SHA reads in the order their answers count. */
    private List<Read> shaReads() {
        Future<Optional<Published>> strong = sha256;
        return strong == null
                ? List.of(() -> join(sha1), () -> read(Algorithm.SHA256))
                : List.of(() -> join(strong), () -> join(sha1));
    }

    /** One checksum read, or the wait for one already started. */
    @FunctionalInterface
    private interface Read {
        Optional<Published> run() throws IOException, InterruptedException;
    }

    /**
     * The first of {@code reads} that yields a digest. One that fails says nothing of the next: an
     * object store that may not be listed answers 403 for a {@code .sha256} nobody wrote, beside a
     * {@code .sha1} it serves. Only when none yields one is the first failure the answer, since a
     * checksum that could not be read is not one that is not published.
     */
    private Optional<Published> firstPublished(List<Read> reads) throws IOException, InterruptedException {
        IOException unread = null;
        try {
            for (Read read : reads) {
                try {
                    Optional<Published> published = read.run();
                    if (published.isPresent()) return published;
                } catch (IOException e) {
                    if (Thread.currentThread().isInterrupted()) throw e;
                    if (unread == null) unread = e;
                }
            }
        } finally {
            cancel();
        }
        if (unread != null) throw unread;
        return Optional.empty();
    }

    /** Stop the two SHA reads: a leg still parked in its request is interrupted and ends at once. */
    void cancel() {
        if (sha256 != null) sha256.cancel(true);
        sha1.cancel(true);
    }

    /** {@link #strongestSha()}, falling back to the {@code .md5} read now; empty when none is published. */
    Optional<Published> strongest() throws IOException, InterruptedException {
        List<Read> reads = new ArrayList<>(shaReads());
        reads.add(() -> read(Algorithm.MD5));
        return firstPublished(reads);
    }

    private Optional<Published> read(Algorithm algorithm) throws IOException, InterruptedException {
        if (first != null) {
            try {
                Optional<Published> mirrored =
                        read(algorithm, URI.create(first + algorithm.suffix), RepoCredential.ANONYMOUS);
                if (mirrored.isPresent()) return mirrored;
            } catch (IOException e) {
                // A read cancelled with the download ends here; otherwise the mirror not answering
                // says nothing about the checksum, and the repository is asked.
                if (Thread.currentThread().isInterrupted()) throw e;
            }
        }
        return read(algorithm, URI.create(artifact + algorithm.suffix), credential);
    }

    private Optional<Published> read(Algorithm algorithm, URI sidecar, RepoCredential credential)
            throws IOException, InterruptedException {
        Optional<RepoTransport.Answer> answer =
                DownloadLeg.rateLimited(sidecar, () -> transport.fetchAnswer(sidecar, credential));
        if (answer.isEmpty()) return Optional.empty();
        return Hashing.checksumFromSidecar(new String(answer.get().body(), StandardCharsets.UTF_8), algorithm.hexLength)
                .map(hex -> new Published(algorithm, hex, answer.get().from()));
    }

    private static Optional<Published> join(Future<Optional<Published>> read) throws IOException, InterruptedException {
        try {
            return read.get();
        } catch (ExecutionException e) {
            Throwable cause = e.getCause() == null ? e : e.getCause();
            if (cause instanceof IOException io) throw io;
            if (cause instanceof InterruptedException ie) throw ie;
            if (cause instanceof RuntimeException re) throw re;
            if (cause instanceof Error err) throw err;
            throw new IOException(cause);
        }
    }
}
