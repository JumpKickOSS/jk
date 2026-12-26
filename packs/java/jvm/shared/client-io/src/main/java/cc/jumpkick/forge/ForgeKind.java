// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.forge;

import java.net.URI;
import java.util.Locale;
import java.util.Optional;

/** Git forge software kind (the host is separate): which forge a package registry's host belongs to. */
public enum ForgeKind {
    GITHUB,
    GITLAB,
    /** Gitea and its forks (Forgejo, Codeberg). */
    GITEA,
    BITBUCKET;

    /** The forge's name as {@code jk auth} spells it: {@code github}. */
    public String id() {
        return name().toLowerCase(Locale.ROOT);
    }

    /** REST API base for a concrete host. */
    public URI apiBase(String host) {
        return switch (this) {
            // github.com → api.github.com; GHE → https://HOST/api/v3
            case GITHUB ->
                host.equals("github.com")
                        ? URI.create("https://api.github.com")
                        : URI.create("https://" + host + "/api/v3");
            case GITLAB -> URI.create("https://" + host + "/api/v4");
            case GITEA -> URI.create("https://" + host + "/api/v1");
            case BITBUCKET -> URI.create("https://api.bitbucket.org/2.0");
        };
    }

    /** The forge a public instance's host runs. */
    public static Optional<ForgeKind> inferFromHost(String host) {
        return switch (host) {
            case "github.com" -> Optional.of(GITHUB);
            case "gitlab.com" -> Optional.of(GITLAB);
            case "codeberg.org" -> Optional.of(GITEA);
            case "bitbucket.org" -> Optional.of(BITBUCKET);
            default -> Optional.empty();
        };
    }
}
