// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.plugin.protocol.StepLogins;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.function.BiFunction;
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

    /**
     * The logins of the repositories a lock-closure spec routes its plugin to ({@code repository}
     * lines, which carry none), looked up by {@code login} (the pack host's own lookup, {@link Resolutions#credsLookup}), for the plugin of
     * jk's own that resolves the closure here: by {@code id + "\n" + url} as {@code {username or
     * null, secret}}, handed to it in memory or on its standard input ({@link PluginFork#run}).
     */
    static Map<String, String[]> ofSpec(Path spec, BiFunction<String, URI, RepoCredential> login) throws IOException {
        Map<String, String[]> out = new LinkedHashMap<>();
        for (String line : Files.readAllLines(spec, StandardCharsets.UTF_8)) {
            if (!"repository".equals(Jsonl.str(line, "t"))) continue;
            String id = Jsonl.str(line, "id");
            String url = Jsonl.str(line, "url");
            if (id == null || url == null || Jsonl.str(line, "secret") != null) continue;
            URI u;
            try {
                u = URI.create(url);
            } catch (IllegalArgumentException e) {
                continue;
            }
            RepoCredential found;
            try {
                found = login.apply(id, u);
            } catch (RuntimeException unresolved) {
                // The repository is asked without it; its 401 alone would not say why.
                RunNotices.warnOnce(
                        "repo-credential-unread:" + id + " " + url,
                        () -> "jk: warning: " + id + ": no login sent: " + unresolved.getMessage());
                continue;
            }
            if (found.isAnonymous()) found = hostLogin(JkDirs.creds(), u);
            switch (found) {
                case RepoCredential.Basic b -> out.put(id + "\n" + url, new String[] {b.username(), b.password()});
                case RepoCredential.Bearer b -> out.put(id + "\n" + url, new String[] {null, b.token()});
                case RepoCredential.Anonymous a -> {}
            }
        }
        return out;
    }

    /**
     * The login jkd's store keeps for {@code url}'s host ({@code <creds>/host/<host>[_<port>]}, the
     * file {@code internal/creds} reads: the scheme and the origins it is bound to, then the
     * username and password, or the token), when it is bound to {@code url}'s origin and only its
     * owner may read it: what jkd itself would send there, which the pack host's own lookup (keyed
     * by repository id) does not find. Anonymous otherwise.
     */
    static RepoCredential hostLogin(Path creds, URI url) {
        String host = url.getHost();
        if (host == null) return RepoCredential.ANONYMOUS;
        String name = (url.getPort() > 0 ? host + "_" + url.getPort() : host).toLowerCase(Locale.ROOT);
        Path file = creds.resolve("host").resolve(name);
        try {
            if (!Files.isRegularFile(file) || !ownerOnly(file)) return RepoCredential.ANONYMOUS;
            List<String> lines = Files.readAllLines(file, StandardCharsets.UTF_8);
            if (lines.isEmpty()) return RepoCredential.ANONYMOUS;
            String[] head = lines.getFirst().strip().split("\\s+");
            List<URI> origins = new ArrayList<>();
            for (int i = 1; i < head.length; i++) {
                if (head[i].equals("keychain")) return RepoCredential.ANONYMOUS;
                origins.add(URI.create(head[i]));
            }
            if (origins.isEmpty()) origins.add(URI.create("https://" + url.getRawAuthority()));
            if (origins.stream().noneMatch(o -> RepositorySpec.sameOrigin(o, url))) return RepoCredential.ANONYMOUS;
            String first = lines.size() > 1 ? lines.get(1).strip() : "";
            if (head[0].equals("bearer") && !first.isEmpty()) return new RepoCredential.Bearer(first);
            if (head[0].equals("basic") && !first.isEmpty()) {
                return new RepoCredential.Basic(first, lines.size() > 2 ? lines.get(2) : "");
            }
        } catch (IOException | IllegalArgumentException unreadable) {
            Log.warn("pack-host: the login file for " + name + " was not used: "
                    + unreadable.getClass().getSimpleName());
        }
        return RepoCredential.ANONYMOUS;
    }

    /** Whether only its owner may read {@code file} (always, where the file system keeps no POSIX modes). */
    private static boolean ownerOnly(Path file) throws IOException {
        if (!file.getFileSystem().supportedFileAttributeViews().contains("posix")) return true;
        var perms = Files.getPosixFilePermissions(file);
        for (var p : perms) if (p.name().startsWith("GROUP") || p.name().startsWith("OTHERS")) return false;
        return true;
    }
}
