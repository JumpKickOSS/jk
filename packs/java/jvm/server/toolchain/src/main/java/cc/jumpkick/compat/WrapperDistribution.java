// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.host.SafeUri;
import cc.jumpkick.model.RepositorySpec;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.nio.file.Path;
import java.util.Locale;
import java.util.Objects;

/**
 * The {@code distributionUrl} a Maven or Gradle wrapper names, admitted only over a transport
 * nobody on the network path can rewrite, or from this machine's own disk. The archive it points
 * at is executed, so a plaintext {@code http://} URL is refused unless the host is this machine's
 * loopback interface — a local mirror or a test stub has no network path to sit on. A {@code
 * file:} URL is an offline mirror; the installer holds it to the same digest requirement as a
 * download (a pin, or the publisher's checksum file beside the archive).
 */
public final class WrapperDistribution {

    private WrapperDistribution() {}

    /**
     * {@code url} as a URI, or an {@link IOException} naming the wrapper file, the URL and what
     * would be accepted when the URL is plaintext over the network or uses a scheme the installer
     * cannot fetch from.
     */
    public static URI secureUrl(String url, Path wrapperFile) throws IOException {
        String trimmed = url.trim();
        URI uri;
        try {
            uri = new URI(trimmed);
        } catch (URISyntaxException e) {
            throw new IOException(
                    "distributionUrl in " + wrapperFile + " is not a URL: " + SafeUri.forMessage(trimmed));
        }
        String scheme = uri.getScheme() == null ? "" : uri.getScheme().toLowerCase(Locale.ROOT);
        switch (scheme) {
            case "https", "file" -> {
                return Objects.requireNonNull(SafeUri.withoutUserInfo(uri));
            }
            case "http" -> {
                if (RepositorySpec.loopback(uri.getHost())) return Objects.requireNonNull(SafeUri.withoutUserInfo(uri));
                throw new IOException("distributionUrl in "
                        + wrapperFile
                        + " uses plain http ("
                        + SafeUri.forMessage(uri)
                        + "); change it to https:// or a loopback mirror");
            }
            default ->
                throw new IOException("distributionUrl in "
                        + wrapperFile
                        + " ("
                        + SafeUri.forMessage(trimmed)
                        + ") has an unsupported scheme; use https://, file:// or http:// on a loopback host");
        }
    }

    /**
     * Whether {@code uri}, a wrapper's distribution URL, names one of {@code candidates} exactly
     * (over https, or a user-configured mirror's own scheme): the official distribution of a
     * version, or the same file at the mirror the user configured for that tool. Only such a URL
     * shares the install jk keeps for the version; any other is keyed by its digest ({@link
     * ToolDistribution#wrapperKey}).
     */
    public static boolean namesOneOf(URI uri, URI... candidates) {
        if (uri.getRawQuery() != null || uri.getRawFragment() != null || uri.getRawUserInfo() != null) return false;
        String u = uri.normalize().toString();
        for (URI c : candidates) {
            if (c != null && u.equals(c.normalize().toString())) return true;
        }
        return false;
    }
}
