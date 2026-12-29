// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolProvisioning;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.http.CentralMirror;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * A build tool's distribution (the Gradle an import evaluates a build with) fetched through jkd
 * ({@code fetch/get}) instead of by the pack: jkd's proxies, logins and offline setting apply, as
 * for every package a solve reads. The archive lands in {@code scratch} under its own name, with
 * the publisher's checksum sidecar beside it when the distribution pins no digest, and jk's
 * installer then installs it from that {@code file:} URI, verified as a download would be.
 */
final class ToolDownloads implements ToolProvisioning.Fetcher {

    private final JkdFetch.@Nullable Caller jkd;
    private final Path scratch;
    /** jk's Maven Central failover ({@link CentralMirror#standard()}): Maven's distribution is a Central file. */
    private final CentralMirror mirror;

    ToolDownloads(JkdFetch.@Nullable Caller jkd, Path scratch) {
        this(jkd, scratch, CentralMirror.standard());
    }

    /** As above, failing over to {@code mirror} (a test's isolated one). */
    ToolDownloads(JkdFetch.@Nullable Caller jkd, Path scratch, CentralMirror mirror) {
        this.jkd = jkd;
        this.scratch = scratch;
        this.mirror = mirror;
    }

    @Override
    public ToolDistribution local(ToolDistribution d) throws IOException, InterruptedException {
        String scheme = d.downloadUri().getScheme() == null
                ? ""
                : d.downloadUri().getScheme().toLowerCase(Locale.ROOT);
        if (jkd == null || !(scheme.equals("http") || scheme.equals("https"))) return d;
        String url = d.downloadUri().toString();
        String path = d.downloadUri().getPath();
        String name = path == null || path.isEmpty()
                ? d.version() + "." + d.archiveType()
                : path.substring(path.lastIndexOf('/') + 1);
        Files.createDirectories(scratch);
        Path archive = scratch.resolve(name);
        Path body = release(d.downloadUri());
        if (body == null)
            throw new IOException(d.tool().displayName() + " " + d.version() + ": " + SafeUri.forMessage(url)
                    + " is not there (HTTP 404)");
        Files.move(body, archive, StandardCopyOption.REPLACE_EXISTING);
        if ((d.sha256() == null || d.sha256().isBlank())
                && (d.sha512() == null || d.sha512().isBlank())) {
            for (var sidecar : d.tool().publishedChecksums()) {
                // The publisher's checksum as jk's Central failover asks for a Central file's: of the
                // mirror beside its bytes (CentralMirror.vouches), else of Central until it refuses.
                URI sideUri = sidecar.beside(d.downloadUri());
                String sideUrl = sideUri.toString();
                Path side = mirror.vouches() ? release(sideUri) : checksum(sideUri);
                if (side == null) continue;
                String sideName = sideUrl.substring(sideUrl.lastIndexOf('/') + 1);
                Files.move(side, scratch.resolve(sideName), StandardCopyOption.REPLACE_EXISTING);
                break;
            }
        }
        return new ToolDistribution(
                d.tool(), d.version(), archive.toUri(), d.archiveType(), d.sha256(), d.sha512(), d.installKey());
    }

    /**
     * A distribution archive, an immutable release file: from Google's mirror first when it is a
     * Maven Central file (Apache Maven's distribution, {@link CentralMirror#routeForDownload}), and
     * from its own address when the mirror lacks it or cannot be reached; a Central refusal (HTTP
     * 429) sends it back to the mirror ({@link #checksum}). Whichever host serves it, the installer
     * checks it against the distribution's pin or its publisher's checksum.
     */
    private @Nullable Path release(URI uri) throws IOException, InterruptedException {
        URI first = mirror.routeForDownload(uri);
        if (!first.equals(uri)) {
            try {
                Path p = fetched(first.toString());
                if (p != null) return p;
            } catch (IOException mirrorFailed) {
                // The address of record below.
            }
        }
        return checksum(uri);
    }

    /**
     * A file at its own address, as jk's Central failover sends one ({@link JkdFetch}): while
     * Central's refusal window is open a Central file comes from the mirror, and a 429 from Central
     * opens the window and asks the mirror at once. Under {@code JK_CENTRAL_MIRROR=bytes} the
     * publisher's checksum comes this way, so Central vouches for the mirror's bytes until it
     * refuses this host.
     */
    private @Nullable Path checksum(URI uri) throws IOException, InterruptedException {
        URI target = mirror.route(uri);
        try {
            return fetched(target.toString());
        } catch (IOException refused) {
            if (!target.equals(uri) || !mirror.matches(uri) || !mirror.enabled() || !JkdFetch.rateLimited(refused))
                throw refused;
            mirror.noteRateLimited();
            URI rerouted = mirror.route(uri);
            if (rerouted.equals(uri)) throw refused;
            return fetched(rerouted.toString());
        }
    }

    /** The file jkd wrote for {@code url}, or null when the server has no such document. */
    private @Nullable Path fetched(String url) throws IOException, InterruptedException {
        JkdFetch.Caller through = jkd;
        if (through == null)
            throw new IOException("fetch/get " + SafeUri.forMessage(url) + ": jkd does not fetch for this pack");
        Map<String, Object> r = through.fetch(url, DownloadRealms.of(URI.create(url)));
        if (J.bool(r, "notFound")) return null;
        String p = J.str(r, "path");
        if (p == null) throw new IOException("fetch/get " + SafeUri.forMessage(url) + ": jkd answered no file");
        return Path.of(p);
    }
}
