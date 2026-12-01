// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.BuildTool;
import cc.jumpkick.compat.DistMirrors;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolRegistry;
import cc.jumpkick.compat.WrapperDistribution;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import java.util.Properties;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Picks the Maven distribution: the wrapper's {@code distributionUrl} when the project has one,
 * else the newest Maven 3.9.x jk knows — or the higher floor the POM's enforcer rule states
 * ({@link EnforcerMavenVersion}), so a repo that requires a newer Maven is not run on an older one.
 */
public final class MavenResolver {

    /**
     * The newest Maven 3.9.x jk knows: the release the Maven spy ({@code clients/maven-spy})
     * compiles against, moved together with that pin.
     */
    public static final String DEFAULT_VERSION = "3.9.16";

    /** Apache Maven's own distribution zips, published to Central like any other artifact. */

    // apache-maven-<version>-bin.<zip|tar.gz>
    private static final Pattern FILENAME_VERSION = Pattern.compile("apache-maven-(?<v>[^/]+)-bin\\.(?:zip|tar\\.gz)$");

    public ToolDistribution resolve(Path projectDir) throws IOException {
        Path wrapperProps = projectDir.resolve(".mvn/wrapper/maven-wrapper.properties");
        if (Files.exists(wrapperProps)) {
            ToolDistribution fromWrapper = fromWrapperProperties(wrapperProps);
            if (fromWrapper != null) return fromWrapper;
        }
        return defaultDistribution(projectDir);
    }

    public static ToolDistribution defaultDistribution() {
        return distributionFor(DEFAULT_VERSION);
    }

    /**
     * The default for a project with no wrapper: {@link #DEFAULT_VERSION}, or the enforcer's floor
     * when the POM asks for a newer Maven than that.
     */
    static ToolDistribution defaultDistribution(Path projectDir) {
        String floor = EnforcerMavenVersion.minimum(projectDir);
        boolean above = floor != null && Versions.compare(floor, DEFAULT_VERSION) > 0;
        return distributionFor(above ? floor : DEFAULT_VERSION);
    }

    /** The distribution for an explicit Maven version; blank means {@link #DEFAULT_VERSION}. */
    public static ToolDistribution distributionFor(@Nullable String version) {
        String v = version == null || version.isBlank() ? DEFAULT_VERSION : ToolRegistry.requireVersion(version);
        URI uri = DistMirrors.base(DistMirrors.Dist.MAVEN)
                .resolve("org/apache/maven/apache-maven/" + v + "/apache-maven-" + v + "-bin.zip");
        return new ToolDistribution(BuildTool.MAVEN, v, uri, "zip");
    }

    static @Nullable ToolDistribution fromWrapperProperties(Path file) throws IOException {
        Properties props = new Properties();
        try (var in = Files.newInputStream(file)) {
            props.load(in);
        }
        String url = props.getProperty("distributionUrl");
        if (url == null || url.isBlank()) return null;
        URI uri = WrapperDistribution.secureUrl(url, file);
        String archiveType = url.endsWith(".tar.gz") ? "tar.gz" : "zip";
        String version = parseVersion(uri).orElse("wrapper");
        if (ToolRegistry.invalidVersion(version) != null) {
            throw new IOException("wrapper distribution version is not a single directory name: " + version);
        }
        String sha256 = props.getProperty("distributionSha256Sum");
        String pin = sha256 == null || sha256.isBlank() ? null : sha256.trim();
        return new ToolDistribution(
                BuildTool.MAVEN, version, uri, archiveType, pin, null, installKey(uri, version, pin, file));
    }

    /**
     * Null when {@code uri} is Apache Maven's own distribution of {@code version} (zip or tar.gz,
     * in Central, by either of its hosts, or the Maven mirror the user configured): it shares jk's install of that version,
     * its pin held to the digest that install was verified with. Else the repository chose the
     * archive, and it is installed and reused by its host and digest alone.
     */
    static @Nullable String installKey(URI uri, String version, @Nullable String pin, Path file) throws IOException {
        if (version.matches("[A-Za-z0-9._+-]+")) { // a version that makes no plain URL names no official file
            String rel = "org/apache/maven/apache-maven/" + version + "/apache-maven-" + version + "-bin.";
            URI mirror = DistMirrors.base(DistMirrors.Dist.MAVEN);
            List<URI> candidates = new ArrayList<>();
            for (String ext : List.of("zip", "tar.gz")) {
                candidates.add(mirror.resolve(rel + ext));
                // Central itself, by either of its hosts (RepositorySpec.isCentralHost), over https.
                if ("https".equalsIgnoreCase(uri.getScheme())
                        && RepositorySpec.isCentralHost(uri.getHost())
                        && uri.getPort() < 0) {
                    candidates.add(
                            URI.create("https://" + uri.getHost() + "/maven2/").resolve(rel + ext));
                }
            }
            if (WrapperDistribution.namesOneOf(uri, candidates.toArray(URI[]::new))) return null;
        }
        try {
            return ToolDistribution.wrapperKey(uri, pin);
        } catch (IllegalArgumentException e) {
            throw new IOException(file + ": " + e.getMessage(), e);
        }
    }

    static Optional<String> parseVersion(URI uri) {
        String path = uri.getPath();
        if (path == null) return Optional.empty();
        Matcher m = FILENAME_VERSION.matcher(path);
        return m.find() ? Optional.of(m.group("v")) : Optional.empty();
    }
}
