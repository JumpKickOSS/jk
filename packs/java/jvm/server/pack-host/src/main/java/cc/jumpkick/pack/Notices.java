// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.SafeUri;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;

/**
 * What jk's code has to tell the user while it answers one request ({@link RunNotices}: a script
 * that will not run, a login not sent), as warning diagnostics: in the answer of a planning
 * request, so a plan jkd reuses says them again, and as an execution's events. Without this they went
 * to the process log, which nobody who can act on them reads.
 */
final class Notices {

    /** The methods whose answers carry diagnostics to the user. */
    private static final Set<String> ANSWERS_DIAGNOSTICS =
            Set.of("member/read", "deps/resolve", "plan/actions", "deps/tree", "deps/outdated", "tool/resolve");

    /** The method jkd asks for a login with, while the request that fetches is still being answered. */
    private static final String LOGIN = "creds/lookup";

    /**
     * What looking a login up said (it was not sent, and why), by workspace root, until the next
     * answer that carries diagnostics: the resolve whose fetch asked for it, still running.
     */
    private static final Map<String, Set<Map<String, Object>>> OF_LOGINS = new ConcurrentHashMap<>();

    private Notices() {}

    /** {@code body} as a run of its own, each notice it says given to {@code said} as a diagnostic, once. */
    static <T> T to(Consumer<Map<String, Object>> said, Callable<T> body) throws Exception {
        IoLedger run = new IoLedger();
        RunNotices.openSink(run, (code, message) -> said.accept(diagnostic(code, message)));
        try {
            return SessionContext.where(SessionContext.current().withIo(run), body);
        } finally {
            RunNotices.closeSink(run);
        }
    }

    /** {@code method}'s answer, with what was said while it was made among its diagnostics. */
    static Object answering(String method, Callable<Object> body) throws Exception {
        String root = Objects.requireNonNullElse(Rpc.requestRoot(), "");
        if (method.equals(LOGIN)) {
            return to(
                    d -> OF_LOGINS
                            .computeIfAbsent(root, r -> ConcurrentHashMap.newKeySet())
                            .add(d),
                    body);
        }
        if (!ANSWERS_DIAGNOSTICS.contains(method)) return body.call();
        List<Object> said = Collections.synchronizedList(new ArrayList<>());
        Object answer = to(said::add, body);
        Set<Map<String, Object>> logins = OF_LOGINS.remove(root);
        if (logins != null) logins.stream().filter(d -> !said.contains(d)).forEach(said::add);
        if (said.isEmpty() || !(answer instanceof Map<?, ?> m)) return answer;
        // A copy: the answer may be one the host keeps for the next request.
        Map<String, Object> out = J.obj();
        m.forEach((k, v) -> out.put(String.valueOf(k), v));
        List<Object> all = new ArrayList<>();
        if (out.get("diagnostics") instanceof List<?> own) all.addAll(own);
        synchronized (said) {
            all.addAll(said);
        }
        out.put("diagnostics", all);
        return out;
    }

    /** A notice's key names what it is about after its first colon; what is before it is its kind. */
    private static Map<String, Object> diagnostic(String key, String message) {
        int about = key.indexOf(':');
        String text = message.startsWith(LOG_PREFIX) ? message.substring(LOG_PREFIX.length()) : message;
        text = SafeUri.inText(text);
        return J.obj(
                "severity", "warning", "code", "java:" + (about < 0 ? key : key.substring(0, about)), "message", text);
    }

    /** How some notices start, worded for a log line. */
    private static final String LOG_PREFIX = "jk: warning: ";
}
