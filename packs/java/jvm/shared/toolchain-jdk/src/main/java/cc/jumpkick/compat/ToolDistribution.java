// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HexFormat;
import java.util.Locale;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * A downloadable tool distribution. The tool's resolver produces these; the {@code ToolInstaller}
 * consumes them.
 *
 * <p>{@link #sha256} is the pin a wrapper's {@code distributionSha256Sum} or Node's {@code
 * SHASUMS256.txt} supplies, {@link #sha512} (hex) the one an npm registry's {@code dist.integrity}
 * does. With neither, the installer verifies the archive against a digest accepted for it earlier,
 * else the first {@link BuildTool#publishedChecksums() sidecar} the tool's publisher puts beside
 * it, and refuses the archive when none is available unless the run accepts it by name.
 *
 * <p>{@link #installKey} is null for a distribution jk chose (its default, a version a manifest
 * names, a wrapper that names the official distribution of a version): those are installed under
 * {@code <tools>/<slug>/<version>} and shared by every project. A distribution whose URL a
 * repository chose (a wrapper's {@code distributionUrl} on any other host or path) carries a key
 * made of its URL's host and its pinned sha256, or a hash of its URL when it pins none ({@link
 * #wrapperKey}): it is installed under {@code <tools>/<slug>-wrapper/<key>} and reused only by a
 * project whose wrapper names that same digest (or URL), never by one that asks for the version.
 */
public record ToolDistribution(
        BuildTool tool,
        String version,
        URI downloadUri,
        String archiveType,
        @Nullable String sha256,
        @Nullable String sha512,
        @Nullable String installKey) {

    public ToolDistribution {
        Objects.requireNonNull(tool, "tool");
        Objects.requireNonNull(version, "version");
        Objects.requireNonNull(downloadUri, "downloadUri");
        Objects.requireNonNull(archiveType, "archiveType");
        if (!archiveType.equals("zip") && !archiveType.equals("tar.gz")) {
            throw new IllegalArgumentException("unsupported archive type: " + archiveType);
        }
        if (installKey != null && ToolRegistry.invalidVersion(installKey) != null) {
            throw new IllegalArgumentException("install key is not a single directory name: " + installKey);
        }
    }

    public ToolDistribution(
            BuildTool tool,
            String version,
            URI downloadUri,
            String archiveType,
            @Nullable String sha256,
            @Nullable String sha512) {
        this(tool, version, downloadUri, archiveType, sha256, sha512, null);
    }

    public ToolDistribution(BuildTool tool, String version, URI downloadUri, String archiveType) {
        this(tool, version, downloadUri, archiveType, null, null, null);
    }

    public ToolDistribution(
            BuildTool tool, String version, URI downloadUri, String archiveType, @Nullable String sha256) {
        this(tool, version, downloadUri, archiveType, sha256, null, null);
    }

    /**
     * The install key of a distribution at {@code uri}, a URL a repository chose: {@code
     * <host>-sha256-<pin>} when it pins a sha256 (which must be 64 hex digits), else {@code
     * <host>-url-<the first 32 hex digits of the URL's sha256>}. The host is lower-cased, with
     * anything but letters, digits, dots and dashes made {@code _} ({@code file} for a file: URL).
     */
    public static String wrapperKey(URI uri, @Nullable String sha256) {
        String host = uri.getHost() == null ? uri.getScheme() == null ? "local" : uri.getScheme() : uri.getHost();
        if (uri.getPort() >= 0) host = host + "_" + uri.getPort();
        host = host.toLowerCase(Locale.ROOT).replaceAll("[^a-z0-9.-]", "_");
        if (host.isEmpty() || host.startsWith(".")) host = "_" + host;
        if (sha256 != null) {
            String pin = sha256.trim().toLowerCase(Locale.ROOT);
            if (!pin.matches("[0-9a-f]{64}")) {
                throw new IllegalArgumentException("distributionSha256Sum is not a sha256 (64 hex digits): " + sha256);
            }
            return host + "-sha256-" + pin;
        }
        try {
            byte[] d = MessageDigest.getInstance("SHA-256")
                    .digest(uri.toString().getBytes(StandardCharsets.UTF_8));
            return host + "-url-" + HexFormat.of().formatHex(d).substring(0, 32);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }
}
