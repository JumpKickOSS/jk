// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.publish;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.http.HttpStatusException;
import cc.jumpkick.model.Project;
import cc.jumpkick.pom.PomXml;
import cc.jumpkick.repo.MavenMetadata;
import cc.jumpkick.repo.RepoTransport;
import cc.jumpkick.sigstore.Dsse;
import cc.jumpkick.sigstore.SigstoreSigner;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.ZoneOffset;
import java.time.ZonedDateTime;
import java.time.format.DateTimeFormatter;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Publishes Maven artifacts, metadata, checksums and optional signatures.
 */
public final class MavenPublisher {

    private final URI repoBase;
    private final RepoTransport transport;
    private final RepoCredential credential;

    /** Over {@code transport}: the pack host's sends each request through jkd, which holds the login. */
    public static MavenPublisher over(URI repoBase, RepoCredential credential, RepoTransport transport) {
        return new MavenPublisher(repoBase, credential, transport);
    }

    private MavenPublisher(URI repoBase, RepoCredential credential, RepoTransport transport) {
        this.repoBase = normalize(Objects.requireNonNull(repoBase, "repoBase"));
        this.credential = Objects.requireNonNull(credential, "credential");
        this.transport = Objects.requireNonNull(transport, "transport");
    }

    /**
     * One file of the publication, named by what follows {@code name-version}: {@code .<extension>}
     * or {@code -<classifier>.<extension>}. The extension runs from the first dot, so {@code
     * .intoto.json} is the extension {@code intoto.json}, not {@code json}. Its bytes stay in {@code
     * file}: checksums, signatures and the upload each stream it, so a large jar never sits in memory.
     * An {@code envelope} is a {@link Dsse} envelope, whose signature differs from one signing to the
     * next: one the repository holds over the same payload is kept, as a held {@code .asc} is. A
     * {@code bundle} is the Sigstore bundle made with the file, uploaded as its {@code .sigstore.json} in
     * place of one signed over the file.
     */
    public record Artifact(
            String filenameSuffix,
            Path file,
            boolean envelope,
            @Nullable Path bundle) {
        public Artifact(String filenameSuffix, Path file) {
            this(filenameSuffix, file, false, null);
        }

        public Artifact {
            Objects.requireNonNull(filenameSuffix, "filenameSuffix");
            Objects.requireNonNull(file, "file");
            int dot = filenameSuffix.indexOf('.', 1);
            boolean named = filenameSuffix.startsWith(".")
                    ? filenameSuffix.length() > 1
                    : filenameSuffix.startsWith("-") && dot > 1 && dot < filenameSuffix.length() - 1;
            if (!named) {
                throw new IllegalArgumentException(
                        "filenameSuffix must be .<extension> or -<classifier>.<extension>, got: " + filenameSuffix);
            }
        }

        /** The classifier, or empty for the main artifact of its extension. */
        String classifier() {
            return filenameSuffix.startsWith("-") ? filenameSuffix.substring(1, filenameSuffix.indexOf('.')) : "";
        }

        /** Everything after the first dot. */
        String extension() {
            return filenameSuffix.substring(filenameSuffix.indexOf('.') + 1);
        }
    }

    /**
     * Per-path upload status plus the total payload {@code bytes} PUT (bodies only, no framing).
     * Every recorded status is 2xx: {@link #put} throws on anything else, so a {@code Result} only
     * exists for a publish that fully succeeded.
     */
    public record Result(Map<String, Integer> statusByPath, long bytes, Set<String> alreadyThere) {
        public Result {
            statusByPath = Map.copyOf(statusByPath);
            alreadyThere = Set.copyOf(alreadyThere);
        }
    }

    /**
     * Upload {@code artifacts} for {@code project} with no signing — every artifact gets its four
     * checksum files but no {@code .asc} or {@code .sigstore.json} sidecar. See {@link
     * #publish(Project, Iterable, SigningOptions)} for the signed variant.
     */
    public Result publish(Project project, Iterable<Artifact> artifacts) throws IOException, InterruptedException {
        return publish(project, artifacts, SigningOptions.none());
    }

    /**
     * Upload {@code artifacts} for {@code project}. Per artifact: body + four checksums; optional
     * {@code .asc} / {@code .sigstore.json} (each with their own checksums).
     */
    public Result publish(Project project, Iterable<Artifact> artifacts, SigningOptions signing)
            throws IOException, InterruptedException {
        if (signing == null) signing = SigningOptions.none();
        if (project.version().endsWith(SNAPSHOT)) return publishSnapshot(project, artifacts, signing);
        Map<String, Integer> results = new LinkedHashMap<>();
        Set<String> alreadyThere = new LinkedHashSet<>();
        long[] bytes = {0};
        String groupPath = project.group().replace('.', '/');
        String prefix = groupPath + "/" + project.name() + "/" + project.version() + "/";
        String stem = project.name() + "-" + project.version();

        for (Artifact a : artifacts) {
            String relPath = prefix + stem + a.filenameSuffix();
            boolean kept = a.envelope() && keepHeldEnvelope(relPath, a);
            Checksums.Set sums = Checksums.of(a.file());
            boolean there;
            if (a.envelope() ? kept : alreadyPublished(relPath, sums.sha1())) {
                there = true;
                putMissingChecksums(relPath, sums, results, bytes);
            } else {
                there = false;
                putFileWithChecksums(relPath, a.file(), sums, contentType(a.filenameSuffix()), results, bytes);
            }
            if (there) alreadyThere.add(relPath);
            if (signing.gpg() != null) {
                GpgSigner gpg = signing.gpg();
                putSignature(relPath + ".asc", there, () -> gpg.signArmored(a.file()), results, bytes);
            }
            if (a.bundle() != null) {
                Path bundle = a.bundle();
                putSignature(relPath + ".sigstore.json", there, () -> Files.readAllBytes(bundle), results, bytes);
            } else if (signing.sigstore() != null) {
                SigstoreSigner sigstore = signing.sigstore();
                putSignature(relPath + ".sigstore.json", there, () -> sigstore.signBundle(a.file()), results, bytes);
            }
        }
        publishMetadata(project, groupPath, results, bytes);
        return new Result(results, bytes[0], alreadyThere);
    }

    static final String SNAPSHOT = "-SNAPSHOT";

    private static final DateTimeFormatter STAMP = DateTimeFormatter.ofPattern("yyyyMMdd.HHmmss");

    private Clock clock = Clock.systemUTC();

    /** The clock that stamps a snapshot's files; a test pins it. */
    MavenPublisher withClock(Clock clock) {
        this.clock = clock;
        return this;
    }

    /**
     * A snapshot goes up in Maven's unique form: {@code name-1.0.1-20261025.201500-3.jar} beside a
     * version-level {@code maven-metadata.xml} naming the newest build, so a repository that refuses
     * redeploys takes every publish and a consumer resolves the latest one.
     */
    private Result publishSnapshot(Project project, Iterable<Artifact> artifacts, SigningOptions signing)
            throws IOException, InterruptedException {
        Map<String, Integer> results = new LinkedHashMap<>();
        long[] bytes = {0};
        String groupPath = project.group().replace('.', '/');
        String prefix = groupPath + "/" + project.name() + "/" + project.version() + "/";
        String metadataPath = prefix + "maven-metadata.xml";
        URI metadataUri = repoBase.resolve(metadataPath);
        SnapshotMetadata snapshot;
        try {
            snapshot = SnapshotMetadata.read(transport.fetch(metadataUri, credential), metadataUri);
        } catch (IOException unreadable) {
            throw new IOException(
                    "could not read " + metadataUri + " to number the " + project.version() + " build: "
                            + unreadable.getMessage(),
                    unreadable);
        }
        byte[] body = uploadSnapshot(
                project, prefix, artifacts, signing, snapshot.build() + 1, snapshot.entries(), results, bytes);
        putWithChecksums(metadataPath, body, "application/xml", results, bytes);
        publishMetadata(project, groupPath, results, bytes);
        return new Result(results, bytes[0], Set.of());
    }

    private byte[] uploadSnapshot(
            Project project,
            String prefix,
            Iterable<Artifact> artifacts,
            SigningOptions signing,
            int build,
            Map<SnapshotMetadata.Key, SnapshotMetadata.Entry> entries,
            Map<String, Integer> results,
            long[] bytes)
            throws IOException, InterruptedException {
        Snapshot snapshot = Snapshot.of(project, clock, build);
        String stem = project.name() + "-" + snapshot.stamped();
        for (Artifact a : artifacts) {
            String relPath = prefix + stem + a.filenameSuffix();
            putFileWithChecksums(
                    relPath, a.file(), Checksums.of(a.file()), contentType(a.filenameSuffix()), results, bytes);
            if (signing.gpg() != null) {
                putWithChecksums(
                        relPath + ".asc", signing.gpg().signArmored(a.file()), contentType(".asc"), results, bytes);
            }
            Path bundle = a.bundle();
            SigstoreSigner sigstore = signing.sigstore();
            byte[] sigstoreBundle = bundle != null
                    ? Files.readAllBytes(bundle)
                    : sigstore != null ? sigstore.signBundle(a.file()) : null;
            if (sigstoreBundle != null) {
                putWithChecksums(
                        relPath + ".sigstore.json", sigstoreBundle, contentType(".sigstore.json"), results, bytes);
            }
            entries.put(new SnapshotMetadata.Key(a.classifier(), a.extension()), snapshot.entry());
        }
        return snapshot.document(project, entries);
    }

    /** One build of a snapshot: the timestamp and number its files are named by. */
    record Snapshot(String stamped, String timestamp, int build) {
        static Snapshot of(Project project, Clock clock, int build) {
            String timestamp = STAMP.format(ZonedDateTime.now(clock.withZone(ZoneOffset.UTC)));
            String base = project.version().substring(0, project.version().length() - SNAPSHOT.length());
            return new Snapshot(base + "-" + timestamp + "-" + build, timestamp, build);
        }

        private String updated() {
            return timestamp.replace(".", "");
        }

        SnapshotMetadata.Entry entry() {
            return new SnapshotMetadata.Entry(stamped, updated());
        }

        /**
         * The version-level metadata naming this build's {@code artifacts}, with the entries {@code held}
         * has beside them; {@code held} itself when a newer build is there, or this one is.
         */
        byte[] into(Project project, Iterable<Artifact> artifacts, Optional<byte[]> held, URI at) throws IOException {
            SnapshotMetadata there = SnapshotMetadata.read(held, at);
            if (held.isPresent()
                    && there.entries().values().stream()
                            .anyMatch(e -> e.updated().compareTo(updated()) > 0 || e.equals(entry())))
                return held.get();
            for (Artifact a : artifacts) {
                there.entries().put(new SnapshotMetadata.Key(a.classifier(), a.extension()), entry());
            }
            return document(project, there.entries());
        }

        private byte[] document(Project project, Map<SnapshotMetadata.Key, SnapshotMetadata.Entry> entries) {
            String metadata =
                    "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<metadata modelVersion=\"1.1.0\">\n  <groupId>"
                            + PomXml.escape(project.group()) + "</groupId>\n  <artifactId>"
                            + PomXml.escape(project.name())
                            + "</artifactId>\n  <version>" + PomXml.escape(project.version())
                            + "</version>\n  <versioning>\n    <snapshot>\n      <timestamp>" + timestamp
                            + "</timestamp>\n      <buildNumber>" + build + "</buildNumber>\n    </snapshot>\n"
                            + "    <lastUpdated>" + updated() + "</lastUpdated>\n    <snapshotVersions>\n"
                            + SnapshotMetadata.renderEntries(entries)
                            + "    </snapshotVersions>\n  </versioning>\n</metadata>\n";
            return metadata.getBytes(StandardCharsets.UTF_8);
        }
    }

    /** Check a Maven repo's SHA-1 sidecar or stream the artifact when it has none. */
    private boolean alreadyPublished(String relPath, String local) throws IOException, InterruptedException {
        String remote;
        try {
            Optional<byte[]> sidecar = transport.fetch(repoBase.resolve(relPath + ".sha1"), credential);
            if (sidecar.isPresent()) {
                remote = new String(sidecar.get(), StandardCharsets.US_ASCII)
                        .strip()
                        .split("\\s+")[0]
                        .toLowerCase(Locale.ROOT);
            } else {
                Optional<InputStream> raw = transport.fetchStream(repoBase.resolve(relPath), credential);
                if (raw.isEmpty()) return false;
                remote = Checksums.sha1Hex(raw.get());
            }
        } catch (HttpStatusException refused) {
            // A deploy-only login may not read: the repository rules on the upload itself.
            if (refused.refusesAccess()) return false;
            throw unread(relPath, refused);
        } catch (IOException e) {
            throw unread(relPath, e);
        }
        if (remote.equals(local)) return true;
        throw new IOException(repoBase.resolve(relPath)
                + " is already published with other bytes; raise the version in jk.toml"
                + "\n  repository sha1 " + remote + ", this build " + local);
    }

    private IOException unread(String relPath, IOException cause) {
        return new IOException(
                "could not tell whether " + repoBase.resolve(relPath) + " is already published: " + cause.getMessage()
                        + "\n  left it unchanged; run the publish again",
                cause);
    }

    private void publishMetadata(Project project, String groupPath, Map<String, Integer> results, long[] bytes)
            throws IOException, InterruptedException {
        String relPath = groupPath + "/" + project.name() + "/maven-metadata.xml";
        URI uri = repoBase.resolve(relPath);
        Optional<byte[]> previous;
        try {
            previous = transport.fetch(uri, credential);
        } catch (IOException e) {
            throw metadataReadFailure(project, uri, e);
        }
        putWithChecksums(relPath, mergeVersions(project, uri, previous), "application/xml", results, bytes);
    }

    /** The version list with {@code project}'s in it. */
    static byte[] mergeVersions(Project project, Optional<byte[]> previous) {
        return previous.map(body -> MavenMetadata.parse(body, project.group(), project.name()))
                .orElseGet(() -> MavenMetadata.empty(project.group(), project.name()))
                .withVersion(project.version())
                .render();
    }

    private static byte[] mergeVersions(Project project, URI uri, Optional<byte[]> previous) throws IOException {
        try {
            return mergeVersions(project, previous);
        } catch (IllegalArgumentException e) {
            throw metadataReadFailure(project, uri, e);
        }
    }

    private static IOException metadataReadFailure(Project project, URI uri, Exception cause) {
        return new IOException(
                "could not read " + uri + ": " + cause.getMessage() + "\n  left it unchanged; re-run publish to add "
                        + project.version() + " to the version list",
                cause);
    }

    /**
     * Whether the repository already holds the envelope at {@code relPath} over the payload of the
     * one in {@code a}'s file; when it does, its bytes replace the file's, so the sidecars and the
     * signatures beside it are of the copy that is published. An envelope whose bundle was made with
     * it is kept only beside its held {@code .sigstore.json}: no other bundle verifies its signature, so
     * without one the fresh envelope goes up over it with its own bundle.
     *
     * @throws IOException when the repository holds an envelope over another payload
     */
    private boolean keepHeldEnvelope(String relPath, Artifact a) throws IOException, InterruptedException {
        Optional<byte[]> held = readable(relPath);
        if (held.isEmpty()) return false;
        if (!Dsse.samePayload(held.get(), Files.readAllBytes(a.file()))) {
            throw new IOException(repoBase.resolve(relPath)
                    + " is already published over another statement; raise the version in jk.toml");
        }
        if (a.bundle() != null && readable(relPath + ".sigstore.json").isEmpty()) return false;
        Files.write(a.file(), held.get());
        return true;
    }

    /** Signs on demand: a signature already published beside a published body is not re-signed. */
    @FunctionalInterface
    private interface Signer {
        byte[] sign() throws IOException, InterruptedException;
    }

    /**
     * The signature at {@code relPath} with its checksums. Beside a body that was already there,
     * a signature the repository holds is kept (a fresh one would differ in its timestamp) and only
     * its missing checksums go up.
     */
    private void putSignature(
            String relPath, boolean bodyThere, Signer signer, Map<String, Integer> results, long[] bytes)
            throws IOException, InterruptedException {
        Optional<byte[]> held = bodyThere ? readable(relPath) : Optional.empty();
        if (held.isPresent()) {
            Checksums.Set sums = Checksums.of(held.get());
            putMissingChecksums(relPath, sums, results, bytes);
        } else {
            putWithChecksums(
                    relPath, signer.sign(), contentType(relPath.substring(relPath.lastIndexOf('.'))), results, bytes);
        }
    }

    /** Each of {@code relPath}'s four checksum files the repository does not hold yet. */
    private void putMissingChecksums(String relPath, Checksums.Set sums, Map<String, Integer> results, long[] bytes)
            throws IOException, InterruptedException {
        for (String[] f : sidecars(sums)) {
            if (readable(relPath + f[0]).isPresent()) continue;
            put(relPath + f[0], f[1].getBytes(StandardCharsets.US_ASCII), "text/plain", results, bytes);
        }
    }

    /** The four checksum sidecars of one file: suffix, then hex digest. */
    static String[][] sidecars(Checksums.Set sums) {
        return new String[][] {
            {".md5", sums.md5()}, {".sha1", sums.sha1()}, {".sha256", sums.sha256()}, {".sha512", sums.sha512()}
        };
    }

    /**
     * The file at {@code relPath}, or empty when it is absent or the login may not read it.
     *
     * @throws IOException when the read failed: whether the file is there is not known
     */
    private Optional<byte[]> readable(String relPath) throws IOException, InterruptedException {
        try {
            return transport.fetch(repoBase.resolve(relPath), credential);
        } catch (HttpStatusException refused) {
            if (refused.refusesAccess()) return Optional.empty();
            throw unread(relPath, refused);
        } catch (IOException e) {
            throw unread(relPath, e);
        }
    }

    private void putWithChecksums(
            String relPath, byte[] body, String contentType, Map<String, Integer> results, long[] bytes)
            throws IOException, InterruptedException {
        put(relPath, body, contentType, results, bytes);
        putChecksums(relPath, Checksums.of(body), results, bytes);
    }

    /** As {@link #putWithChecksums}, the body streamed from {@code file} whose digests are {@code sums}. */
    private void putFileWithChecksums(
            String relPath,
            Path file,
            Checksums.Set sums,
            String contentType,
            Map<String, Integer> results,
            long[] bytes)
            throws IOException, InterruptedException {
        URI uri = repoBase.resolve(relPath);
        int status = transport.putFile(uri, file, contentType, credential);
        record(relPath, uri, status, Files.size(file), results, bytes);
        putChecksums(relPath, sums, results, bytes);
    }

    private void putChecksums(String relPath, Checksums.Set sums, Map<String, Integer> results, long[] bytes)
            throws IOException, InterruptedException {
        for (String[] f : sidecars(sums)) {
            put(relPath + f[0], f[1].getBytes(StandardCharsets.US_ASCII), "text/plain", results, bytes);
        }
    }

    private void put(String relPath, byte[] body, String contentType, Map<String, Integer> out, long[] bytes)
            throws IOException, InterruptedException {
        URI uri = repoBase.resolve(relPath);
        int status = transport.put(uri, body, contentType, credential);
        record(relPath, uri, status, body.length, out, bytes);
    }

    private static void record(String relPath, URI uri, int status, long size, Map<String, Integer> out, long[] bytes)
            throws IOException {
        out.put(relPath, status);
        bytes[0] += size;
        if (status == 409) {
            throw new IOException(
                    "PUT " + SafeUri.forMessage(uri) + " returned 409: the repository does not allow it to be replaced;"
                            + " raise the version in jk.toml");
        }
        if (status < 200 || status >= 300) {
            throw new IOException("PUT " + SafeUri.forMessage(uri) + " returned " + status);
        }
    }

    static String contentType(String suffix) {
        if (suffix.endsWith(".jar")) return "application/java-archive";
        if (suffix.endsWith(".pom") || suffix.endsWith(".xml")) return "application/xml";
        if (suffix.endsWith(".asc")) return "application/pgp-signature";
        if (suffix.endsWith(".json") || suffix.endsWith(".jsonl")) return "application/json";
        return "application/octet-stream";
    }

    static URI normalize(URI uri) {
        String s = uri.toString();
        return s.endsWith("/") ? uri : URI.create(s + "/");
    }
}
