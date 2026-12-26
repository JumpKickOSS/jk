// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.DownloadOrigin;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.http.Http;
import cc.jumpkick.jdk.JdkCatalog;
import cc.jumpkick.jdk.JdkCatalogClient;
import cc.jumpkick.jdk.JdkLts;
import cc.jumpkick.jdk.JdkMirror;
import cc.jumpkick.jdk.JdkVendor;
import cc.jumpkick.m2.MavenSettings;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * toolchain/catalog for the {@code jdk} kind: the JetBrains JDK feed jk already reads ({@link
 * JdkCatalogClient}, its on-disk cache and mirror settings included), translated into jkd's catalog
 * entries. Vendor ids are the kind's ({@link JdkToolchain}); a feed row's
 * {@code package_to_java_home_prefix} is where the home sits in the unpacked archive, so nothing is
 * stripped. {@code JK_PACK_JDK_FEED} points at another feed (tests, mirrors). With a JDK mirror
 * configured ({@link JdkMirror}) each archive is the mirror's, as the feed is, under the mirror's id
 * as its login's realm; its digest stays the feed's.
 */
final class JdkCatalogs {

    /** How long jkd keeps an answer: the feed client's own TTL. */
    static final long TTL_MS = JdkCatalogClient.DEFAULT_TTL.toMillis();

    static final String FEED_ENV = "JK_PACK_JDK_FEED";

    private JdkCatalogs() {}

    static Map<String, Object> catalog(Map<String, Object> p) throws Exception {
        if (!JdkToolchain.KIND.equals(J.str(p, "kind"))) {
            throw new Rpc.Failure(Rpc.INVALID_PARAMS, "no catalog for toolchain kind " + J.str(p, "kind"));
        }
        String feed = ProcessEnv.get(FEED_ENV);
        URI uri = URI.create(feed == null || feed.isBlank() ? JdkCatalogClient.DEFAULT_FEED_URL : feed);
        JdkCatalogClient client = new JdkCatalogClient(
                new Http(), uri, JdkCatalogClient.defaultCachePath(), JdkCatalogClient.DEFAULT_TTL);
        List<Object> entries = entries(client.fetch(), J.map(p, "platform"), JdkMirror.current());
        return J.obj("entries", entries, "ttlMs", TTL_MS, "reads", mirrorFiles());
    }

    /** The files a mirror may be named in: jkd asks again once one changes, or its copy names the mirror that was. */
    private static List<Object> mirrorFiles() {
        List<Object> out = new ArrayList<>();
        out.add(JkDirs.userConfigFile().toAbsolutePath().toString());
        for (Path settings : MavenSettings.settingsFiles(BuildEnv.ambient())) {
            out.add(settings.toAbsolutePath().toString());
        }
        return out;
    }

    /**
     * The feed's rows for the platform (Go spellings: linux/darwin/windows, amd64/arm64) as catalog
     * entries, each archive where {@code mirror} serves it.
     */
    static List<Object> entries(JdkCatalog catalog, Map<String, Object> platform, JdkMirror mirror) {
        DownloadOrigin origin = mirror.origin();
        String os = J.str(platform, "os", "");
        String arch = J.str(platform, "arch", "");
        List<Object> out = new ArrayList<>();
        for (JdkCatalog.Entry e : catalog.entries()) {
            String eos = goOs(e.os());
            String earch = goArch(e.arch());
            String archive = archive(e.packageType());
            if (eos == null || earch == null || archive == null || e.preview()) continue;
            if (!os.isEmpty() && !os.equals(eos)) continue;
            if (!arch.isEmpty() && !arch.equals(earch)) continue;
            String home = e.javaHomeSubpath().replaceAll("/+$", "");
            String vendor = vendorId(e);
            boolean graalvm = vendor.startsWith(JdkToolchain.ORACLE_GRAALVM);
            out.add(J.obj(
                    "vendor",
                    vendor,
                    "version",
                    e.version(),
                    "channels",
                    JdkLts.isLtsMajor(e.majorVersion()) ? J.list("lts") : null,
                    "platform",
                    J.obj("os", eos, "arch", earch),
                    "features",
                    graalvm ? J.list(GraalLauncher.NAME) : null,
                    "named",
                    vendor.equals(JdkToolchain.ORACLE_GRAALVM) ? true : null,
                    "url",
                    mirror.map(e.url()).toString(),
                    "realm",
                    origin == null ? null : origin.credentialId(),
                    "sha256",
                    e.sha256() == null ? null : e.sha256().toLowerCase(Locale.ROOT),
                    "sizeBytes",
                    e.archiveSize() > 0 ? e.archiveSize() : null,
                    "archive",
                    archive,
                    // Every vendor's archive holds one directory (jdk-17.0.21+1/), which jk's
                    // installer lifted (ArchiveExtractor.root): the home is below it.
                    "stripComponents",
                    1,
                    "homeSubdir",
                    home.isEmpty() ? null : home));
        }
        return out;
    }

    private static final Pattern FOLDER_VENDOR = Pattern.compile("^(.+?)-\\d");

    /**
     * The kind's vendor id for a feed row: the vendor's own, or for one jk does not know its install
     * folder's name up to the version (temurin-25.0.1 → temurin). Oracle's GraalVM installs in
     * graalvm-jdk-25, which is no vendor's name.
     */
    static String vendorId(JdkCatalog.Entry e) {
        String known = JdkToolchain.vendorId(JdkVendor.fromFeed(e.vendor(), e.product()));
        if (known != null) return known;
        Matcher m = FOLDER_VENDOR.matcher(e.installFolderName());
        return m.find() ? m.group(1) : e.vendor().toLowerCase(Locale.ROOT).replace(' ', '-');
    }

    private static @Nullable String goOs(String os) {
        return switch (os.toLowerCase(Locale.ROOT)) {
            case "linux" -> "linux";
            case "macos", "darwin", "mac" -> "darwin";
            case "windows" -> "windows";
            default -> null;
        };
    }

    private static @Nullable String goArch(String arch) {
        return switch (arch.toLowerCase(Locale.ROOT)) {
            case "x86_64", "amd64", "x64" -> "amd64";
            case "aarch64", "arm64" -> "arm64";
            default -> null;
        };
    }

    private static @Nullable String archive(String packageType) {
        return switch (packageType.toLowerCase(Locale.ROOT)) {
            case "targz", "tar.gz" -> "tar.gz";
            case "tarxz", "tar.xz" -> "tar.xz";
            case "zip" -> "zip";
            default -> null;
        };
    }
}
