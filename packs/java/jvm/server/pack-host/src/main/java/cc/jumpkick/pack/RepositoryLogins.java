// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.protocol.StepLogins;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The logins of a plugin step's routed repositories ({@link StepRoutes}), which the plan carries
 * without: the worker asks jkd for them as the step runs ({@code worker/logins}; jkd answers only
 * for the registries the action declared, from its store or this pack's lookup with the job's
 * environment), and hands them to jk's own plugin in memory when it runs in this JVM, on its
 * standard input when it forks ({@link StepLogins}). A declared (third-party) plugin's step is
 * never handed one: jkd says only whether a login exists, and a step whose repository has one is
 * refused, naming it, rather than run without it.
 */
final class RepositoryLogins {

    private RepositoryLogins() {}

    /**
     * What jkd answered: the logins by {@code id + "\n" + url} as {@code {username or null,
     * secret}}, and the repositories whose login jkd withheld (a declared plugin's).
     */
    record Handed(Map<String, String[]> logins, List<String> withheld) {
        static final Handed NONE = new Handed(Map.of(), List.of());
    }

    /**
     * Asks jkd for the logins of the repositories {@code spec} routes the step to, as the action
     * declared them ({@code realm} the repository's id, {@code url} the URL its resolver opens);
     * nothing is asked for a step that routes to none.
     */
    static Handed ask(PackWorkerMain.Exec x, Map<String, Object> spec, boolean declared) throws InterruptedException {
        List<Map<String, Object>> routes = J.maps(spec, "repositories");
        if (routes.isEmpty()) return Handed.NONE;
        List<Object> asked = new ArrayList<>();
        for (Map<String, Object> r : routes) {
            if (!StepRoutes.remote(J.str(r, "url", ""))) continue;
            asked.add(
                    J.obj("realm", J.str(r, "id", ""), "url", J.str(r, "url", ""), "withheld", declared ? true : null));
        }
        if (asked.isEmpty()) return Handed.NONE;
        return handed(x.rpc.call("worker/logins", J.obj("exec", x.exec, "logins", asked)));
    }

    /** jkd's answer to worker/logins, read. */
    static Handed handed(Map<String, Object> answer) {
        Map<String, String[]> logins = new LinkedHashMap<>();
        List<String> withheld = new ArrayList<>();
        for (Map<String, Object> l : J.maps(answer, "logins")) {
            String realm = J.str(l, "realm", "");
            if (J.bool(l, "withheld")) {
                withheld.add(realm);
                continue;
            }
            String secret = J.str(l, "secret");
            if (secret == null || secret.isEmpty()) continue;
            String user = "basic".equals(J.str(l, "scheme")) ? J.str(l, "username") : null;
            logins.put(realm + "\n" + J.str(l, "url", ""), new String[] {user, secret});
        }
        return new Handed(Map.copyOf(logins), List.copyOf(withheld));
    }

    /**
     * Why the step may not run with what jkd handed, or null: a declared plugin's repository has a
     * login (third-party plugins are not given logins), said as the step's failure. The grant that
     * would let a trusted plugin have one repository's login is not built.
     */
    static @Nullable String refusal(String plugin, String step, boolean declared, Handed handed) {
        if (!declared || handed.withheld().isEmpty()) return null;
        return "plugin " + plugin + "'s step " + step + " needs the login for " + String.join(", ", handed.withheld())
                + "; third-party plugins are not given logins, so nothing of the step ran (its resolver would"
                + " ask that repository without one)";
    }

    /** {@code logins} as the lines a forked plugin reads from its standard input ({@link StepLogins}). */
    static String stdin(Map<String, String[]> logins) {
        StringBuilder b = new StringBuilder();
        for (Map.Entry<String, String[]> e : logins.entrySet()) {
            int nl = e.getKey().indexOf('\n');
            b.append(StepLogins.line(
                            e.getKey().substring(0, nl),
                            e.getKey().substring(nl + 1),
                            e.getValue()[0],
                            e.getValue()[1]))
                    .append('\n');
        }
        return b.toString();
    }
}
