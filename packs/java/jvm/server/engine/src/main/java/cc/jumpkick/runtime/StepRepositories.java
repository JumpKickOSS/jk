// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.ProxyEnvironment;
import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.repo.RepoGroup;
import java.net.URI;
import java.util.List;

/**
 * The remote repositories a plugin step's {@code repositories} input hands its worker, for a caller
 * outside this package (jkd's Java pack): {@link PluginRepositories} over a repository group in
 * hand, each URL routed through Central's failover and the proxy jk's own downloads take.
 */
public final class StepRepositories {

    private StepRepositories() {}

    /** {@code group}'s routes and the token of its declared set (names and URLs, never a credential). */
    public record Routes(List<RepositoryRoute> routes, String token) {}

    public static Routes of(RepoGroup group) {
        ProxyEnvironment proxies = ProxyEnvironment.ambient();
        PluginRepositories r =
                PluginRepositories.of(group, CentralMirror.standard()::route, url -> proxies.proxyUrl(url)
                        .map(URI::create)
                        .orElse(null));
        return new Routes(r.routes(), r.token());
    }
}
