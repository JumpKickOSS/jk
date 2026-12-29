// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.http.Http;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;

/**
 * A step-dependency that is a file at an http(s) URL — a Checkstyle rule set a POM names on
 * raw.githubusercontent.com — kept in the store under {@code tools/url/<sha256 of the
 * URL>/<file name>}. {@code jk lock} downloads it and pins its sha256 in a {@code tool} row;
 * a build reads the stored copy when it is the pinned bytes and downloads it again otherwise,
 * refusing any other bytes. An offline build with no pinned copy fails naming the URL instead of
 * reaching out.
 */
final class UrlTools {

    private UrlTools() {}

    /** Thrown for a URL whose server says there is no such file, as it is not when it fails to say. */
    static final class NotServedException extends IOException {
        NotServedException(String message) {
            super(message);
        }
    }

    /** The stored file for {@code url}, verified as {@code sha256Hex}: fetched when no copy is those bytes. */
    static Path fetch(String url, Cas cas, String sha256Hex) throws IOException, InterruptedException {
        Path file = file(url, cas);
        if (Files.isRegularFile(file) && Hashing.sha256Hex(file).equalsIgnoreCase(sha256Hex)) return file;
        if (SessionContext.current().offline()) {
            throw new IOException(Errors.notHere(SafeUri.forMessage(url)));
        }
        byte[] body = get(url);
        String served = Hashing.sha256Hex(body);
        if (!served.equalsIgnoreCase(sha256Hex)) {
            throw new IOException(SafeUri.forMessage(url) + ": server sends sha256 " + served + ", jk-lock.toml pins "
                    + sha256Hex + "; if the file changed upstream, run jk lock -F");
        }
        store(file, body);
        return file;
    }

    /**
     * {@code url}'s current bytes in the store, replacing any copy: what {@code jk lock} pins.
     * Offline, the stored copy stands in.
     */
    static Path download(String url, Cas cas) throws IOException, InterruptedException {
        Path file = file(url, cas);
        if (SessionContext.current().offline()) {
            if (Files.isRegularFile(file)) return file;
            throw new IOException(Errors.notHere(SafeUri.forMessage(url)));
        }
        store(file, get(url));
        return file;
    }

    private static Path file(String url, Cas cas) {
        return cas.root()
                .resolve("tools")
                .resolve("url")
                .resolve(Hashing.sha256Hex(SafeUri.withoutUserInfo(url).getBytes(StandardCharsets.UTF_8))
                        .substring(0, 40))
                .resolve(fileName(URI.create(url)));
    }

    private static byte[] get(String url) throws IOException, InterruptedException {
        String bare = SafeUri.withoutUserInfo(url);
        if (!bare.equals(url)) {
            RunNotices.warnOnce(
                    "tool-url-login:" + bare,
                    () -> "the login in the URL of " + SafeUri.forMessage(url) + " is not sent; remove it");
        }
        HttpResponse<byte[]> response = new Http().get(URI.create(bare));
        if (response.statusCode() == 404 || response.statusCode() == 410) {
            throw new NotServedException("fetching " + SafeUri.forMessage(url) + " returned " + response.statusCode());
        }
        if (response.statusCode() != 200) {
            throw new IOException("fetching " + SafeUri.forMessage(url) + " returned " + response.statusCode());
        }
        return response.body();
    }

    private static void store(Path file, byte[] body) throws IOException {
        Files.createDirectories(file.getParent());
        AtomicWrites.replace(file, body);
    }

    /** The URL's last path segment, so the tool sees the name the rule set is published under; {@code file} when it has none. */
    static String fileName(URI uri) {
        String path = uri.getPath() == null ? "" : uri.getPath();
        String name = path.substring(path.lastIndexOf('/') + 1);
        return name.isBlank() ? "file" : name;
    }
}
