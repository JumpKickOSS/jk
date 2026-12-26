// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.protocol;

import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.RepositoryRoute;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.BiFunction;
import org.jspecify.annotations.Nullable;

/**
 * The logins of a step's routed repositories ({@link RepositoryRoute}), handed to jk's own plugins
 * at run time, and the secrets a plugin's own table names ({@link #secret}), handed to it whoever
 * wrote it; never written into the step's spec, which a plan carries and a cache keeps.
 *
 * <p>In the pack's host the worker {@linkplain #install installs} a source the plugin's classes
 * ask while they read their spec. A forked plugin is started with {@code -D}{@value #PROPERTY}
 * {@code =}{@value #STDIN} and reads the logins from its standard input, one JSON line per
 * repository, before anything else: no argument, no variable and no file carries them. Either way
 * {@link #withLogin} gives a spec's route the login its repository has, and a route the spec wrote
 * a credential into, or one no login is handed for, stays as it is.
 */
public final class StepLogins {

    /** The system property that tells a forked plugin to read its logins from standard input. */
    public static final String PROPERTY = "jk.plugin.logins";

    /** {@link #PROPERTY}'s one value. */
    public static final String STDIN = "stdin";

    /** id and url to {@code {username or null, secret}}. */
    private static final AtomicReference<@Nullable BiFunction<String, String, @Nullable String @Nullable []>> SOURCE =
            new AtomicReference<>();

    /**
     * The id a secret of the plugin's own is handed under ({@code [java.jooq] jdbc-password}), its
     * key in place of the URL: no repository has a blank id.
     */
    public static final String SECRET = "";

    private StepLogins() {}

    /**
     * The logins source of this class loader: {@code (id, url) -> {username or null, secret}}, or
     * null for none. The pack's host installs one per in-host plugin loader, answering for the step
     * running on the asking thread. Null uninstalls.
     */
    public static void install(@Nullable BiFunction<String, String, @Nullable String @Nullable []> source) {
        SOURCE.set(source);
    }

    /** {@code route} with the login handed for its repository, when it carries none and one was handed. */
    public static RepositoryRoute withLogin(RepositoryRoute route) {
        if (route.secret() != null) return route;
        BiFunction<String, String, @Nullable String @Nullable []> source = SOURCE.get();
        if (source == null) return route;
        @Nullable
        String @Nullable [] login = source.apply(route.id(), route.url().toString());
        if (login == null || login.length != 2 || login[1] == null) return route;
        return new RepositoryRoute(
                route.id(), route.url(), login[0], login[1], route.proxy(), route.claims(), route.blocked());
    }

    /** The secret of the plugin's own handed under {@code key}, or null when none was. */
    public static @Nullable String secret(String key) {
        BiFunction<String, String, @Nullable String @Nullable []> source = SOURCE.get();
        @Nullable String @Nullable [] handed = source == null ? null : source.apply(SECRET, key);
        return handed == null || handed.length != 2 ? null : handed[1];
    }

    /** One login as a line of {@link #readFrom}'s input. */
    public static String line(String id, String url, @Nullable String username, String secret) {
        return JsonFields.object()
                .string("id", id)
                .string("url", url)
                .optionalString("username", username)
                .string("secret", secret)
                .finish();
    }

    /**
     * Installs the logins a forked plugin's standard input carries, when {@link #PROPERTY} says so:
     * read to its end once, at start, so nothing later reads them. A line without id, url or secret
     * is refused by its number, never its text.
     */
    public static void installFromStdinIfAsked() throws IOException {
        if (!STDIN.equals(System.getProperty(PROPERTY))) return;
        Map<String, @Nullable String[]> logins = readFrom(System.in);
        install((id, url) -> logins.get(id + "\n" + url));
    }

    static Map<String, @Nullable String[]> readFrom(InputStream in) throws IOException {
        Map<String, @Nullable String[]> out = new HashMap<>();
        List<String> lines = new ArrayList<>();
        try (BufferedReader r = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
            String l;
            while ((l = r.readLine()) != null) lines.add(l);
        }
        int n = 0;
        for (String l : lines) {
            n++;
            if (l.isBlank()) continue;
            String id = Jsonl.str(l, "id");
            String url = Jsonl.str(l, "url");
            String secret = Jsonl.str(l, "secret");
            if (id == null || url == null || secret == null) {
                throw new IOException("repository login without id, url or secret on line " + n);
            }
            out.put(id + "\n" + url, new @Nullable String[] {Jsonl.str(l, "username"), secret});
        }
        return out;
    }
}
