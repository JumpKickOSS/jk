// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.StaleScratch;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.HostRateLimiter;
import cc.jumpkick.http.SafeUri;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.task.TransferBoard;
import java.io.FilterInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.DigestOutputStream;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.BooleanSupplier;
import org.jspecify.annotations.Nullable;

/**
 * The network leg of a {@link MavenRepo} fetch: one URL streamed to a temp file in the
 * repository's store tree under the host's permit, hashed as it lands and checked against the
 * checksum the repository publishes beside it. The bytes travel through the JDK's 16 KiB copy
 * buffer, so a download in flight costs its connection and that buffer, never its payload.
 */
final class DownloadLeg {

    /** A verified download: the temp file it landed in, its SHA-256 and its size. */
    record Downloaded(Path path, String sha256, long size, ChecksumSidecars.@Nullable Published kept) {}

    private final String name;
    private final URI baseUrl;
    private final RepoTransport transport;
    /** Replaced once, by {@link MavenRepo}, when a credential helper's value is refused and it runs again. */
    private volatile RepoCredential credential;
    /** The repository's tree under {@code <store>/repos/}, where the download temps land. */
    private final Path shard;

    private final boolean allowUnverified;

    /** The manifest that refuses {@code allow-unverified}, for the message; null when none is to be named. */
    private volatile @Nullable String unverifiedWithheldIn;

    /**
     * Artifacts this run whose bytes the repository's published checksum confirmed — downloads and
     * Maven-local adoptions alike.
     */
    private final AtomicInteger verifiedUpstream = new AtomicInteger();

    /** Artifact downloads this run pinned without a published checksum because the repository allows it. */
    private final AtomicInteger unverifiedAllowed = new AtomicInteger();

    /**
     * Central files this run whose checksum came from the mirror, because Central was refusing this
     * host: the mirror vouched for its own bytes. Said once, as a count, in {@link #checksumNotes()}.
     */
    private final AtomicInteger mirrorVouched = new AtomicInteger();

    /**
     * One sentence per artifact whose checksum deserved a line this run: verified against an {@code
     * .md5} sidecar alone, or a store copy the repository disowned.
     */
    private final Set<String> checksumNotes = ConcurrentHashMap.newKeySet();

    /**
     * Bodies this repository served, and those it said it has not got: while it has missed more
     * than it served, the sidecars of its next body are read after the body arrives rather than
     * beside it, so a repository asked ahead of the one that has a file (a POM's snapshot repository
     * declared before Central: spock-example's) costs one request per file, not three, and its
     * permits are not spent on checksums of files it has not got.
     */
    private final AtomicInteger bodiesServed = new AtomicInteger();

    private final AtomicInteger bodiesMissed = new AtomicInteger();

    /** What a download's temp in {@link #shard} is called; no artifact's directory starts with it. */
    static final String TEMP_PREFIX = ".put-";

    /** Whether this leg has swept {@link #shard} of the temps a killed process left. */
    private final AtomicBoolean swept = new AtomicBoolean();

    DownloadLeg(
            String name,
            URI baseUrl,
            RepoTransport transport,
            RepoCredential credential,
            Path shard,
            boolean allowUnverified) {
        this.name = Objects.requireNonNull(name, "name");
        this.baseUrl = Objects.requireNonNull(baseUrl, "baseUrl");
        this.transport = Objects.requireNonNull(transport, "transport");
        this.credential = Objects.requireNonNull(credential, "credential");
        this.shard = Objects.requireNonNull(shard, "shard");
        this.allowUnverified = allowUnverified;
    }

    /** Authenticate every later request with {@code fresh}. */
    void credential(RepoCredential fresh) {
        this.credential = Objects.requireNonNull(fresh, "fresh");
    }

    /**
     * The credential a request for {@code uri} carries: this repository's on its own origin, none on
     * another server (Central's mirror), which never sees a credential that was not issued for it.
     * A URL naming no server (an object store's, a {@code file:} tree's) keeps this repository's.
     */
    RepoCredential credentialFor(URI uri) {
        boolean elsewhere =
                uri.getHost() != null && baseUrl.getHost() != null && !RepositorySpec.sameOrigin(baseUrl, uri);
        return elsewhere ? RepoCredential.ANONYMOUS : credential;
    }

    /**
     * Where the checksum that vouches for a download is read, and how. {@code artifact} is the file's
     * URL at its repository — Central's own for a file the mirror carries. {@code sha1First} asks for
     * the {@code .sha1} alone ({@link ChecksumSidecars#startSha1First}). {@code mirror} is set for a
     * Central file: by default its checksum is asked of the mirror first and of Central only when
     * the mirror lacks it ({@link CentralMirror#vouches()}). Under {@link CentralMirror#BYTES_ONLY}
     * Central vouches, and a checksum the mirror answers with is the mirror vouching for itself
     * because Central is refusing this host, counted for the run's note by the URL that answered:
     * the transport decides as the read goes out (to the mirror while the window is open, or once
     * the read itself is refused, and back to Central for a checksum the mirror lacks).
     */
    record Vouch(URI artifact, boolean sha1First, @Nullable CentralMirror mirror) {
        /** The repository's own sidecars beside {@code artifact}, strongest first. */
        static Vouch beside(URI artifact) {
            return new Vouch(artifact, false, null);
        }

        /**
         * This check with Central vouching, for bytes Central itself served (the mirror lacked or
         * mangled its copy): the mirror's checksum is not asked first for them.
         */
        Vouch centralOnly() {
            return mirror == null || !mirror.vouches() ? this : new Vouch(artifact, sha1First, mirror.centralVouches());
        }

        /**
         * Whether {@code published} is the mirror's word standing in for Central's: only under {@link
         * CentralMirror#BYTES_ONLY}, where Central alone vouches until it refuses this host. By
         * default the mirror's checksum is asked first and is the check, as Central's would be.
         */
        boolean mirrorVouched(ChecksumSidecars.Published published) {
            return mirror != null && !mirror.vouches() && mirror.carries(published.from());
        }

        /** The mirror's copy whose sidecars are asked before those beside {@code artifact}, or null. */
        private @Nullable URI first() {
            return mirror != null && mirror.vouches() && mirror.matches(artifact)
                    ? mirror.routeForDownload(artifact)
                    : null;
        }

        /** The files whose sidecars {@link #start} asks for. */
        List<URI> asked() {
            URI first = first();
            return first == null ? List.of(artifact) : List.of(artifact, first);
        }

        /**
         * The sidecar reads: beside {@code artifact}, and for a Central file whose mirror vouches
         * ({@link CentralMirror#vouches()}) at the mirror's copy first.
         */
        ChecksumSidecars start(RepoTransport transport, RepoCredential credential) {
            URI first = first();
            return sha1First
                    ? ChecksumSidecars.startSha1First(transport, credential, artifact, first)
                    : ChecksumSidecars.start(transport, credential, artifact);
        }
    }

    /**
     * The body landed in its temp file, and the sidecar reads started beside it when the leg asked
     * for them. Its {@code transfer} is still open: the board counts the file only once its bytes
     * are verified, so a body the pin or the published checksum rejects — a mirror copy Central
     * disowns, downloaded again from Central — is not a file the run landed. Its row has already
     * left the board: the checksum read may wait on the host's permits, and a row parked at 100%
     * would hide transfers still moving.
     */
    private record Streamed(Downloaded stored, @Nullable ChecksumSidecars sidecars, TransferBoard.Transfer transfer) {}

    /**
     * Download {@code uri} under its host's permit. {@code abort} is checked before the permit is
     * asked for and again once it is granted — a task that queued behind slow downloads must not
     * start a fetch for a lock that failed while it waited — and never mid-transfer, so a leg in
     * progress always completes cleanly.
     *
     * <p>The permit covers the body alone. The sidecar reads each take a permit of their own, so
     * the leg joins them only once its own permit is released: a leg that held the host's permit
     * while it waited for reads that need one would stall the host for good once every permit was
     * held by such a leg.
     *
     * <p>{@code vouch} names where the published checksum is read; null reads none, for a file
     * nothing publishes one for (metadata) and for one the lock already pins, since the pin is then
     * the authority and a sidecar could only repeat it.
     */
    Downloaded run(
            Coordinate coord,
            URI uri,
            String relativePath,
            @Nullable Vouch vouch,
            MavenRepo.Leg leg,
            @Nullable String expectedSha256,
            BooleanSupplier abort)
            throws IOException, InterruptedException {
        checkAbort(abort, coord);
        Files.createDirectories(shard);
        // A host killed mid-download ran no clean-up: its temps go before this repository's first.
        if (swept.compareAndSet(false, true)) StaleScratch.sweep(shard, TEMP_PREFIX);
        Path tmp = Files.createTempFile(shard, TEMP_PREFIX, ".tmp");
        Streamed streamed = null;
        ChecksumSidecars.@Nullable Published kept = null;
        try {
            for (int attempt = 1; ; attempt++) {
                try {
                    streamed = rateLimited(uri, () -> {
                        checkAbort(abort, coord);
                        return stream(coord, relativePath, uri, tmp, vouch);
                    });
                    break;
                } catch (BodyCutShort cut) {
                    if (attempt >= BODY_ATTEMPTS) throw cut;
                    Log.debug("download of " + uri + " cut short; asking again", cut);
                }
            }
            verifyPin(coord, relativePath, streamed, expectedSha256);
            if (streamed.sidecars() != null && vouch != null) {
                try {
                    kept = verifyUpstreamChecksum(
                            coord, streamed.sidecars(), relativePath, streamed.stored(), leg, vouch);
                } catch (MavenRepo.ChecksumMismatchException disowned) {
                    throw disowned;
                } catch (IOException unread) {
                    throw new VouchUnread(unread);
                }
            }
            streamed.transfer().finished();
        } catch (IOException | InterruptedException | RuntimeException e) {
            // Whatever failed the leg, its temp is a whole artifact nothing will read.
            try {
                Files.deleteIfExists(tmp);
            } catch (IOException deleting) {
                e.addSuppressed(deleting);
            }
            throw e;
        } finally {
            // Rejected bytes leave as they came: streamed, never counted as landed.
            if (streamed != null) streamed.transfer().close();
        }
        Downloaded stored = streamed.stored();
        return new Downloaded(stored.path(), stored.sha256(), stored.size(), kept);
    }

    /**
     * Per-host concurrency cap around one request; {@code file://} is not capped. The limiter is a
     * plain semaphore: work that holds a permit must not wait for other work that needs one.
     */
    static <T> T rateLimited(URI uri, HostRateLimiter.ThrowingSupplier<T, IOException> work)
            throws IOException, InterruptedException {
        String host = uri.getHost();
        boolean limitHost = host != null && !host.isBlank() && !"file".equalsIgnoreCase(uri.getScheme());
        return limitHost ? HostRateLimiter.shared().run(host, work) : work.get();
    }

    static void checkAbort(BooleanSupplier abort, Coordinate coord) throws MavenRepo.FetchAbortedException {
        if (abort.getAsBoolean()) {
            throw new MavenRepo.FetchAbortedException(
                    "fetch aborted before starting " + coord + " (lock already failed)");
        }
    }

    /**
     * Stream the body to {@code tmp}, hashing as it lands and reporting it to the run's {@link
     * TransferBoard}, so every download shows whichever step asked for it; the sidecars {@code
     * vouch} names are started beside it.
     */
    private Streamed stream(Coordinate coord, String relativePath, URI uri, Path tmp, @Nullable Vouch vouch)
            throws IOException, InterruptedException {
        // The sidecars travel beside the body, so the check costs no round trip of its own, unless
        // this repository mostly answers that it has not got the file (bodiesMissed).
        boolean beside = bodiesMissed.get() <= bodiesServed.get();
        ChecksumSidecars sidecars =
                vouch != null && beside ? vouch.start(transport, credentialFor(vouch.artifact())) : null;
        MessageDigest digest = Hashing.newSha256();
        long size;
        TransferBoard board = SessionContext.current().io().transfers();
        String label = label(coord, relativePath);
        TransferBoard.Transfer transfer =
                artifactFile(coord, relativePath) ? board.openArtifact(label) : board.open(label);
        try {
            Optional<RepoTransport.Body> answered = transport.fetchBody(uri, credentialFor(uri));
            if (answered.isEmpty()) {
                bodiesMissed.incrementAndGet();
                throw new MavenRepo.ArtifactNotFoundException("not found in " + name + ": " + uri);
            }
            bodiesServed.incrementAndGet();
            RepoTransport.Body body = answered.get();
            if (vouch != null && sidecars == null) sidecars = vouch.start(transport, credentialFor(vouch.artifact()));
            transfer.started(body.length());
            try (InputStream in = body.in();
                    OutputStream out = new DigestOutputStream(Files.newOutputStream(tmp), digest)) {
                size = copyBody(uri, in, out, transfer);
            }
            // The row leaves now; the file is counted only once it verifies (the caller's finished).
            transfer.landed();
        } catch (IOException | InterruptedException | RuntimeException e) {
            // The sidecars were only ever worth reading beside a body that arrived.
            if (sidecars != null) sidecars.cancel();
            transfer.close();
            throw e;
        }
        // Counted as landed by the caller, once the bytes verify.
        return new Streamed(new Downloaded(tmp, Hashing.hex(digest.digest()), size, null), sidecars, transfer);
    }

    /**
     * The body arrived, but the checksum {@code vouch} names could not be read or is not published.
     * Another source of the same body reads the same checksum, so this failure is the leg's, not its
     * source's: the caller unwraps it as {@link #failure()} rather than downloading the body again.
     */
    static final class VouchUnread extends IOException {
        private final IOException failure;

        VouchUnread(IOException failure) {
            super(failure.getMessage(), failure);
            this.failure = failure;
        }

        IOException failure() {
            return failure;
        }
    }

    /** How many times one leg asks for a body whose transfer broke off after the response began. */
    static final int BODY_ATTEMPTS = 3;

    /** A body whose transfer broke off after the response began: a reset or a dropped connection. */
    static final class BodyCutShort extends IOException {
        BodyCutShort(URI uri, IOException cause) {
            super("download of " + SafeUri.forMessage(uri) + " broke off: " + cause.getMessage(), cause);
        }
    }

    /** {@link #copy}, with a read failure raised as {@link BodyCutShort} so the leg asks again. */
    private static long copyBody(URI uri, InputStream in, OutputStream out, TransferBoard.Transfer transfer)
            throws IOException {
        try {
            return copy(new ReadFailures(in), out, transfer);
        } catch (ReadFailure e) {
            throw new BodyCutShort(uri, e.cause);
        }
    }

    /** Marks a failure of the body's read side, so a failure writing the temp file is not retried. */
    private static final class ReadFailure extends IOException {
        final IOException cause;

        ReadFailure(IOException cause) {
            super(cause);
            this.cause = cause;
        }
    }

    private static final class ReadFailures extends FilterInputStream {
        ReadFailures(InputStream in) {
            super(in);
        }

        @Override
        public int read(byte[] b, int off, int len) throws IOException {
            try {
                return super.read(b, off, len);
            } catch (IOException e) {
                throw new ReadFailure(e);
            }
        }
    }

    /**
     * {@link InputStream#transferTo} with a report per chunk: the same 16 KiB buffer, so a download
     * in flight still costs its connection and that buffer, never its payload.
     */
    static long copy(InputStream in, OutputStream out, TransferBoard.Transfer transfer) throws IOException {
        byte[] buffer = new byte[16 * 1024];
        long total = 0;
        int n;
        while ((n = in.read(buffer)) >= 0) {
            if (n == 0) continue;
            out.write(buffer, 0, n);
            total += n;
            transfer.advanced(total);
        }
        return total;
    }

    /**
     * What a download shows as: {@code g:a:v} for the artifact a coordinate names, with the file's
     * extension beside it when the leg fetches another of its files ({@code g:a:v · pom}).
     */
    static String label(Coordinate coord, String relativePath) {
        String gav = coord.toString();
        return artifactFile(coord, relativePath) ? gav : gav + " · " + extension(relativePath);
    }

    /**
     * Whether {@code relativePath} is {@code coord}'s own file (its jar or aar), not its POM, Gradle
     * module or metadata. A parent POM or a BOM is fetched under a {@code pom}-typed coordinate, so
     * a matching type alone does not make a file an artifact.
     */
    static boolean artifactFile(Coordinate coord, String relativePath) {
        String ext = extension(relativePath);
        if ("pom".equals(ext) || "module".equals(ext) || "xml".equals(ext)) return false;
        return ext.isEmpty() || "jar".equals(ext) || ext.equals(coord.type());
    }

    private static String extension(String relativePath) {
        String file = relativePath.substring(relativePath.lastIndexOf('/') + 1);
        int dot = file.lastIndexOf('.');
        return dot < 0 ? "" : file.substring(dot + 1);
    }

    /**
     * Check the download against the lock pin when there is one, before anything places the bytes:
     * bytes the lock rejects are discarded. The sidecar reads started beside the body are dropped
     * with them.
     */
    private void verifyPin(Coordinate coord, String relativePath, Streamed streamed, @Nullable String expectedSha256)
            throws MavenRepo.ChecksumMismatchException {
        String actualSha256 = streamed.stored().sha256();
        if (expectedSha256 != null && !expectedSha256.equalsIgnoreCase(actualSha256)) {
            if (streamed.sidecars() != null) streamed.sidecars().cancel();
            throw new MavenRepo.ChecksumMismatchException("checksum mismatch for " + coord + " from " + name + " ("
                    + relativePath + "): jk-lock.toml pins sha256 " + expectedSha256 + " but got " + actualSha256);
        }
    }

    /**
     * Check the download against the checksum the vouching repository publishes beside it: {@code
     * .sha256}, else {@code .sha1}, else {@code .md5} ({@code .sha1} first under {@link
     * Vouch#sha1First}); a mismatch fails closed, and an {@code .md5}-only match is accepted with a
     * note ({@link #checksumNotes}). With no sidecar at all the bytes are accepted only when the
     * repository is on local disk, or under {@code allow-unverified = true}; otherwise the fetch is
     * refused, because a pin taken from unverified bytes would protect every later build with a
     * checksum of whatever arrived. Returns the checksum a memo may keep for the bytes ({@link
     * #keepable}), or null.
     */
    private ChecksumSidecars.@Nullable Published verifyUpstreamChecksum(
            Coordinate coord,
            ChecksumSidecars sidecars,
            String relativePath,
            Downloaded stored,
            MavenRepo.Leg leg,
            Vouch vouch)
            throws IOException, InterruptedException {
        Optional<ChecksumSidecars.Published> published = sidecars.strongest();
        if (published.isEmpty() && !allowUnverified) published = askedNow(vouch);
        if (published.isPresent()) {
            Optional<String> differing = differing(published.get(), stored.path(), stored.sha256());
            if (differing.isPresent()) {
                throw new MavenRepo.ChecksumMismatchException("upstream checksum mismatch for " + coord + " from "
                        + name + " (" + relativePath + "): expected "
                        + published.get().algorithm().label + " "
                        + published.get().hex() + " but got " + differing.get());
            }
            accept(coord, published.get(), leg, vouch);
            return keepable(published.get(), vouch);
        }
        unpublished(coord, relativePath, leg);
        return null;
    }

    /**
     * The checksum published now, for a file about to be refused for having none: a miss remembered
     * from before the checksum arrived would refuse it for as long as it is remembered.
     */
    private Optional<ChecksumSidecars.Published> askedNow(Vouch vouch) throws IOException, InterruptedException {
        for (URI file : vouch.asked()) transport.forgetMiss(file, Clock.SYSTEM.instant());
        return vouch.start(transport, credentialFor(vouch.artifact())).strongest();
    }

    /**
     * {@code published} when a memo may keep it for later fresh locks to confirm against: the
     * repository's own word, never the mirror vouching for itself while Central refuses this host.
     */
    private static ChecksumSidecars.@Nullable Published keepable(ChecksumSidecars.Published published, Vouch vouch) {
        return vouch.mirrorVouched(published) ? null : published;
    }

    /**
     * A store copy that may stand, and the checksum a memo may keep for it ({@link #keepable}): null
     * when the repository publishes none, or only its mirror vouched.
     */
    record Confirmed(ChecksumSidecars.@Nullable Published kept) {}

    /**
     * Confirm a copy the store already holds against the checksum this repository publishes at
     * {@code uri}, the check a download of it gets, before a lock pins it; {@code sha256} is the
     * digest of the bytes at {@code path}, verified by the caller. Present when the copy may
     * stand: its bytes match, or the repository publishes no checksum and the rule that lets a
     * download through — a repository on local disk, or {@code allow-unverified} — lets it through.
     * Empty, with a note, when the repository disowns the bytes. A sidecar-less copy the rule
     * refuses is refused with the {@link MavenRepo.MissingChecksumException} a download gets.
     */
    Optional<Confirmed> confirmStored(
            Coordinate coord,
            Vouch vouch,
            String relativePath,
            Path path,
            String sha256,
            MavenRepo.Leg leg,
            boolean requirePublished)
            throws IOException, InterruptedException {
        ChecksumSidecars sidecars = vouch.start(transport, credentialFor(vouch.artifact()));
        Optional<ChecksumSidecars.Published> published;
        try {
            published = sidecars.strongest();
        } finally {
            sidecars.cancel();
        }
        if (published.isEmpty()) {
            // A file nobody here has verified, found in the Maven local repository, has only the
            // repository's word to stand on: none published, nothing vouches, even under allow-unverified.
            if (requirePublished) return Optional.empty();
            if (!allowUnverified) published = askedNow(vouch);
            if (published.isEmpty()) {
                unpublished(coord, relativePath, leg);
                return Optional.of(new Confirmed(null));
            }
        }
        Optional<String> differing = differing(published.get(), path, sha256);
        if (differing.isPresent()) {
            checksumNotes.add(coord + " from " + name + ": stored " + relativePath + " has "
                    + published.get().algorithm().label + " " + differing.get() + ", the repository publishes "
                    + published.get().hex() + "; downloaded it again");
            return Optional.empty();
        }
        accept(coord, published.get(), leg, vouch);
        return Optional.of(new Confirmed(keepable(published.get(), vouch)));
    }

    /**
     * Confirm a copy the store already holds against {@code kept}, the checksum this repository
     * published for it when it was first confirmed and its memo kept ({@link
     * ChecksumSidecars.Published#kept}), without asking the repository again: a release is not
     * republished in place. True, and counted as a match of a published checksum, when the bytes
     * at {@code path} still have it; false when they do not or {@code kept} is no checksum.
     */
    boolean confirmKept(Coordinate coord, String kept, URI artifact, Path path, String sha256, MavenRepo.Leg leg)
            throws IOException {
        Optional<ChecksumSidecars.Published> published = ChecksumSidecars.Published.ofKept(kept, artifact);
        if (published.isEmpty() || differing(published.get(), path, sha256).isPresent()) return false;
        accept(coord, published.get(), leg, Vouch.beside(artifact));
        return true;
    }

    /** {@code path}'s digest under the published algorithm when it is not the published one; empty on a match. */
    private static Optional<String> differing(ChecksumSidecars.Published published, Path path, String actualSha256)
            throws IOException {
        ChecksumSidecars.Algorithm algorithm = published.algorithm();
        String actual =
                algorithm == ChecksumSidecars.Algorithm.SHA256 ? actualSha256 : Hashing.fileHex(algorithm.jca, path);
        return published.hex().equalsIgnoreCase(actual) ? Optional.empty() : Optional.of(actual);
    }

    /**
     * Bytes a published checksum matched: counted, noted when only an {@code .md5} vouched, and
     * counted again when the mirror vouched for itself.
     */
    private void accept(Coordinate coord, ChecksumSidecars.Published published, MavenRepo.Leg leg, Vouch vouch) {
        if (vouch.mirrorVouched(published)) mirrorVouched.incrementAndGet();
        if (published.algorithm() == ChecksumSidecars.Algorithm.MD5) {
            checksumNotes.add(coord + " from " + name + " verified by .md5 only; the repository publishes no"
                    + " .sha256 or .sha1, the lock pins it by sha256");
        }
        if (leg == MavenRepo.Leg.ARTIFACT) verifiedUpstream.incrementAndGet();
    }

    /**
     * Bytes no published checksum vouches for, with no pin to vouch either: accepted from a
     * repository on local disk or under {@code allow-unverified}, refused otherwise.
     */
    private void unpublished(Coordinate coord, String relativePath, MavenRepo.Leg leg)
            throws MavenRepo.MissingChecksumException {
        if ("file".equalsIgnoreCase(baseUrl.getScheme())) return;
        if (!allowUnverified) {
            String withheldIn = unverifiedWithheldIn;
            throw new MavenRepo.MissingChecksumException("no checksum for " + coord + " from " + name + " ("
                    + relativePath + "): the repository publishes no .sha256, .sha1 or .md5; set"
                    + " allow-unverified = true on repository `" + name + "`"
                    + (withheldIn == null ? "" : " in " + withheldIn)
                    + " to lock it anyway");
        }
        if (leg == MavenRepo.Leg.ARTIFACT) unverifiedAllowed.incrementAndGet();
    }

    /** The next refusal of unverified bytes names {@code manifest} as the one to change. */
    void unverifiedWithheldIn(@Nullable String manifest) {
        unverifiedWithheldIn = manifest;
    }

    /** Artifacts this run confirmed by the checksum this repository publishes (downloads and adoptions). */
    int verifiedUpstream() {
        return verifiedUpstream.get();
    }

    /** Artifact downloads this run pinned with no published checksum, under {@code allow-unverified}. */
    int unverifiedAllowed() {
        return unverifiedAllowed.get();
    }

    /** Record one checksum line for this run, said beside the others in {@link #checksumNotes()}. */
    void note(String line) {
        checksumNotes.add(line);
    }

    /** The {@link #checksumNotes} lines, sorted, and the {@link #mirrorVouched} count when there is one. */
    List<String> checksumNotes() {
        List<String> out = new ArrayList<>(checksumNotes);
        int mirrored = mirrorVouched.get();
        if (mirrored > 0) {
            out.add(mirrored + (mirrored == 1 ? " file" : " files") + " from " + name
                    + " verified by the mirror's checksums only; Maven Central refused this host");
        }
        out.sort(null);
        return List.copyOf(out);
    }
}
