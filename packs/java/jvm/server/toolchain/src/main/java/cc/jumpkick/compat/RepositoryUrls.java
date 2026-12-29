// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.host.SafeUri;
import cc.jumpkick.model.RepositorySpec;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/** The URL of a repository an imported build declares. */
public final class RepositoryUrls {

    /** A property the build tool left as it was written: nothing gives it a value here. */
    private static final Pattern UNRESOLVED = Pattern.compile("\\$\\{[^}]+}");

    private RepositoryUrls() {}

    /**
     * {@code raw} as jk writes it, or null with a row in {@code report} when it is no URL. A URL that is
     * one but for the login in it is read without the login, which jk.toml never gets; {@code name} is what
     * jk.toml calls the repository.
     */
    public static @Nullable URI read(String name, String raw, ImportReport.Builder report) {
        String url = raw.trim();
        String bare = SafeUri.withoutUserInfo(url);
        String unset = "";
        Matcher m = UNRESOLVED.matcher(url);
        while (m.find()) unset += (unset.isEmpty() ? "" : ", ") + m.group();
        if (!unset.isEmpty()) unset = ": " + unset + " has no value here";
        try {
            return RepositorySpec.normalizedUrl(new URI(url));
        } catch (URISyntaxException withLogin) {
            try {
                URI uri = RepositorySpec.normalizedUrl(new URI(bare));
                report.warning(
                        "repository " + name + " at " + SafeUri.forMessage(url) + " is written without the login in its"
                                + " URL" + unset + "; `jk repo login " + name + " --url " + uri + "` stores one");
                return uri;
            } catch (URISyntaxException e) {
                report.warning("repository URL " + SafeUri.forMessage(url) + " is not a valid URI; skipped" + unset);
                return null;
            }
        }
    }
}
