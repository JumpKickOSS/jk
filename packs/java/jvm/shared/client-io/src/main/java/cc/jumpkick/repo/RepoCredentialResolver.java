// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.ConfigReference;
import cc.jumpkick.config.CredentialHelpers;
import cc.jumpkick.config.GlobalConfig;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.ReferenceResolver;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SecretFiles;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.forge.ForgeIdentity;
import cc.jumpkick.forge.ForgeKind;
import cc.jumpkick.forge.ForgeTokens;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.RepositorySpec;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Function;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * Resolves {@link RepoCredential}: inline → env → Maven settings → forge-token bridge last. A login
 * {@code jk repo login} stored is not looked up here: the program that keeps that store sends it ahead
 * of what this finds. Collaborators injected for tests.
 *
 * <p>The two middle sources are keyed by repository <em>id</em>, and the id is not a
 * destination: a project's {@code jk.toml} decides which URL {@code ossrh} points at, so a cloned
 * project could declare {@code ossrh = "https://attacker.example/"} and collect whatever this
 * machine holds under that name. A name-keyed credential therefore reaches a repository only when
 * something the project does not control binds the name to the repository's origin (scheme, host,
 * port): a {@code [repositories.<id>]} declaration in the user's own {@code ~/.jk/config.toml} (its url's origin or its publish-url's), a {@code <mirror>} or active-profile {@code
 * <repository>} with that id in the user's {@code settings.xml}, a {@code JK_REPO_<ID>_HOST}
 * variable from the caller's shell, or an id that is itself the host. Anything else is refused with a warning that names the
 * repository, the origin and the source that was not sent. A binding that names no scheme does not
 * reach a plaintext {@code http://} URL off loopback, since the project picks the scheme.
 *
 * <p>An inline {@code ${VAR}} reference reads this machine's environment too, and which manifest
 * wrote it decides whether it may. The user's own {@code ~/.jk/config.toml} may name any variable.
 * A project manifest is anyone's: a cloned one declaring {@code url = "https://attacker.example/"}
 * with {@code token = "${AWS_SECRET_ACCESS_KEY}"} would receive that value in the {@code
 * Authorization} header of its first resolve. So a project's reference is honoured only for the
 * repository's own {@code JK_REPO_<ID>_*} names, under the same origin binding as every other
 * name-keyed source; a user-config declaration of the repository at the same origin supplies its
 * own credential instead; and any other reference is refused with a warning naming the variable
 * and the remedies. A {@code ${file:...}} reference reads this machine's files, so it is honoured
 * only from {@code ~/.jk/config.toml}; a project's is refused the same way. A literal credential is
 * the declaring manifest's own secret and is used as written.
 */
public final class RepoCredentialResolver {

    private final Function<String, @Nullable String> env;
    private final MavenSettings settings;
    private final ForgeTokens forgeTokens;
    private final ForgeIdentity identity;

    /**
     * Where a {@code JK_REPO_<ID>_HOST} binding is read. Distinct from {@link #env}, which layers
     * the project's {@code .env} under the shell: a project that can redirect a repository id must
     * not also be able to supply the binding that authorises the redirect.
     */
    private final Function<String, @Nullable String> hostBindings;

    /** The repositories the user's own config declares — a declaration the project cannot edit. */
    private final Supplier<List<RepositorySpec>> userRepositories;

    /** Of the last {@link #resolve}: what {@link #unsent} answers. */
    private volatile @Nullable String unsent;

    /** What {@link #files} answers. */
    private final Set<Path> files = ConcurrentHashMap.newKeySet();

    /** Every collaborator explicit — tests. */
    public RepoCredentialResolver(
            Function<String, @Nullable String> env,
            MavenSettings settings,
            ForgeTokens forgeTokens,
            ForgeIdentity identity,
            Function<String, @Nullable String> hostBindings,
            Supplier<List<RepositorySpec>> userRepositories) {
        this.env = Objects.requireNonNull(env, "env");
        this.settings = Objects.requireNonNull(settings, "settings");
        this.forgeTokens = Objects.requireNonNull(forgeTokens, "forgeTokens");
        this.identity = Objects.requireNonNull(identity, "identity");
        this.hostBindings = Objects.requireNonNull(hostBindings, "hostBindings");
        this.userRepositories = Objects.requireNonNull(userRepositories, "userRepositories");
    }

    private RepoCredentialResolver(
            Function<String, @Nullable String> env, MavenSettings settings, ForgeTokens forgeTokens) {
        // Host bindings come from the ambient environment — the request's shell, then the engine's
        // own — read at lookup time so a resolver built before the session is installed still
        // answers for the session that asks.
        this(
                env,
                settings,
                forgeTokens,
                ForgeIdentity.real(),
                name -> BuildEnv.ambient().apply(name),
                GlobalConfig::repositoryDeclarations);
    }

    /** The default resolver, but reading environment variables through {@code env}. */
    public static RepoCredentialResolver withEnv(Function<String, @Nullable String> env) {
        return withEnv(env, MavenSettings.current());
    }

    /** {@link #withEnv(Function)}, asking {@code forgeTokens} for the token of a forge's package registry. */
    public static RepoCredentialResolver withEnv(Function<String, @Nullable String> env, ForgeTokens forgeTokens) {
        return new RepoCredentialResolver(env, MavenSettings.current(), forgeTokens);
    }

    /**
     * As {@link #withEnv(Function)} over the Maven settings the caller already holds, so the
     * mirrors it applies and the credentials this resolver reads come from one parse.
     */
    public static RepoCredentialResolver withEnv(Function<String, @Nullable String> env, MavenSettings settings) {
        return new RepoCredentialResolver(env, settings, ForgeTokens.NONE);
    }

    /**
     * Expand {@code ${VAR}} in an inline credential whose references {@link #inlineCredential} has
     * already admitted.
     *
     * <p>Strict on purpose: an unset variable is an error rather than an empty string, so a typo
     * fails loudly instead of silently authenticating anonymously against a private repository. The
     * error now surfaces when the repository is <em>used</em> rather than when the manifest is
     * parsed — which also means a manifest may reference a private mirror whose credentials this
     * machine does not have, as long as nothing asks for it.
     */
    private RepoCredential expand(@Nullable String repoId, RepoCredential credential, ReferenceResolver.Origin origin) {
        return switch (credential) {
            case RepoCredential.Basic b ->
                new RepoCredential.Basic(
                        interp(repoId, "username", b.username(), origin),
                        interp(repoId, "password", b.password(), origin));
            case RepoCredential.Bearer t -> new RepoCredential.Bearer(interp(repoId, "token", t.token(), origin));
            default -> credential; // anonymous / anything without embedded text
        };
    }

    /**
     * {@code raw} expanded for {@code repositories.<repoId>.<key>}: every scheme for the user's own
     * declaration, environment references alone for a project's ({@link #projectMayRead} has
     * already admitted them).
     */
    private String interp(@Nullable String repoId, String key, String raw, ReferenceResolver.Origin origin) {
        ReferenceResolver references = ReferenceResolver.forUserConfig(var -> {
            String value = env.apply(var);
            if (value == null) {
                throw new IllegalStateException("repository "
                        + (repoId == null || repoId.isBlank() ? "credential" : repoId)
                        + " references unset environment variable ${" + var + "}");
            }
            return value;
        });
        if (origin == ReferenceResolver.Origin.USER_CONFIG) {
            for (ConfigReference r : ConfigReference.all(raw)) {
                Path file = r.scheme() == ConfigReference.Scheme.FILE
                        ? SecretFiles.file(r.body(), ReferenceResolver.userConfigDir())
                        : null;
                if (file != null) files.add(file);
            }
        }
        String where = "repositories." + (repoId == null || repoId.isBlank() ? "<unnamed>" : repoId) + "." + key;
        return Objects.requireNonNull(references.expand(raw, where, origin));
    }

    /**
     * Resolve credentials for the repository named {@code repoId} at {@code url}. {@code inline} is
     * the credential declared inline in {@code jk.toml} (empty when none / not yet parsed). Never
     * returns null; falls back to {@link RepoCredential#ANONYMOUS}.
     */
    public RepoCredential resolve(@Nullable String repoId, @Nullable URI url, Optional<RepoCredential> inline) {
        unsent = null;
        // 1. inline: the user's own declaration of this id at this origin, whatever the project
        // wrote (the resolver sees one merged declaration per id, a project's beating the user's),
        // else the project's. ${VAR} expands here, where the request's environment is in scope.
        Optional<RepoCredential> own = userDeclaration(repoId, url).flatMap(RepositorySpec::credentialOpt);
        Optional<RepoCredential> fromInline = (own.isPresent()
                        ? own.map(c -> expand(repoId, c, ReferenceResolver.Origin.USER_CONFIG))
                        : inline.flatMap(c -> inlineCredential(repoId, url, c)))
                .filter(c -> !c.isAnonymous());
        if (fromInline.isPresent()) return fromInline.get();

        // Sources 2 and 3 are keyed by repo id; skip them when there's no declared
        // name (e.g. `jk publish --repository <url>` with no matching repo). Each is sent only when
        // the name is bound to the URL's origin; a refused source falls through to the next.
        if (repoId != null && !repoId.isBlank()) {
            Binding binding = bindingOf(repoId, url);

            // 2. environment variables
            Optional<RepoCredential> fromEnv = fromEnv(repoId);
            if (fromEnv.isPresent()) {
                if (binding.bound()) return fromEnv.get();
                refuse(repoId, url, envNames(repoId), binding);
            }

            // 3. ~/.m2/settings.xml
            Optional<RepoCredential> fromSettings = settings.server(repoId)
                    .map(s -> new RepoCredential.Basic(
                            s.username() == null ? "" : s.username(), s.password() == null ? "" : s.password()));
            if (fromSettings.isPresent()) {
                if (binding.bound()) return fromSettings.get();
                refuse(repoId, url, "~/.m2/settings.xml", binding);
            }
        }

        // 4. forge-token bridge (package registries), keyed by host
        Optional<RepoCredential> fromForge = forgeBridge(url);
        if (fromForge.isPresent()) return fromForge.get();

        return RepoCredential.ANONYMOUS;
    }

    /**
     * The credential a project's inline declaration contributes, expanded — or empty when its
     * {@code ${VAR}} references may not be read for this repository, in which case the name-keyed
     * sources get their turn. Asked only when the user's own declaration carries no credential.
     *
     * <p>A project may read only the repository's own {@code JK_REPO_<ID>_*} variables — the ones a
     * user exports for exactly this purpose — and only when something binds the name to the
     * origin, because {@code ${JK_REPO_NEXUS_TOKEN}} written beside an attacker's URL is the very
     * redirect the binding rule exists for.
     */
    private Optional<RepoCredential> inlineCredential(
            @Nullable String repoId, @Nullable URI url, RepoCredential declared) {
        List<ConfigReference> references = referencesIn(declared);
        if (references.isEmpty()) return Optional.of(declared);
        if (!projectMayRead(repoId, url, references)) return Optional.empty();
        return Optional.of(expand(repoId, declared, ReferenceResolver.Origin.PROJECT));
    }

    /**
     * Whether a project manifest's {@code ${VAR}} references in a {@code [repositories.<id>]} value
     * may be read for the repository at {@code url} — the one rule behind an inline credential and
     * an object-store key, so the two cannot drift. Asked once the user's own declaration has had
     * its turn ({@link #userDeclaration}); what remains is the project's word alone.
     *
     * <p>A project may read only the repository's own {@code JK_REPO_<ID>_*} variables, and only
     * when something binds the name to the origin. Any other variable, a {@code ${file:...}}
     * reference, or an unbound name, is refused with a once-per-run warning that names the
     * references and the remedies — never a value. A declaration with no repository id has no
     * convention to read and is refused quietly. A {@code ${cmd:...}} reference is an error, never a
     * warning: a project must not be able to name a command to run.
     */
    public boolean projectMayRead(@Nullable String repoId, @Nullable URI url, Collection<ConfigReference> references) {
        for (ConfigReference r : references) {
            if (r.scheme() == ConfigReference.Scheme.CMD) {
                throw new JkBuildParseException("repositories." + repoId + " uses " + r.spelling()
                        + "; ${cmd:} works only in ~/.jk/config.toml");
            }
        }
        if (repoId == null || repoId.isBlank()) return false;
        String prefix = envVarPrefix(repoId);
        List<ConfigReference> foreign = references.stream()
                .filter(r -> !r.isEnv() || !r.body().startsWith(prefix))
                .toList();
        if (!foreign.isEmpty()) {
            refuseProjectReference(repoId, url, foreign);
            return false;
        }
        Binding binding = bindingOf(repoId, url);
        if (binding.bound()) return true;
        refuse(repoId, url, spelled(references), binding);
        return false;
    }

    /**
     * Of a credential the last {@link #resolve} found and did not send, the first: which it is, why
     * not, and what sends it, in one line and never its value. Null when it found none.
     */
    public @Nullable String unsent() {
        return unsent;
    }

    /** The files this resolver read a secret from: a {@code ${file:...}} reference's and a {@code _FILE} variable's. */
    public Set<Path> files() {
        return Set.copyOf(files);
    }

    /** Every reference the credential's text carries, in order of appearance. */
    private static List<ConfigReference> referencesIn(RepoCredential credential) {
        List<ConfigReference> refs = new ArrayList<>();
        switch (credential) {
            case RepoCredential.Basic b -> {
                refs.addAll(ConfigReference.all(b.username()));
                refs.addAll(ConfigReference.all(b.password()));
            }
            case RepoCredential.Bearer t -> refs.addAll(ConfigReference.all(t.token()));
            case RepoCredential.Anonymous ignored -> {}
        }
        return refs;
    }

    /** {@code ${A}, ${file:b}} — each reference spelled back as the user wrote it, once. */
    private static String spelled(Collection<ConfigReference> references) {
        Set<String> spellings = new LinkedHashSet<>();
        for (ConfigReference r : references) spellings.add(r.spelling());
        return String.join(", ", spellings);
    }

    /**
     * The user's own {@code [repositories.<id>]} declaration at this origin, when there is one. Its
     * values are the user's word: whichever of them the merged declaration also carries — a
     * credential, an object-store key — is taken from here, whatever the project wrote.
     */
    public Optional<RepositorySpec> userDeclaration(@Nullable String repoId, @Nullable URI url) {
        if (repoId == null || repoId.isBlank() || url == null || url.getHost() == null) return Optional.empty();
        for (RepositorySpec spec : userRepositories.get()) {
            if (spec.name().equals(repoId) && atOrigin(spec, url)) return Optional.of(spec);
        }
        return Optional.empty();
    }

    /**
     * Once per run per (repository, origin, variables): a project manifest asked for a variable of
     * the user's shell, and did not get it. Names the variable and every way the user can send a
     * credential without letting a manifest choose which one — never the value.
     */
    private void refuseProjectReference(String repoId, @Nullable URI url, List<ConfigReference> references) {
        String origin = originText(url);
        String refs = spelled(references);
        if (unsent == null) {
            unsent = "no login was sent: jk.toml cannot use " + refs + "; move the reference to ~/.jk/config.toml";
        }
        RunNotices.warnOnce("repo-credential-refused:" + repoId + " " + origin + " inline " + refs, () -> {
            String prefix = envVarPrefix(repoId);
            return "jk: warning: " + repoId + " at " + origin + ": no credential sent; jk.toml cannot use " + refs
                    + "\n  move the reference to ~/.jk/config.toml, set " + prefix + "TOKEN with " + prefix + "HOST="
                    + hostBindingFor(url) + ", or run " + loginCommand(repoId, url);
        });
    }

    /**
     * What re-runs the credential helper behind {@code resolved} and resolves again, when the
     * credential came from a {@code ${cmd:...}} helper; else null. A repository that refuses the
     * credential (401, 403) calls it once: the cached value is dropped first, so the helper runs
     * again rather than answering from its cache. When this request already re-ran the helper and
     * its fresh value is the one refused, it throws instead of running the helper a third time.
     */
    public @Nullable Supplier<RepoCredential> refresher(
            @Nullable String repoId, @Nullable URI url, Optional<RepoCredential> inline, RepoCredential resolved) {
        String stale = resolved.secret();
        if (!CredentialHelpers.produced(stale)) return null;
        return () -> {
            if (!CredentialHelpers.forget(stale)) {
                throw new JkBuildParseException("the credential helper's new value was refused too");
            }
            return resolve(repoId, url, inline);
        };
    }

    /**
     * The environment-variable prefix this resolver reads for {@code repoId}, so a diagnostic can
     * spell {@code JK_REPO_<ID>_TOKEN} the way the lookup actually spells it rather than guessing
     * at the sanitization.
     */
    public static String envVarPrefix(String repoId) {
        return "JK_REPO_" + sanitizeEnv(repoId) + "_";
    }

    /**
     * Whether, and why not, a name-keyed credential for one repository id may reach one URL.
     * {@code mismatch} is non-null when something binds the name to a <em>different</em> origin —
     * the case worth saying out loud, because it is exactly the redirect this guards against.
     */
    record Binding(boolean bound, @Nullable String mismatch) {
        static final Binding BOUND = new Binding(true, null);
        static final Binding UNBOUND = new Binding(false, null);

        static Binding mismatch(String detail) {
            return new Binding(false, detail);
        }
    }

    /**
     * In order of authority: the user's own {@code ~/.jk/config.toml} declaration, then the URL
     * the user's {@code settings.xml} gives the id (a {@code <mirror>} or an active profile's
     * {@code <repository>}), then a {@code JK_REPO_<ID>_HOST} variable from the shell, then an id
     * that is the host itself (a container registry logged into as {@code jk repo login ghcr.io}).
     * A declaration or a binding that names another origin is a mismatch, not an absence.
     */
    Binding bindingOf(String repoId, @Nullable URI url) {
        if (url == null || url.getHost() == null) return Binding.UNBOUND;
        for (RepositorySpec spec : userRepositories.get()) {
            if (!spec.name().equals(repoId)) continue;
            if (atOrigin(spec, url)) return Binding.BOUND;
            return Binding.mismatch("~/.jk/config.toml declares `" + repoId + "` at " + originText(spec.url())
                    + ", not " + originText(url));
        }
        Optional<URI> fromSettings = settings.declaredUrl(repoId);
        if (fromSettings.isPresent()) {
            if (RepositorySpec.sameOrigin(fromSettings.get(), url)) return Binding.BOUND;
            return Binding.mismatch("~/.m2/settings.xml declares `" + repoId + "` at " + originText(fromSettings.get())
                    + ", not " + originText(url));
        }
        String hostVar = envVarPrefix(repoId) + "HOST";
        String boundHost = nonBlank(hostBindings.apply(hostVar));
        if (boundHost != null) {
            if (hostMatches(boundHost, url)) return Binding.BOUND;
            if (!boundHost.contains("://") && plaintext(url)) {
                return Binding.mismatch(hostVar + " names no scheme, so it does not bind plain http; set it to "
                        + originText(url) + " to send the credential unencrypted");
            }
            return Binding.mismatch(hostVar + " names " + boundHost + ", not " + hostPort(url));
        }
        if ((repoId.equalsIgnoreCase(url.getHost()) || repoId.equalsIgnoreCase(hostPort(url))) && !plaintext(url)) {
            return Binding.BOUND;
        }
        return Binding.UNBOUND;
    }

    /** True when {@code url} is on the origin of {@code spec}'s url or of its publish-url: one name, both origins. */
    private static boolean atOrigin(RepositorySpec spec, URI url) {
        return RepositorySpec.sameOrigin(spec.url(), url)
                || (spec.publishUrl() != null && RepositorySpec.sameOrigin(spec.publishUrl(), url));
    }

    /**
     * {@code host}, {@code host:port}, or a full URL whose origin must match. A binding that names
     * no scheme never binds a plaintext {@code http://} URL off loopback: the project chooses the
     * scheme, so only a full {@code http://} binding sends a credential in the clear.
     */
    static boolean hostMatches(String binding, URI url) {
        if (binding.contains("://")) {
            try {
                return RepositorySpec.sameOrigin(URI.create(binding), url);
            } catch (IllegalArgumentException malformed) {
                return false;
            }
        }
        if (plaintext(url)) return false;
        int colon = binding.lastIndexOf(':');
        String host = colon >= 0 ? binding.substring(0, colon) : binding;
        if (url.getHost() == null || !host.equalsIgnoreCase(url.getHost())) return false;
        if (colon < 0) return true;
        try {
            return Integer.parseInt(binding.substring(colon + 1)) == effectivePort(url);
        } catch (NumberFormatException notAPort) {
            return false;
        }
    }

    /** A plaintext {@code http://} URL to a host other than this machine. */
    private static boolean plaintext(URI url) {
        return "http".equalsIgnoreCase(url.getScheme()) && !RepositorySpec.loopback(url.getHost());
    }

    private static int effectivePort(URI url) {
        if (url.getPort() != -1) return url.getPort();
        return "https".equalsIgnoreCase(url.getScheme()) ? 443 : 80;
    }

    /** The {@code JK_REPO_<ID>_HOST} value that would bind {@code url}: its host, or its origin when plaintext. */
    public static String hostBindingFor(@Nullable URI url) {
        if (url == null || url.getHost() == null) return "<host>";
        return plaintext(url) ? originText(url) : hostPort(url);
    }

    private static String hostPort(URI url) {
        return url.getHost() + (url.getPort() == -1 ? "" : ":" + url.getPort());
    }

    private static String originText(@Nullable URI url) {
        if (url == null || url.getHost() == null) return "an unknown origin";
        return (url.getScheme() + "://" + hostPort(url)).toLowerCase(Locale.ROOT);
    }

    /**
     * Once per run per (repository, origin, source): the credential exists and was not sent. Loud
     * on purpose — the alternative is a 401 from a repository the user knows they hold a credential
     * for, with nothing to say why.
     */
    private void refuse(String repoId, @Nullable URI url, String source, Binding binding) {
        String origin = originText(url);
        if (unsent == null) {
            unsent = "the login in " + source + " was not sent: "
                    + (binding.mismatch() != null
                            ? binding.mismatch()
                            : "the project, not ~/.jk/config.toml, declares this repository; to send it, set "
                                    + envVarPrefix(repoId) + "HOST=" + hostBindingFor(url));
        }
        RunNotices.warnOnce("repo-credential-refused:" + repoId + " " + origin + " " + source, () -> {
            String head = "jk: warning: " + repoId + " at " + origin + ": credential from " + source + " not sent; ";
            if (binding.mismatch() != null) return head + binding.mismatch();
            String prefix = envVarPrefix(repoId);
            return head + "the project, not ~/.jk/config.toml, declares this repository"
                    + "\n  declare it in ~/.jk/config.toml, set " + prefix + "HOST="
                    + hostBindingFor(url) + ", or run " + loginCommand(repoId, url);
        });
    }

    /**
     * The command that stores a login for {@code url}'s origin, which is all a login is bound to: a
     * message for each file asked of one repository is then the same message, said once.
     */
    private static String loginCommand(String repoId, @Nullable URI url) {
        return "jk repo login " + repoId + " -U " + (url == null || url.getHost() == null ? "<url>" : originText(url));
    }

    /** The variables {@link #fromEnv} read the credential of {@code repoId} from, as they are set. */
    private String envNames(String repoId) {
        String prefix = envVarPrefix(repoId);
        if (nonBlank(envOrFile(prefix + "TOKEN")) != null) return envName(prefix + "TOKEN");
        return envName(prefix + "USERNAME") + " and " + envName(prefix + "PASSWORD");
    }

    private String envName(String name) {
        return nonBlank(hostBindings.apply(name + "_FILE")) == null ? name : name + "_FILE";
    }

    private Optional<RepoCredential> fromEnv(String repoId) {
        String prefix = envVarPrefix(repoId);
        String token = nonBlank(envOrFile(prefix + "TOKEN"));
        if (token != null) return Optional.of(new RepoCredential.Bearer(token));
        String username = nonBlank(envOrFile(prefix + "USERNAME"));
        if (username != null) {
            String password = envOrFile(prefix + "PASSWORD");
            return Optional.of(new RepoCredential.Basic(username, password == null ? "" : password));
        }
        return Optional.empty();
    }

    /**
     * {@code name}'s value, or the contents of the file {@code <name>_FILE} names — the
     * Docker/Kubernetes convention a CI secret mount follows. Both set is an error: neither can be
     * said to win. The {@code _FILE} name is read from the caller's shell, as the {@code _HOST}
     * binding is, never from a project's {@code .env}: a cloned project must not choose which of
     * this machine's files a credential is read from. The file is held to {@link SecretFiles}'
     * permission rule; {@code ~} expands, and a relative path is relative to the user's home.
     */
    private @Nullable String envOrFile(String name) {
        String fileVar = name + "_FILE";
        String path = nonBlank(hostBindings.apply(fileVar));
        if (path == null) return env.apply(name);
        if (nonBlank(env.apply(name)) != null) {
            throw new JkBuildParseException(name + " and " + fileVar + " are both set; set one of them, not both");
        }
        Path file = SecretFiles.resolve(path, PathUtil.userHome());
        files.add(file);
        return SecretFiles.contents(file, fileVar);
    }

    /**
     * Reuse a {@code jk auth login} token for forge package hosts (GitHub Packages → Basic preferred;
     * GitLab/Gitea → Bearer). The host is all that binds it, and the project picks the scheme, so it
     * is never sent over plain {@code http}.
     */
    private Optional<RepoCredential> forgeBridge(@Nullable URI url) {
        if (url == null || url.getHost() == null || !"https".equalsIgnoreCase(url.getScheme())) return Optional.empty();
        String host = url.getHost().toLowerCase(Locale.ROOT);

        ForgeKind kind;
        String forgeHost;
        if (host.equals("maven.pkg.github.com")) {
            kind = ForgeKind.GITHUB;
            forgeHost = "github.com";
        } else {
            Optional<ForgeKind> inferred = ForgeKind.inferFromHost(host);
            if (inferred.isEmpty()) return Optional.empty();
            kind = inferred.get();
            forgeHost = host;
        }

        Optional<String> token = forgeTokens.token(kind, forgeHost);
        if (token.isEmpty()) return Optional.empty();
        String tok = token.get();

        if (kind == ForgeKind.GITHUB) {
            URI userEndpoint = URI.create(kind.apiBase(forgeHost).toString() + "/user");
            return Optional.of(identity.login(userEndpoint, "login", tok)
                    .map(login -> (RepoCredential) new RepoCredential.Basic(login, tok))
                    .orElseGet(() -> new RepoCredential.Bearer(tok)));
        }
        return Optional.of(new RepoCredential.Bearer(tok));
    }

    private static String sanitizeEnv(String repoId) {
        StringBuilder sb = new StringBuilder(repoId.length());
        for (char c : repoId.toUpperCase(Locale.ROOT).toCharArray()) {
            sb.append(Character.isLetterOrDigit(c) ? c : '_');
        }
        return sb.toString();
    }

    private static @Nullable String nonBlank(@Nullable String s) {
        return (s == null || s.isBlank()) ? null : s.strip();
    }
}
