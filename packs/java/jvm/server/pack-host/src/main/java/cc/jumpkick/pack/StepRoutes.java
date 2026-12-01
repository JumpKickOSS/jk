// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.StepRepositories;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.ArrayList;
import java.util.List;

/**
 * The routed remote repositories a plugin step that declares the {@code repositories} input
 * receives (Quarkus's resolver, which reads the closure the lock pins and asks these for a file
 * it lacks), as the plan writes them into the step's spec: each repository's id, the URL jk
 * opens for it and its proxy (without a user). A credential is never written into a plan, which jkd keeps and
 * shows: a repository that needs one is handed without it, and a file only it serves fails the
 * step naming that repository rather than leaking its secret.
 */
final class StepRoutes {

    private StepRoutes() {}

    /** The spec's rows and the action-key token of the declared set. */
    record Routes(List<Object> spec, String token) {}

    static Routes of(RepoGroup group) {
        StepRepositories.Routes r = StepRepositories.of(group);
        List<Object> rows = new ArrayList<>();
        for (RepositoryRoute route : r.routes()) {
            rows.add(J.obj(
                    "id",
                    route.id(),
                    "url",
                    route.url().toString(),
                    "proxy",
                    route.proxy() == null ? null : withoutUser(route.proxy())));
        }
        return new Routes(rows, r.token());
    }

    /** A proxy URL without its user and password, which a plan never carries. */
    static String withoutUser(URI proxy) {
        if (proxy.getRawUserInfo() == null) return proxy.toString();
        try {
            return new URI(proxy.getScheme(), null, proxy.getHost(), proxy.getPort(), proxy.getPath(), null, null)
                    .toString();
        } catch (URISyntaxException e) {
            return proxy.getScheme() + "://" + proxy.getHost() + (proxy.getPort() > 0 ? ":" + proxy.getPort() : "");
        }
    }
}
