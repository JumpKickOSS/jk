// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.model.MirrorOf;
import cc.jumpkick.model.ObjectStoreConfig;
import cc.jumpkick.model.RepositoryMirror;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.RepositorySpec.Permission;
import cc.jumpkick.model.RepositorySpec.Refusal;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.function.Function;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/**
 * The one reader of a {@code [repositories]} table, and the field parser under it ({@code ${ENV}}
 * interpolation, credentials, object-store, exclusive {@code groups}).
 *
 * <p>A project's {@code jk.toml} and the user's {@code ~/.jk/config.toml} declare repositories with
 * the same vocabulary, and a table that lies fails in both: a dropped one would take its claim of a
 * group with it. They differ in what a {@code ${VAR}} means ({@link VarPolicy}) and in the tables
 * only the user's may hold; a login's lookup skips what it cannot read ({@link OnBad#SKIP}).
 */
public final class RepositoryToml {

    private RepositoryToml() {}

    /** What a {@code ${VAR}} reference means to a layer. */
    public enum VarPolicy {
        /**
         * Leave the reference alone. The project manifest's policy: expansion happens at the
         * credential resolver, so a parsed {@code JkBuild} never carries a secret.
         */
        DEFER,
        /**
         * An unset variable stays the literal {@code ${VAR}} text. The user-config layer's policy —
         * global config must never fail a build.
         */
        LENIENT,
        /** An unset variable is an error naming the position. The publish path's policy. */
        STRICT
    }

    /** What a malformed entry means to a layer. */
    public enum OnBad {
        /** Reject the document. A project manifest that lies about a repository is a build error. */
        REJECT,
        /** Drop the entry and carry on. */
        SKIP
    }

    /**
     * Every {@code [repositories.<name>]} entry in {@code repos}, in declaration order. Empty when
     * the table is absent.
     *
     * @param file the user's config when {@code repos} is its table: there a mirror, a credential-only
     *     table and a reserved name are no repository and are left out; null for a project's manifest,
     *     which may hold none of them
     * @param onBad {@link OnBad#REJECT} throws {@link JkBuildParseException} on the first bad entry;
     *     {@link OnBad#SKIP} drops it
     */
    public static List<RepositorySpec> repositories(
            @Nullable TomlTable repos, VarPolicy vars, @Nullable Path file, OnBad onBad) {
        if (repos == null) return List.of();
        List<RepositorySpec> result = new ArrayList<>(repos.size());
        for (String name : repos.keySet()) {
            if (RepositorySpec.JK_LOCAL.equals(name) || RepositorySpec.LOCAL_INSTALL.equals(name)) {
                // The first-party install store (repos/jk-local) and this machine's installs, which
                // every resolve already asks, are not a user's to redeclare.
                if (file == null) {
                    throw new JkBuildParseException(
                            path(name, null) + ": name reserved for JumpKick; pick another name");
                }
                continue;
            }
            // The list form: a quoted name such as "nexus.internal" is one key, not a path.
            Object value = repos.get(List.of(name));
            if (isMirror(value)) {
                // A mirror is this machine's network, read by mirrors() from the user's config alone.
                if (file == null)
                    throw new JkBuildParseException(
                            path(name, null) + "." + MIRROR_OF + ": mirrors go in ~/.jk/config.toml, not jk.toml");
                continue;
            }
            if (isCredentialOnly(value)) {
                // A credential this machine lends a project's own repository, read by credentialOnly().
                if (file == null) {
                    throw new JkBuildParseException(
                            path(name, null) + "." + CREDENTIAL_ONLY + ": only in ~/.jk/config.toml");
                }
                TomlTable login = (TomlTable) Objects.requireNonNull(value);
                List<String> idle = GUARDS.stream()
                        .filter(key -> login.contains(List.of(key)))
                        .toList();
                if (onBad == OnBad.REJECT && !idle.isEmpty()) {
                    throw new JkBuildParseException(path(name, file) + ": a " + CREDENTIAL_ONLY
                            + " table is no repository, so its " + String.join(", ", idle)
                            + " would hold nothing; drop that or " + CREDENTIAL_ONLY + " (" + file + ")");
                }
                continue;
            }
            try {
                result.add(entry(name, value, vars, file));
            } catch (RuntimeException e) {
                if (onBad == OnBad.SKIP) continue;
                if (file != null) throw new JkBuildParseException(e.getMessage() + " (" + file + ")", e);
                throw e instanceof JkBuildParseException ? e : new JkBuildParseException(e.getMessage(), e);
            }
        }
        return result;
    }

    /**
     * The key that makes a {@code [repositories.<name>]} table of {@code ~/.jk/config.toml} lend its
     * credential to a project that declares {@code <name>} at the same URL, and add no repository.
     */
    public static final String CREDENTIAL_ONLY = "credential-only";

    /** The keys that say what a repository may serve or do, which a table that is none cannot hold. */
    private static final List<String> GUARDS =
            List.of("groups", "blocked", "releases", "snapshots", "allow-unverified", "optional");

    /** True when {@code value} is a table with {@code credential-only = true}. */
    private static boolean isCredentialOnly(@Nullable Object value) {
        return value instanceof TomlTable t && Boolean.TRUE.equals(t.get(CREDENTIAL_ONLY));
    }

    /**
     * The {@code credential-only} tables of the user's config, in file order: a credential bound to an
     * id and a URL, never a repository a resolve asks. A malformed one is left out.
     */
    public static List<RepositorySpec> credentialOnly(@Nullable TomlTable repos, Path file) {
        if (repos == null) return List.of();
        List<RepositorySpec> out = new ArrayList<>();
        for (String name : repos.keySet()) {
            Object value = repos.get(List.of(name));
            if (!isCredentialOnly(value)) continue;
            try {
                out.add(entry(name, value, VarPolicy.LENIENT, file));
            } catch (RuntimeException malformed) {
                // A login that cannot be read lends nothing; the request it was for says it had none.
            }
        }
        return out;
    }

    /** The key that makes a {@code [repositories.<name>]} table of {@code ~/.jk/config.toml} a mirror. */
    public static final String MIRROR_OF = "mirror-of";

    /** Every key a mirror table may carry; any other key fails it. */
    public static final List<String> MIRROR_KEYS =
            List.of("url", MIRROR_OF, "token", "username", "password", "allow-insecure");

    /** True when {@code value} is a table carrying {@code mirror-of}. */
    private static boolean isMirror(@Nullable Object value) {
        return value instanceof TomlTable t && t.contains(List.of(MIRROR_OF));
    }

    /** The table that declares {@code name}: a manifest's, or without a prefix the user's {@code file}'s. */
    private static String path(String name, @Nullable Path file) {
        String table = "repositories." + name;
        return file == null ? JavaTable.key(table) : table;
    }

    /**
     * Every {@code [repositories.<name>]} table of the user's config that carries {@code
     * mirror-of}, in declaration order: the mirrors {@code file} declares. Strict, as the
     * repositories beside them are: a mirror the parse dropped would send its repositories to their own
     * URLs, which is the one thing a mirror exists to prevent, so a malformed mirror is a {@link
     * JkBuildParseException} naming the table and the file.
     */
    public static List<RepositoryMirror> mirrors(@Nullable TomlTable repos, Path file) {
        if (repos == null) return List.of();
        List<RepositoryMirror> result = new ArrayList<>();
        for (String name : repos.keySet()) {
            Object value = repos.get(List.of(name));
            if (!isMirror(value)) continue;
            result.add(mirror(name, (TomlTable) Objects.requireNonNull(value), file));
        }
        return List.copyOf(result);
    }

    private static RepositoryMirror mirror(String name, TomlTable t, Path file) {
        String where = "repositories." + name + " in " + file;
        for (String key : t.keySet()) {
            if (!MIRROR_KEYS.contains(key)) {
                throw new JkBuildParseException(
                        where + ": a mirror takes only " + String.join(", ", MIRROR_KEYS) + ", not `" + key + "`");
            }
        }
        String url = t.getString("url");
        if (url == null) throw new JkBuildParseException(where + " requires a string `url` field");
        if (homeRelative(url)) url = expandHome(url); // a mirror is the user's config alone
        URI uri;
        try {
            uri = URI.create(url);
        } catch (IllegalArgumentException e) {
            throw malformed(where, url);
        }
        boolean allowInsecure;
        try {
            allowInsecure = flag(t, "allow-insecure", where);
        } catch (IllegalArgumentException e) {
            throw new JkBuildParseException(e.getMessage(), e);
        }
        if ("http".equalsIgnoreCase(uri.getScheme()) && !allowInsecure && !loopback(uri.getHost())) {
            throw new JkBuildParseException(plaintextRefusal("repositories." + name, url) + " (" + file + ")");
        }
        Optional<RepoCredential> credential =
                credential(t, raw -> interpolate(raw, VarPolicy.LENIENT, "repositories." + name));
        return new RepositoryMirror(name, uri, mirrorOf(t, where), credential.orElse(null), allowInsecure, file);
    }

    /** {@code mirror-of} as a non-empty list of non-empty strings. */
    private static MirrorOf mirrorOf(TomlTable t, String where) {
        if (!(t.get(MIRROR_OF) instanceof TomlArray arr) || arr.isEmpty()) {
            throw new JkBuildParseException(
                    where + ".mirror-of must be a non-empty array of repository ids (e.g. [\"*\", \"!jumpkick\"])");
        }
        List<String> tokens = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            if (!(arr.get(i) instanceof String token) || token.isBlank()) {
                throw new JkBuildParseException(where + ".mirror-of[" + i + "] must be a non-empty string");
            }
            tokens.add(token);
        }
        return new MirrorOf(tokens);
    }

    /** The key naming where {@code jk publish} writes, when that is not {@code url}. */
    public static final String PUBLISH_URL = "publish-url";

    /** The built-in repositories, which take no {@code publish-url}. */
    private static final List<String> BUILT_INS =
            List.of(RepositorySpec.CENTRAL, RepositorySpec.GOOGLE, RepositorySpec.JUMPKICK_NAME);

    /** Every key a {@code [repositories.<name>]} table may carry; any other key fails the entry. */
    public static final List<String> REPOSITORY_KEYS = List.of(
            "url",
            PUBLISH_URL,
            "token",
            "username",
            "password",
            "region",
            "endpoint",
            "access-key",
            "secret-key",
            "session-token",
            "groups",
            "allow-insecure",
            "allow-unverified",
            "releases",
            "snapshots",
            "blocked",
            "optional");

    /** One entry, as the project's manifest writes it, or {@code file}, the user's config. */
    private static RepositorySpec entry(String name, @Nullable Object value, VarPolicy vars, @Nullable Path file) {
        String where = path(name, file);
        String url;
        String publishUrl = null;
        Optional<RepoCredential> credential = Optional.empty();
        Optional<ObjectStoreConfig> objectStore = Optional.empty();
        List<String> groups = List.of();
        boolean allowInsecure = false;
        boolean allowUnverified = false;
        boolean releases = true;
        boolean snapshots = true;
        boolean blocked = false;
        boolean optional = false;
        Map<Permission, Refusal> withheld = new LinkedHashMap<>();
        if (value instanceof String s) {
            url = s;
        } else if (value instanceof TomlTable t) {
            for (String key : t.keySet()) {
                // credential-only reaches here only from the user's config; a project refuses it first.
                if (!REPOSITORY_KEYS.contains(key) && !key.equals(CREDENTIAL_ONLY)) {
                    throw new JkBuildParseException(where + " unknown key `" + key + "` — expected one of: "
                            + String.join(", ", REPOSITORY_KEYS));
                }
            }
            url = t.getString("url");
            if (url == null) {
                throw new JkBuildParseException(where + " requires a string `url` field");
            }
            Object rawPublish = t.get(PUBLISH_URL);
            if (rawPublish != null && !(rawPublish instanceof String)) {
                throw new JkBuildParseException(where + "." + PUBLISH_URL + " must be a URL string");
            }
            publishUrl = (String) rawPublish;
            Function<@Nullable String, @Nullable String> interp = raw -> interpolate(raw, vars, where);
            credential = credential(t, interp);
            objectStore = objectStore(t, interp);
            try {
                groups = groups(t, where);
                allowInsecure = flag(t, "allow-insecure", where);
                allowUnverified = flag(t, "allow-unverified", where);
                releases = flag(t, "releases", where, true);
                snapshots = flag(t, "snapshots", where, true);
                blocked = flag(t, "blocked", where);
                optional = flag(t, "optional", where);
                for (Permission permission : Permission.values()) {
                    if (Boolean.FALSE.equals(t.get(permission.key()))) {
                        withheld.put(permission, Refusal.explicit(file == null ? "" : file.toString()));
                    }
                }
            } catch (IllegalArgumentException e) {
                throw new JkBuildParseException(e.getMessage(), e);
            }
        } else {
            throw new JkBuildParseException(where + " must be a URL string or an inline table with `url`");
        }
        if (homeRelative(url)) {
            // ~ is this machine's home: the user's config means it, a project's cannot.
            if (file == null) throw new JkBuildParseException(homeInProject(where, url));
            url = expandHome(url);
        }
        if (publishUrl != null && BUILT_INS.contains(name)) {
            throw new JkBuildParseException(
                    where + "." + PUBLISH_URL + ": not allowed on a built-in repository; declare your own");
        }
        if (RepositorySpec.CENTRAL.equals(name) && (allowInsecure || allowUnverified)) {
            throw new JkBuildParseException(
                    where + ": allow-insecure and allow-unverified are not allowed on Maven Central");
        }
        URI uri;
        try {
            uri = URI.create(url);
        } catch (IllegalArgumentException e) {
            throw malformed(where, url);
        }
        if (blocked && allowInsecure) {
            throw new JkBuildParseException(where + " sets both blocked and allow-insecure; drop one");
        }
        if ("http".equalsIgnoreCase(uri.getScheme()) && !allowInsecure && !blocked && !loopback(uri.getHost())) {
            throw new JkBuildParseException(plaintextRefusal(where, url));
        }
        if (!releases && !snapshots) {
            throw new JkBuildParseException(
                    where + " serves neither releases nor snapshots: nothing would be asked of it");
        }
        URI publishUri = null;
        if (publishUrl != null) {
            String pwhere = where + "." + PUBLISH_URL;
            if (homeRelative(publishUrl)) {
                if (file == null) throw new JkBuildParseException(homeInProject(pwhere, publishUrl));
                publishUrl = expandHome(publishUrl);
            }
            try {
                publishUri = URI.create(publishUrl);
            } catch (IllegalArgumentException e) {
                throw malformed(pwhere, publishUrl);
            }
            if ("http".equalsIgnoreCase(publishUri.getScheme()) && !allowInsecure && !loopback(publishUri.getHost())) {
                throw new JkBuildParseException(plaintextRefusal(pwhere, publishUrl));
            }
        }
        return new RepositorySpec(
                name,
                uri,
                credential.orElse(null),
                objectStore.orElse(null),
                Claim.of(groups, 0),
                allowInsecure,
                allowUnverified,
                releases,
                snapshots,
                blocked,
                optional,
                publishUri,
                withheld);
    }

    /**
     * True for a {@code file:} URL under {@code ~} ({@code file://~/.m2/repository}, {@code
     * file:~/repo}): read as a URI, the {@code ~} is a host and the path fails as one with an
     * authority component.
     */
    static boolean homeRelative(String url) {
        String u = url.strip();
        return u.startsWith("file://~/") || u.equals("file://~") || u.startsWith("file:~/");
    }

    /** {@code url} with its leading {@code ~} as this machine's home, as a {@code file:} URI. */
    static String expandHome(String url) {
        String u = url.strip();
        String rest = u.startsWith("file://~") ? u.substring("file://~".length()) : u.substring("file:~".length());
        Path dir = Path.of(System.getProperty("user.home"), rest.replaceFirst("^/+", ""));
        String uri = dir.toAbsolutePath().normalize().toUri().toString();
        return u.endsWith("/") && !uri.endsWith("/") ? uri + "/" : uri;
    }

    /**
     * The refusal of a home-relative {@code file:} URL in a project manifest: it names a
     * different directory on every machine and in every account that builds the project.
     */
    static String homeInProject(String where, String url) {
        return where + ": " + RepositorySpec.withoutUserInfo(url)
                + " names a directory under the home of whoever builds, a different place on"
                + " every machine, so a project's jk.toml cannot carry it; declare it in ~/.jk/config.toml, where"
                + " ~ is expanded, or use a URL every machine reaches. Another project's jk install needs no"
                + " repository: see \"Using another project's install\" in dependencies.md";
    }

    /**
     * The sentence a plaintext {@code http://} repository is refused with: at {@code where} ({@code
     * repositories.<name>}) with its URL, the threat, and the two ways out. The manifest parse
     * throws it; a blocked repository's lock failure carries it once nothing else serves a package.
     */
    public static String plaintextRefusal(String where, String url) {
        return where + ": " + RepositorySpec.withoutUserInfo(url)
                + " is plain http; use https or set allow-insecure = true";
    }

    /**
     * The refusal of {@code url} at {@code where}: without a login it may carry, and so without the
     * parser's exception, whose message quotes the whole of it.
     */
    private static JkBuildParseException malformed(String where, String url) {
        return new JkBuildParseException(where + " has malformed URL: " + RepositorySpec.withoutUserInfo(url));
    }

    /** The boolean at {@code key}, {@code false} when absent; any other type is an error naming the position. */
    private static boolean flag(TomlTable t, String key, String where) {
        return flag(t, key, where, false);
    }

    /** The boolean at {@code key}, {@code absent} when missing; any other type is an error naming the position. */
    private static boolean flag(TomlTable t, String key, String where, boolean absent) {
        Object raw = t.get(key);
        if (raw == null) return absent;
        if (raw instanceof Boolean b) return b;
        throw new IllegalArgumentException(where + "." + key + " must be true or false");
    }

    /** Expand {@code raw} under {@code policy} against the process environment; {@code where} names the position. */
    public static @Nullable String interpolate(@Nullable String raw, VarPolicy policy, String where) {
        return interpolate(raw, policy, where, BuildEnv::get);
    }

    /**
     * As {@link #interpolate(String, VarPolicy, String)} but resolving against {@code env} — the
     * build path expands object-store credentials against the layered request environment
     * ({@code .env} under the caller's shell), not the engine process's environ.
     */
    public static @Nullable String interpolate(
            @Nullable String raw, VarPolicy policy, String where, Function<String, @Nullable String> env) {
        return switch (policy) {
            case DEFER -> raw;
            case LENIENT ->
                interpolate(raw, var -> {
                    String v = env.apply(var);
                    return v != null ? v : "${" + var + "}";
                });
            case STRICT ->
                interpolate(raw, var -> {
                    String v = env.apply(var);
                    if (v == null) {
                        throw new JkBuildParseException(
                                where + " references unset environment variable ${" + var + "}");
                    }
                    return v;
                });
        };
    }

    /**
     * Bearer beats basic — the one place that decides what a {@code token} / {@code username} /
     * {@code password} triple means. Blank is absent.
     */
    public static Optional<RepoCredential> credentialOf(
            @Nullable String token, @Nullable String username, @Nullable String password) {
        if (token != null && !token.isBlank()) return Optional.of(new RepoCredential.Bearer(token));
        if (username != null && !username.isBlank()) {
            return Optional.of(new RepoCredential.Basic(username, password == null ? "" : password));
        }
        return Optional.empty();
    }

    /**
     * Expand {@code ${VAR}} and {@code ${env:VAR}} references in {@code raw}, resolving each var name
     * via {@code resolveVar} (which returns the replacement, or may throw for a strict "unset var"
     * policy). {@code null} in → {@code null} out. A {@code ${file:...}} reference is left as
     * written: only {@link ReferenceResolver} reads one, under the declaring file's provenance.
     */
    public static @Nullable String interpolate(@Nullable String raw, Function<String, String> resolveVar) {
        if (raw == null) return null;
        return ConfigReference.expand(
                raw, ConfigReference::parse, ref -> ref.isEnv() ? resolveVar.apply(ref.body()) : null);
    }

    /**
     * Bearer ({@code token}) or basic ({@code username}/{@code password}) credential on the table, or
     * empty. {@code interp} applies the caller's {@code ${ENV}} interpolation to each value.
     */
    public static Optional<RepoCredential> credential(
            TomlTable t, Function<@Nullable String, @Nullable String> interp) {
        return credentialOf(
                interp.apply(t.getString("token")),
                interp.apply(t.getString("username")),
                interp.apply(t.getString("password")));
    }

    /**
     * Object-store config ({@code region}/{@code endpoint}/{@code access-key}/{@code secret-key}/
     * {@code session-token}) for s3://gs:// backends, or empty when none set. {@code interp} applies
     * the caller's {@code ${ENV}} interpolation.
     */
    public static Optional<ObjectStoreConfig> objectStore(
            TomlTable t, Function<@Nullable String, @Nullable String> interp) {
        ObjectStoreConfig cfg = new ObjectStoreConfig(
                blankToNull(interp.apply(t.getString("region"))),
                blankToNull(interp.apply(t.getString("endpoint"))),
                blankToNull(interp.apply(t.getString("access-key"))),
                blankToNull(interp.apply(t.getString("secret-key"))),
                blankToNull(interp.apply(t.getString("session-token"))));
        return cfg.isEmpty() ? Optional.empty() : Optional.of(cfg);
    }

    private static @Nullable String blankToNull(@Nullable String s) {
        return (s == null || s.isBlank()) ? null : s;
    }

    /**
     * Exclusive Maven group bindings ({@code groups = ["com.acme", "com.acme.*"]}) for.
     * Empty when absent. Strict callers pass a path prefix for error messages; invalid types throw
     * {@link IllegalArgumentException}.
     */
    public static List<String> groups(TomlTable t, String pathForErrors) {
        if (t == null || !t.contains("groups")) return List.of();
        Object raw = t.get("groups");
        if (raw == null) return List.of();
        if (!(raw instanceof TomlArray arr)) {
            throw new IllegalArgumentException(
                    pathForErrors + ".groups must be an array of strings (e.g. [\"com.acme\", \"com.acme.*\"])");
        }
        List<String> out = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            Object el = arr.get(i);
            if (!(el instanceof String s) || s.isBlank()) {
                throw new IllegalArgumentException(pathForErrors + ".groups[" + i + "] must be a non-empty string");
            }
            String pattern = s.trim();
            String right = claimable(pattern);
            if (!right.equals(pattern)) {
                throw new IllegalArgumentException(
                        pathForErrors + ".groups[" + i + "]: `" + pattern + "` matches no group; write " + right
                                + " (a group, a group's subgroups as `group.*`, or `*`)");
            }
            out.add(pattern);
        }
        return List.copyOf(out);
    }

    /** {@code pattern} when it can match a group, else what to write in its place. */
    private static String claimable(String pattern) {
        if (pattern.equals("*")) return pattern;
        String group = pattern.endsWith(".*") ? pattern.substring(0, pattern.length() - 2) : pattern;
        if (GROUP.matcher(group).matches()) return pattern;
        int colon = group.indexOf(':');
        if (colon >= 0) group = group.substring(0, colon);
        boolean wild = group.indexOf('*') >= 0;
        if (wild) group = group.substring(0, group.indexOf('*'));
        while (group.endsWith(".")) group = group.substring(0, group.length() - 1);
        if (!GROUP.matcher(group).matches()) return "`*` or a group such as `com.acme`";
        return wild ? "`" + group + "`, `" + group + ".*` or both" : "`" + group + "`";
    }

    /** A Maven group id: dotted words, none of them empty. */
    private static final Pattern GROUP = Pattern.compile("[^\\s.:*/\\\\]+(\\.[^\\s.:*/\\\\]+)*");

    /** See {@link RepositorySpec#loopback}. */
    static boolean loopback(@Nullable String host) {
        return RepositorySpec.loopback(host);
    }
}
