// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.http.Http;
import java.io.IOException;
import java.util.Objects;

/**
 * Non-interactive {@code jk jdk install}: catalog resolve, download, extract. Progress via
 * {@link JdkInstallListener}; CLI owns prompts. Distinct from {@link JdkEnsure} (sync path).
 */
public final class JdkService {

    private final boolean jdkVerb;

    /** The service for automatic provisioning; see {@link JdkInstaller#JdkInstaller}. */
    public JdkService() {
        this(false);
    }

    private JdkService(boolean jdkVerb) {
        this.jdkVerb = jdkVerb;
    }

    /**
     * Install a resolved catalog entry, emitting progress to {@code listener}. Owns the {@code
     * download} + {@code extract} plan:
     *
     * <ol>
     *   <li>Unless {@code refresh}, short-circuit when the entry is already installed — emit {@link
     *       JdkInstallListener#onAlreadyInstalled} and return the existing install.
     *   <li>Otherwise download (streaming byte counts to {@link
     *       JdkInstallListener#onDownloadProgress}), extract, and emit {@link
     *       JdkInstallListener#onInstalled}.
     * </ol>
     *
     * Writes nothing to stdout/stderr — all rendering is the listener's job.
     */
    public InstalledJdk install(
            JdkCatalog.Entry entry, JdkRegistry registry, boolean refresh, JdkInstallListener listener)
            throws IOException, InterruptedException {
        Objects.requireNonNull(entry, "entry");
        Objects.requireNonNull(registry, "registry");
        JdkInstallListener l = listener != null ? listener : JdkInstallListener.NO_OP;

        JdkInstaller installer =
                jdkVerb ? JdkInstaller.forJdkVerb(new Http(), registry) : new JdkInstaller(new Http(), registry);
        InstalledJdk already = refresh ? null : installer.alreadyInstalled(entry);
        if (already != null) {
            l.onAlreadyInstalled(already);
            return already;
        }

        String label = displayLabel(entry);
        long total = entry.archiveSize();
        l.onDownloadStart(label, total);
        JdkInstaller.DownloadedArchive archive = installer.download(entry, read -> l.onDownloadProgress(read, total));
        l.onExtractStart(label);
        InstalledJdk installed = installer.extractInstalled(entry, archive);
        l.onInstalled(installed);
        return installed;
    }

    /**
     * The human-readable JDK label used in progress + result lines, e.g. {@code "Temurin 26"}.
     *
     * <p>Product and major only. The vendor is dropped because it is redundant next to the product
     * every time — "Eclipse Temurin", "Oracle GraalVM", "Amazon Corretto" — and those seven or eight
     * extra columns come straight off the one line a download has to fit in.
     */
    public static String displayLabel(JdkCatalog.Entry entry) {
        return entry.product() + " " + entry.majorVersion();
    }
}
