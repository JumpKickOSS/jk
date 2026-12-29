// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.http.Http;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;

/**
 * The verified download path from a release directory ({@code releases/<version>/}): the signed
 * {@code SHA256SUMS} first ({@link Manifest}), then each artifact, whose bytes must hash to the
 * manifest's entry. A plugin's jar is fetched through here and nowhere else; {@link #latestVersion}
 * reads the signed latest-release pointer the same way.
 */
public final class ReleaseArtifacts {

    /** The release site root; one immutable subdirectory per version. */
    static final String DEFAULT_RELEASES_URL = "https://jumpkick.build/releases";

    /**
     * One release's verified {@code SHA256SUMS}: fetched and signature-checked once, then every
     * artifact of that release is downloaded and hashed against it. The manifest is signed but not
     * bound to its directory, so callers name artifacts with the version in the name.
     */
    public static final class Manifest {
        private final Http http;
        private final URI versionDir;
        private final byte[] sums;

        private Manifest(Http http, URI versionDir, byte[] sums) {
            this.http = http;
            this.versionDir = versionDir;
            this.sums = sums;
        }
    }

    /** The release directory serves no {@code SHA256SUMS} (HTTP 404): no release of the version is published. */
    public static final class NotPublished extends IOException {
        private final String version;

        NotPublished(String version, URI versionDir) {
            super("no jk " + version + " release at " + versionDir + ": HTTP 404");
            this.version = version;
        }
    }

    private ReleaseArtifacts() {}

    /**
     * The release root, overridable via {@code JK_RELEASES_URL} (tests, mirrors, air-gapped
     * hosts); read through {@link JkDirs#env} so a test can point one JVM at a stub directory.
     */
    public static URI releasesBase() {
        String override = JkDirs.env("JK_RELEASES_URL");
        return URI.create(override == null || override.isBlank() ? DEFAULT_RELEASES_URL : override);
    }

    /**
     * The verified manifest of {@code releasesBase/version/}: {@code SHA256SUMS} and its signature
     * fetched, the signature checked against {@code verifier}. A 404 on the checksums is {@link
     * NotPublished}.
     */
    public static Manifest manifest(URI releasesBase, String version, ReleaseVerifier verifier) throws IOException {
        URI versionDir = URI.create(releasesBase.toString() + "/" + version + "/");
        Http http = new Http();
        URI sumsUri = versionDir.resolve("SHA256SUMS");
        HttpResponse<byte[]> sums = send(http, sumsUri, "release checksums");
        if (sums.statusCode() == 404) throw new NotPublished(version, versionDir);
        byte[] sumsBytes = ok(sums, sumsUri, "release checksums");
        byte[] sig = get(http, versionDir.resolve("SHA256SUMS.sig"), "release signature");
        verifier.verify(sumsBytes, new String(sig, StandardCharsets.UTF_8));
        return new Manifest(http, versionDir, sumsBytes);
    }

    /** The version the signed {@code latest/LATEST} object under {@code releasesBase} names, once its signature verifies. */
    public static String latestVersion(URI releasesBase, ReleaseVerifier verifier) throws IOException {
        byte[] object = get(new Http(), URI.create(releasesBase + "/latest/LATEST"), "latest-release pointer");
        ReleaseVerifier.SignedPointer signed = ReleaseVerifier.parseSignedPointer(object);
        verifier.verify(signed.signedBytes(), signed.signature());
        return signed.pointer().version();
    }

    private static IOException downloadFailed(URI uri, String what, IOException cause) {
        return new IOException(
                "could not download the " + what + " from " + SafeUri.forMessage(uri) + ": " + cause.getMessage(),
                cause);
    }

    private static byte[] get(Http http, URI uri, String what) throws IOException {
        return ok(send(http, uri, what), uri, what);
    }

    private static HttpResponse<byte[]> send(Http http, URI uri, String what) throws IOException {
        try {
            return http.get(uri);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while downloading the " + what + " from " + SafeUri.forMessage(uri));
        } catch (IOException e) {
            throw downloadFailed(uri, what, e);
        }
    }

    private static byte[] ok(HttpResponse<byte[]> response, URI uri, String what) throws IOException {
        if (response.statusCode() != 200) {
            throw new IOException(
                    "could not download the " + what + " from " + uri + ": HTTP " + response.statusCode());
        }
        return response.body();
    }
}
