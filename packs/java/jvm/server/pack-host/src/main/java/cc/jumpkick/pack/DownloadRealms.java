// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.DistMirrors;
import cc.jumpkick.compat.DownloadOrigin;
import cc.jumpkick.jdk.JdkMirror;
import java.net.URI;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * Whose login a download jkd sends needs: the id of the mirror the user's configuration or Maven's
 * {@code settings.xml} puts in the place of a tool's or a JDK's public host. jkd looks the login up
 * under that id (its store, else {@code creds/lookup}) and sends it to the mirror's origin alone.
 */
final class DownloadRealms {

    private DownloadRealms() {}

    /** The id of the mirror {@code uri} is under, or null for any other address. */
    static @Nullable String of(URI uri) {
        List<Supplier<@Nullable DownloadOrigin>> mirrors = new ArrayList<>();
        mirrors.add(() -> JdkMirror.current().origin());
        for (DistMirrors.Dist dist : DistMirrors.Dist.values()) {
            mirrors.add(() -> {
                DownloadOrigin origin = DistMirrors.origin(dist);
                return origin.url().toString().equals(dist.publicBase()) ? null : origin;
            });
        }
        for (Supplier<@Nullable DownloadOrigin> mirror : mirrors) {
            DownloadOrigin origin;
            try {
                origin = mirror.get();
            } catch (IllegalStateException unset) {
                // A mirror whose URL names an unset variable: said where a download asks for it.
                continue;
            }
            if (origin != null && origin.holds(uri)) return origin.credentialId();
        }
        return null;
    }
}
