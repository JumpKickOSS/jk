// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositoryMirror;
import cc.jumpkick.model.RepositorySpec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseError;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlPosition;
import org.tomlj.TomlTable;

/**
 * Machine-scoped preferences from {@code ~/.jk/config.toml}: root-level UI flags (e.g.
 * {@code nerd-font}) and global {@code [repositories]}. Not project-overridable; env overrides
 * apply. A project's {@code [java.repositories]} win on name collision; global fills gaps.
 */
public final class GlobalConfig {

    private GlobalConfig() {}

    public static final UserConfigTable CREDENTIALS = UserConfigTable.of("credentials");

    static final UserConfigTable.Key CREDENTIALS_STORE = CREDENTIALS.key("store");

    public static final UserConfigTable RELEASE = UserConfigTable.of("release");

    private static final UserConfigTable.Key RELEASE_TRUSTED_KEYS = RELEASE.key("trusted-keys");

    /** {@code [mirrors]}: a mirror per source the user names. */
    public static final UserConfigTable MIRRORS = UserConfigTable.open("mirrors");

    /** {@code [repositories]}: repositories by the ids the user chooses. */
    public static final UserConfigTable REPOSITORIES = UserConfigTable.open("repositories");

    /** {@code [import]}: what {@code jk import} may hand the project's own build. */
    public static final UserConfigTable IMPORT = UserConfigTable.of("import");

    private static final UserConfigTable.Key IMPORT_ENV = IMPORT.key("env");

    /**
     * {@code [credentials] store}: where {@code jk repo login} and {@code jk auth login} keep a
     * secret ({@code keychain} or {@code file}), as written. Empty when unset.
     *
     * <p>Strict, like every reader that decides what a request carries: a file that does not parse
     * is a {@link UserConfigParseException}, never "unset". Read leniently, a broken file would turn
     * {@code store = "keychain"} into the default and let a login write its secret to the file the
     * user ruled out.
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static Optional<String> credentialsStore() {
        return credentialsStore(JkDirs.userConfigFile());
    }

    /** As {@link #credentialsStore()} against an explicit config file. */
    public static Optional<String> credentialsStore(Path configFile) {
        return parseConfig(configFile).flatMap(CREDENTIALS_STORE::string).map(String::strip);
    }

    /** {@code [release] trusted-keys}: base64 RSA SPKI keys extending built-in release trust. */
    public static List<String> releaseTrustedKeys() {
        return string(JkDirs.userConfigFile(), RELEASE_TRUSTED_KEYS)
                .map(v -> Arrays.stream(v.split(","))
                        .map(String::trim)
                        .filter(k -> !k.isEmpty())
                        .toList())
                .orElse(List.of());
    }

    /**
     * {@code [import] env}: the names of the caller's environment variables an import's Gradle run
     * is handed beyond its minimal environment (a private repository's login the build reads from
     * the environment), as an array of names or one comma-separated string. Empty when unset or
     * the file is absent; a file that does not parse throws {@link UserConfigParseException}. jk's
     * own secrets stay out whatever it names.
     */
    public static List<String> importEnv() {
        return importEnv(JkDirs.userConfigFile());
    }

    /** As {@link #importEnv()} against an explicit config file. */
    public static List<String> importEnv(@Nullable Path configFile) {
        // A file that does not parse is reported (UserConfigParseException), as for every key.
        Object v = parseConfig(configFile).map(t -> t.get(IMPORT_ENV.dotted())).orElse(null);
        List<String> out = new ArrayList<>();
        if (v instanceof TomlArray a) {
            for (Object o : a.toList()) {
                if (o instanceof String s && !s.isBlank()) out.add(s.strip());
            }
        } else if (v instanceof String s) {
            for (String n : s.split("[,\\s]+")) {
                if (!n.isBlank()) out.add(n.strip());
            }
        }
        return List.copyOf(out);
    }

    /** One string value; empty when it is unset, blank or the file is absent. */
    private static Optional<String> string(Path file, UserConfigTable.Key key) {
        if (file == null) return Optional.empty();
        return Optional.ofNullable(TomlFile.read(file).get(key.dotted()))
                .map(String::trim)
                .filter(s -> !s.isEmpty());
    }

    /** One entry per path (the file is process-stable, and {@code nerd-font} hits this often). */
    private static final StampedMemo<String, StampedMemo.FileStamp, Parsed> CONFIG_CACHE = StampedMemo.create();

    /** One read of the file: its document, or why it has none. Both null when the file is absent. */
    private record Parsed(
            @Nullable TomlParseResult toml, @Nullable UserConfigParseException error) {
        static final Parsed ABSENT = new Parsed(null, null);
    }

    /**
     * The document of {@code file}, or empty when there is no file. A file that is there and does
     * not parse is never read as empty: that would drop its repositories, mirrors, proxy and
     * credentials, and send every request around them.
     *
     * <p>Memoized per version of the file, the error included, so a resident engine answers the
     * next request with the file as it is now: a fix needs no restart, and a break is reported
     * rather than served from the last good copy.
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    static Optional<TomlParseResult> parseConfig(@Nullable Path file) {
        if (file == null) return Optional.empty();
        Parsed parsed = parsed(file);
        if (parsed.error() != null) throw parsed.error();
        return Optional.ofNullable(parsed.toml());
    }

    /** What is wrong with {@code configFile}; null when it reads. */
    public static Optional<UserConfigParseException> userConfigProblem(@Nullable Path file) {
        return file == null
                ? Optional.empty()
                : Optional.ofNullable(parsed(file).error());
    }

    private static Parsed parsed(Path file) {
        StampedMemo.FileStamp stamp = StampedMemo.FileStamp.of(file);
        // No stamp is either "no file" (no config) or a stat failure on a file that is there, and
        // only the second one is worth an uncached read.
        if (stamp == null) return Files.exists(file) ? read(file) : Parsed.ABSENT;
        return CONFIG_CACHE.get(file.toAbsolutePath().toString(), stamp, () -> read(file));
    }

    private static Parsed read(Path file) {
        TomlParseResult toml;
        try {
            toml = TomlFile.parsed(file);
        } catch (NoSuchFileException gone) {
            return Parsed.ABSENT;
        } catch (IOException e) {
            String why = e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
            return new Parsed(null, new UserConfigParseException(file, 0, 0, "cannot be read: " + why));
        }
        if (!toml.hasErrors()) return new Parsed(toml, null);
        TomlParseError first = toml.errors().getFirst();
        TomlPosition at = first.position();
        String reason = first.getMessage() == null ? "not valid TOML" : first.getMessage();
        return new Parsed(null, new UserConfigParseException(file, at.line(), at.column(), reason));
    }

    /** Clear the memoized config parse. For tests that rewrite {@code ~/.jk/config.toml} in one JVM. */
    static void clearCache() {
        CONFIG_CACHE.clear();
        TomlFile.clearCache();
        NETWORK_CACHE.clear();
    }

    /**
     * User-global {@code [image]} defaults from {@code ~/.jk/config.toml} — the layer under
     * a project's {@code [image]} table ({@link JkBuild#image()}). Lenient about its
     * values: a malformed {@code [image]} table yields {@link ImageTable#EMPTY} rather than
     * failing a packaging run.
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static ImageTable image() {
        return image(JkDirs.userConfigFile());
    }

    /** As {@link #image()} but against an explicit config file — for tests. */
    static ImageTable image(Path configFile) {
        try {
            return parseConfig(configFile).map(ManifestImage::parse).orElse(ImageTable.EMPTY);
        } catch (UserConfigParseException unparsed) {
            throw unparsed;
        } catch (RuntimeException e) {
            return ImageTable.EMPTY;
        }
    }

    // Network

    /**
     * The {@code [network]} table of {@code ~/.jk/config.toml} — the proxy jk's HTTP goes through.
     * {@link NetworkConfig#EMPTY} when the file, the table or a usable value is absent: like every
     * other read of this file, a malformed preference never fails a build.
     *
     * <p>Answered once per request, and off a request once per version of the file. The proxy
     * selector asks on every HTTP request the engine makes, and a lock of a large reactor makes tens
     * of thousands, so a stat and a table read per ask would be a measurable share of the io threads'
     * time. Within one request the file is what it was when the request began; the next request
     * sees an edit.
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static NetworkConfig network() {
        return network(JkDirs.userConfigFile());
    }

    /** As {@link #network()} but against an explicit config file — for tests. */
    static NetworkConfig network(Path configFile) {
        return RequestScope.current().get(new NetworkKey(configFile), key -> networkOfFile(key.file()));
    }

    /** The request-scope key of one config file's {@code [network]} table. */
    private record NetworkKey(Path file) {}

    /** One entry per path, replaced when the file's size or mtime moves. */
    private static final StampedMemo<String, StampedMemo.FileStamp, NetworkConfig> NETWORK_CACHE = StampedMemo.create();

    private static NetworkConfig networkOfFile(Path configFile) {
        StampedMemo.FileStamp stamp = StampedMemo.FileStamp.of(configFile);
        if (stamp == null) return parseNetwork(configFile); // absent, or a stat failure worth an uncached read
        return NETWORK_CACHE.get(configFile.toAbsolutePath().toString(), stamp, () -> parseNetwork(configFile));
    }

    private static NetworkConfig parseNetwork(Path configFile) {
        try {
            return parseConfig(configFile)
                    .map(toml -> NetworkConfig.parse(NetworkConfig.NETWORK.in(toml)))
                    .orElse(NetworkConfig.EMPTY);
        } catch (UserConfigParseException unparsed) {
            throw unparsed;
        } catch (RuntimeException e) {
            return NetworkConfig.EMPTY;
        }
    }

    // Node sources

    /**
     * {@code [mirrors]} of {@code ~/.jk/config.toml}: a download's key to the base URL it is fetched
     * from instead of the public one, as written, {@code ${VAR}} references unexpanded. The keys are
     * the tool distributions ({@code node}, {@code kotlin}, {@code gradle}, {@code maven}), the JDK
     * catalog and archives ({@code jdk}), the library registry ({@code libraries}) and the model price
     * table ({@code prices}). Empty when the table is absent.
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static Map<String, String> mirrors() {
        return mirrors(JkDirs.userConfigFile());
    }

    /** As {@link #mirrors()} but against an explicit config file — for tests. */
    static Map<String, String> mirrors(Path configFile) {
        try {
            return parseConfig(configFile)
                    .map(MIRRORS::in)
                    .map(t -> {
                        Map<String, String> out = new LinkedHashMap<>();
                        for (String key : t.keySet()) {
                            String url = stringEntry(t, key);
                            if (url != null) out.put(key, url);
                        }
                        return Map.copyOf(out);
                    })
                    .orElse(Map.of());
        } catch (UserConfigParseException unparsed) {
            throw unparsed;
        } catch (RuntimeException e) {
            return Map.of();
        }
    }

    /** The string at {@code key}, trimmed; null when it is absent, blank or not a string, so one bad entry drops alone. */
    private static @Nullable String stringEntry(TomlTable table, String key) {
        return table.isString(List.of(key)) ? blankToNull(table.getString(List.of(key))) : null;
    }

    private static @Nullable String blankToNull(@Nullable String s) {
        return s == null || s.isBlank() ? null : s.trim();
    }

    // Repositories

    /**
     * Repositories declared in the {@code [repositories]} table of {@code ~/.jk/config.toml}.
     * Returns an empty list when the file is absent or the table is missing. Strict about entries: a
     * dropped one would drop the claim it makes, and its groups would be asked of anyone.
     *
     * @throws JkBuildParseException when an entry is malformed, naming its table and the file
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static List<RepositorySpec> repositories() {
        return repositories(JkDirs.userConfigFile());
    }

    /** As {@link #repositories()} but against an explicit config file — for tests. */
    static List<RepositorySpec> repositories(Path configFile) {
        return parseConfig(configFile)
                .map(toml -> RepositoryToml.repositories(
                        REPOSITORIES.in(toml),
                        RepositoryToml.VarPolicy.LENIENT,
                        configFile,
                        RepositoryToml.OnBad.REJECT))
                .orElse(List.of());
    }

    /** As {@link #repositories(Path)} for a login's lookup, which is not the place to refuse an entry. */
    static List<RepositorySpec> readableRepositories(Path configFile) {
        return parseConfig(configFile)
                .map(toml -> RepositoryToml.repositories(
                        REPOSITORIES.in(toml), RepositoryToml.VarPolicy.LENIENT, configFile, RepositoryToml.OnBad.SKIP))
                .orElse(List.of());
    }

    /** The {@code credential-only} tables of {@code configFile}: credentials, never repositories. */
    static List<RepositorySpec> credentialOnly(Path configFile) {
        return parseConfig(configFile)
                .map(toml -> RepositoryToml.credentialOnly(REPOSITORIES.in(toml), configFile))
                .orElse(List.of());
    }

    /**
     * The {@code [repositories.<id>]} tables of {@code ~/.jk/config.toml} that carry {@code
     * mirror-of}, in file order: the routes this machine's requests take, which no project can
     * declare. Strict: see {@link RepositoryToml#mirrors}.
     *
     * @throws JkBuildParseException when a mirror table is malformed
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static List<RepositoryMirror> repositoryMirrors() {
        return repositoryMirrors(JkDirs.userConfigFile());
    }

    /** As {@link #repositoryMirrors()} but against an explicit config file — for tests. */
    static List<RepositoryMirror> repositoryMirrors(Path configFile) {
        return parseConfig(configFile)
                .map(toml -> RepositoryToml.mirrors(REPOSITORIES.in(toml), configFile))
                .orElse(List.of());
    }

    /**
     * Every id {@code ~/.jk/config.toml} binds to a URL: its repositories, its credential-only
     * tables, then its mirrors. What
     * the credential resolver treats as the user's own declaration — a mirror's {@code ${VAR}}
     * credential is the user's word for the mirror's URL exactly as a repository's is — and never
     * a repository group: a mirror is not a source.
     *
     * @throws UserConfigParseException when the file exists and is not valid TOML
     */
    public static List<RepositorySpec> repositoryDeclarations() {
        Path file = JkDirs.userConfigFile();
        List<RepositorySpec> out = new ArrayList<>(readableRepositories(file));
        out.addAll(credentialOnly(file));
        try {
            for (RepositoryMirror mirror : repositoryMirrors(file)) out.add(mirror.declaration());
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (JkBuildParseException malformed) {
            // The resolve that uses the mirror fails on it, naming the table; a credential lookup is
            // not the place to say so.
        }
        return List.copyOf(out);
    }
}
