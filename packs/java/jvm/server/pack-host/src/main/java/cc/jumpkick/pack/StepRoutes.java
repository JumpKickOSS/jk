// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.StepRepositories;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The routed remote repositories a plugin step that declares the {@code repositories} input
 * receives (Quarkus's resolver, which reads the closure the lock pins and asks these for a file
 * it lacks), as the plan writes them into the step's spec: each repository's id, the URL jk
 * opens for it, its proxy (without a user) and the groups it claims. A credential is never written into a plan, which jkd keeps and
 * shows: the action names the repositories ({@link #logins}), and the worker asks jkd for their
 * logins as the step runs and hands them to jk's own plugin by a channel of their own ({@link
 * RepositoryLogins}).
 */
final class StepRoutes {

    private StepRoutes() {}

    /** The spec's rows and the action-key token of the declared set. */
    record Routes(List<Object> spec, String token) {
        /** Adds the rows to a step's {@code routes} and the token to its {@code keyed} tools. */
        void into(List<Object> routes, List<String> keyed) {
            routes.addAll(spec);
            keyed.add("repositories=" + token);
        }
    }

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
                    route.proxy() == null ? null : withoutUser(route.proxy()),
                    "claims",
                    route.claimsText(),
                    "blocked",
                    RepositoryRoute.claimsText(route.blocked())));
        }
        return new Routes(rows, r.token());
    }

    /**
     * The action's {@code logins} (protocol LoginRef) for the routes the plan wrote ({@link #of}'s
     * rows): each repository's id as the realm jkd keeps its login under, and the URL the step's
     * resolver opens. The worker asks jkd for those logins while the step runs ({@link
     * RepositoryLogins}); {@code withheld} for a third-party plugin's step, whose code the user trusted
     * to run, not with a login: jkd then says only whether one exists. A file repository takes no
     * login and is left out. Null when no route is left.
     */
    static @Nullable List<Object> logins(List<Object> routes, boolean withheld) {
        if (routes.isEmpty()) return null;
        List<Object> out = new ArrayList<>();
        for (Object o : routes) {
            if (!(o instanceof Map<?, ?> r) || !remote(String.valueOf(r.get("url")))) continue;
            out.add(J.obj(
                    "realm",
                    String.valueOf(r.get("id")),
                    "url",
                    String.valueOf(r.get("url")),
                    "withheld",
                    withheld ? true : null));
        }
        return out.isEmpty() ? null : out;
    }

    /** Whether a route's URL is one a login is sent to: http or https (a file repository takes none). */
    static boolean remote(String url) {
        String u = url.toLowerCase(Locale.ROOT);
        return u.startsWith("https://") || u.startsWith("http://");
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
