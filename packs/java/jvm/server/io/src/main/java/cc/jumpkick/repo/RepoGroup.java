// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.GroupClaims;
import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HeldOpen;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.ConnectFaults;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.http.SafeUri;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.BooleanSupplier;
import org.jspecify.annotations.Nullable;

/**
 * Ordered {@link MavenRepo}s with try-each / first-hit-wins semantics, plus two kinds of group
 * binding. An <em>exclusive</em> binding is a dependency-confusion defense: a claimed group is
 * discovered and fetched without a pin from the claiming repos alone. A
 * <em>routed</em> binding is a precedence rule between public repositories that share a
 * namespace: the claiming repos are asked first and alone when they answer, and every other
 * repository is asked when they all miss ({@code com.google.firebase} holds the Firebase Android
 * SDK on Google's Maven and {@code firebase-admin} on Central).
 */
public final class RepoGroup {

    /**
     * Process-wide local POM hits. Keyed by the repositories asked <em>and</em> GAV — exclusive
     * bindings and repo order are part of the question (a Central hit must not answer for a
     * Google-only exclusive group). Misses are not cached (may appear mid-session via fetch).
     * Entries have no TTL: published release GAVs are immutable; force / {@link #clearProcessFetchCache}
     * drop the memo when the caller does not trust the view.
     */
    private static final ConcurrentHashMap<String, RepoFetched> POM_HIT_CACHE = new ConcurrentHashMap<>();

    /** Same for non-POM artifacts (jars, classified artifacts). Keyed by repositories + GAVC+type. */
    private static final ConcurrentHashMap<String, RepoFetched> ARTIFACT_HIT_CACHE = new ConcurrentHashMap<>();

    /**
     * Process-wide {@link #availableVersions} memo, keyed by the repositories asked <em>and</em> the
     * {@code group:artifact}. Two groups pointing at different repositories see different version
     * lists, so the repository set is part of the identity — leaving it out let one group answer
     * for another.
     *
     * <p>Entries expire. {@link MavenMetadataCache} is the layer that decides when a version list is
     * stale, with a TTL and a conditional GET; this memo only skips re-parsing what that layer
     * already handed over. Living for the life of the process would put it above that decision, and
     * in the resident engine "the life of the process" is days — a version published after the
     * first resolve would stay invisible. A group that asks a loopback repository is not memoized
     * at all: the port names whatever process holds it now ({@link RepoMisses#memoizes}).
     */
    private static final ConcurrentHashMap<String, VersionsEntry> VERSIONS_CACHE = new ConcurrentHashMap<>();

    /** Long enough to cover one build's resolves, short enough that a daemon re-checks. */
    private static final long VERSIONS_TTL_NANOS = Duration.ofSeconds(60).toNanos();

    record VersionsEntry(List<String> versions, long expiresAtNanos) {
        boolean expired() {
            return expired(Clock.SYSTEM.nanos());
        }

        boolean expired(long nowNanos) {
            return nowNanos - expiresAtNanos >= 0;
        }
    }

    /**
     * When the inserting path last swept expired lists out. A list of a popular artifact runs to
     * kilobytes, and an expired one is otherwise only removed when its own key is asked again, so
     * a session that resolved many workspaces held thousands of them past their TTL.
     */
    private static final AtomicLong VERSIONS_SWEPT_AT = new AtomicLong(Clock.SYSTEM.nanos());

    /** Entries a hit memo holds before it starts over, so a long session cannot keep every fetch. */
    private static final int HIT_CACHE_MAX = 16_384;

    private static final int VERSIONS_CACHE_MAX = 8_192;

    /** Drop the POM and artifact hit memos and return how many entries went; for the idle engine. */
    public static int dropHitMemos() {
        int dropped = POM_HIT_CACHE.size() + ARTIFACT_HIT_CACHE.size();
        POM_HIT_CACHE.clear();
        ARTIFACT_HIT_CACHE.clear();
        return dropped;
    }

    /** Drop the version-list memo and return how many lists went; for the idle engine. */
    public static int dropVersionsMemo() {
        int dropped = VERSIONS_CACHE.size();
        VERSIONS_CACHE.clear();
        return dropped;
    }

    /**
     * Remove every version list in {@code cache} expired at {@code nowNanos}, and say how many went.
     * The inserting path runs this at most once per TTL, so the memo holds about two TTLs of lists.
     */
    static int sweepExpired(Map<String, VersionsEntry> cache, long nowNanos) {
        int before = cache.size();
        cache.values().removeIf(e -> e.expired(nowNanos));
        return before - cache.size();
    }

    /** {@code cache.put}-ready: a memo at its cap starts over rather than refusing the entry. */
    private static void admit(ConcurrentHashMap<String, ?> cache, int max) {
        if (cache.size() >= max) cache.clear();
    }

    /** Drop the process fetch memos, the hits and the misses alike (force / tests). */
    public static void clearProcessFetchCache() {
        POM_HIT_CACHE.clear();
        ARTIFACT_HIT_CACHE.clear();
        RepoMisses.clear();
        ConnectFaults.forget();
    }

    /** Drop process-wide version lists (force / tests). */
    public static void clearProcessVersionsCache() {
        VERSIONS_CACHE.clear();
    }

    private final List<MavenRepo> repos;
    /** The repositories this group asks, as a stable string — part of every process memo's key. */
    private final String repoIdentity;
    /** Parallel to {@link #repos}: the groups each repo claims for itself (empty = none). */
    private final List<List<Claim>> exclusiveGroups;
    /** Parallel to {@link #repos}: routed group patterns per repo (empty = no routing claim). */
    private final List<List<Claim>> routedGroups;
    /**
     * The repositories the manifest declares {@code blocked = true}: known, never asked, named in
     * the failure of a package nothing here serves.
     */
    private final List<RepositorySpec> blocked;

    /**
     * How many of the last repositories stand for this machine's installs ({@link
     * #withLocalInstalls}): asked for a version only when a resolve names it and no other
     * repository lists it, and for a {@code -SNAPSHOT} ahead of every repository.
     */
    private final int localInstalls;

    private final Set<String> builtIns;

    public RepoGroup(List<MavenRepo> repos) {
        this(repos, null);
    }

    /**
     * @param exclusiveGroups parallel list of exclusive group patterns per repo; {@code null} or
     * shorter lists are treated as no bindings for those entries
     */
    public RepoGroup(List<MavenRepo> repos, @Nullable List<List<String>> exclusiveGroups) {
        this(repos, exclusiveGroups, null);
    }

    /**
     * @param exclusiveGroups parallel list of exclusive group patterns per repo
     * @param routedGroups parallel list of routed group patterns per repo; a repo may carry both
     * kinds, and an exclusive claim on a group outranks any routing claim on it
     */
    public RepoGroup(
            List<MavenRepo> repos,
            @Nullable List<List<String>> exclusiveGroups,
            @Nullable List<List<String>> routedGroups) {
        this(repos, claims(exclusiveGroups), claims(routedGroups), List.of(), 0, Set.of());
    }

    /** As the constructor, each exclusive claim at the rank it was made at. */
    public static RepoGroup claiming(
            List<MavenRepo> repos, List<List<Claim>> exclusiveGroups, List<List<String>> routedGroups) {
        return new RepoGroup(repos, exclusiveGroups, claims(routedGroups), List.of(), 0, Set.of());
    }

    private static @Nullable List<List<Claim>> claims(@Nullable List<List<String>> patterns) {
        if (patterns == null) return null;
        List<List<Claim>> out = new ArrayList<>(patterns.size());
        for (List<String> p : patterns) out.add(p == null ? List.of() : Claim.of(p, 0));
        return out;
    }

    private RepoGroup(
            List<MavenRepo> repos,
            @Nullable List<List<Claim>> exclusiveGroups,
            @Nullable List<List<Claim>> routedGroups,
            List<RepositorySpec> blocked,
            int localInstalls,
            Set<String> builtIns) {
        Objects.requireNonNull(repos, "repos");
        if (repos.isEmpty()) {
            throw new IllegalArgumentException("RepoGroup must contain at least one repo");
        }
        this.repos = List.copyOf(repos);
        this.exclusiveGroups = normalizePatterns(this.repos.size(), exclusiveGroups);
        this.routedGroups = normalizePatterns(this.repos.size(), routedGroups);
        this.blocked = List.copyOf(blocked);
        this.localInstalls = localInstalls;
        this.builtIns = Set.copyOf(builtIns);
        // Bindings change which repos are eligible for a coordinate, so
        // they are part of the question every memo answers — two groups with the same URLs but
        // different bindings must never share memo entries. Each repository is named by the URL its
        // requests open, the mirror's when one answers for it: a settings.xml edit that routes it
        // elsewhere asks a new question, which the old mirror's answers must not settle.
        StringBuilder id = new StringBuilder();
        for (int i = 0; i < this.repos.size(); i++) {
            if (i > 0) id.append(',');
            id.append(this.repos.get(i).fetchBase());
            for (Claim c : this.exclusiveGroups.get(i)) id.append('!').append(c.text());
            for (Claim c : this.routedGroups.get(i)) id.append('>').append(c.text());
        }
        if (localInstalls > 0) id.append("|l").append(localInstalls);
        for (RepositorySpec b : this.blocked)
            for (Claim c : b.claims()) id.append("|b").append(c.text());
        this.repoIdentity = id.toString();
    }

    public static RepoGroup of(MavenRepo single) {
        return new RepoGroup(List.of(single));
    }

    /** This group with {@code blocked} as the repositories it knows of and never asks. */
    public RepoGroup withBlocked(List<RepositorySpec> blocked) {
        if (blocked.isEmpty()) return this;
        return new RepoGroup(repos, exclusiveGroups, routedGroups, blocked, localInstalls, builtIns);
    }

    /** Automatically supplied repositories, tried after configured repositories for pinned files. */
    public RepoGroup withBuiltIns(Set<String> names) {
        return new RepoGroup(repos, exclusiveGroups, routedGroups, blocked, localInstalls, names);
    }

    /** The repositories declared {@code blocked = true}: never asked, named when nothing else serves a package. */
    public List<RepositorySpec> blocked() {
        return blocked;
    }

    /**
     * This group with {@code leading}, repositories a POM under import declares, asked ahead of its
     * others and claiming nothing: a group a repository here claims is still asked of that one alone.
     */
    public RepoGroup withDeclaredAhead(List<MavenRepo> leading) {
        if (leading.isEmpty()) return this;
        List<MavenRepo> merged = new ArrayList<>(leading);
        merged.addAll(repos);
        return new RepoGroup(
                merged,
                padded(leading.size(), exclusiveGroups, 0),
                padded(leading.size(), routedGroups, 0),
                blocked,
                localInstalls,
                builtIns);
    }

    /**
     * This group followed by {@code trailing}, which answer only when every repository here has
     * missed: the repositories a dependency's POM declares for its own subtree. They carry no
     * binding. They go ahead of this machine's installs,
     * which stay last ({@link #withLocalInstalls}).
     */
    public RepoGroup withReposAppended(List<MavenRepo> trailing) {
        if (trailing == null || trailing.isEmpty()) return this;
        int declared = repos.size() - localInstalls;
        List<MavenRepo> merged = new ArrayList<>(repos.size() + trailing.size());
        merged.addAll(repos.subList(0, declared));
        merged.addAll(trailing);
        merged.addAll(repos.subList(declared, repos.size()));
        return new RepoGroup(
                merged,
                padded(0, exclusiveGroups.subList(0, declared), trailing.size() + localInstalls),
                padded(0, routedGroups.subList(0, declared), trailing.size() + localInstalls),
                blocked,
                localInstalls,
                builtIns);
    }

    /**
     * This group followed by {@code installs}, the directories this machine's {@code jk install}
     * writes (the Maven local repository, jk's {@code repos/jk-local} shelf). They carry no binding,
     * so a group a repository claims never reaches them. A version is asked of them only when a
     * resolve names it ({@link #availableVersions}: a pin, a POM edge) and no other repository lists
     * it, so a floating selector never lands on what a machine happened to install; a {@code
     * -SNAPSHOT} is fetched from them first, a release last. One whose URL a repository here
     * already has is left out: that repository answers for it as declared.
     */
    public RepoGroup withLocalInstalls(List<MavenRepo> installs) {
        List<MavenRepo> added = new ArrayList<>();
        for (MavenRepo install : installs) {
            boolean known = false;
            for (MavenRepo repo : repos) known |= repo.fetchBase().equals(install.fetchBase());
            if (!known) added.add(install);
        }
        if (added.isEmpty()) return this;
        List<MavenRepo> merged = new ArrayList<>(repos);
        merged.addAll(added);
        return new RepoGroup(
                merged,
                padded(0, exclusiveGroups, added.size()),
                padded(0, routedGroups, added.size()),
                blocked,
                localInstalls + added.size(),
                builtIns);
    }

    /** True when {@code repo} is one of this machine's installs ({@link #withLocalInstalls}). */
    public boolean isLocalInstall(MavenRepo repo) {
        for (int i = repos.size() - localInstalls; i < repos.size(); i++) {
            if (repos.get(i) == repo) return true;
        }
        return false;
    }

    /** This machine's installs ({@link #withLocalInstalls}), in the order they are asked. */
    public List<MavenRepo> localInstalls() {
        return repos.subList(repos.size() - localInstalls, repos.size());
    }

    /** {@code patterns} with {@code before} empty entries ahead of it and {@code after} behind it. */
    private static List<List<Claim>> padded(int before, List<List<Claim>> patterns, int after) {
        List<List<Claim>> out = new ArrayList<>(before + patterns.size() + after);
        for (int i = 0; i < before; i++) out.add(List.of());
        out.addAll(patterns);
        for (int i = 0; i < after; i++) out.add(List.of());
        return out;
    }

    public List<MavenRepo> repos() {
        return repos;
    }

    /**
     * One sentence per repository a settings.xml mirror answers for: which mirror, at which URL,
     * and that the lock keeps recording the repository itself.
     */
    public List<String> mirrorNotes() {
        List<String> out = new ArrayList<>();
        for (MavenRepo repo : repos) {
            repo.mirror()
                    .ifPresent(m -> out.add("repository `" + repo.name() + "` is reached through " + m.label() + " at "
                            + SafeUri.forMessage(m.url()) + "; the lock records `" + repo.name() + "` at "
                            + SafeUri.forMessage(repo.baseUrl())));
        }
        return List.copyOf(out);
    }

    /**
     * One sentence per artifact whose checksum deserved a line this run, over the repositories
     * asked; see {@link MavenRepo#checksumNotes()}.
     */
    public List<String> checksumNotes() {
        List<String> out = new ArrayList<>();
        for (MavenRepo repo : repos) out.addAll(repo.checksumNotes());
        out.sort(null);
        return List.copyOf(out);
    }

    /**
     * Stable identity of the repositories this group asks, each by the URL its requests open. Part of
     * every process-wide fetch / versions / effective-POM memo key so one group's answer cannot stand
     * in for another's.
     */
    public String processIdentity() {
        return repoIdentity;
    }

    public Optional<RepoFetched> tryFetchPom(Coordinate coord) throws IOException, InterruptedException {
        String key = repoIdentity + "|" + coord.toGav();
        boolean memo = memoizes(coord);
        RepoFetched hit = memo ? liveHit(POM_HIT_CACHE, key) : null;
        if (hit != null) return Optional.of(hit);
        Optional<RepoFetched> found = tryFetch(coord, MavenRepo::tryLocalPom, MavenRepo::fetchPom);
        if (found.isPresent() && memo) {
            admit(POM_HIT_CACHE, HIT_CACHE_MAX);
            POM_HIT_CACHE.putIfAbsent(key, found.get());
        }
        return found;
    }

    /**
     * {@code coord}'s file from the first repository that has it. Empty is an answer: the
     * repositories, or the coordinate's POM, say no such file is published. A file that could not
     * be asked for (offline and not on this machine, a transport failure) is thrown, naming it.
     */
    public Optional<RepoFetched> tryFetchArtifact(Coordinate coord) throws IOException, InterruptedException {
        return tryFetchArtifact(coord, NO_ABORT);
    }

    /**
     * The repository that served {@code coord}'s POM through this group — the process memo, a
     * local copy or a fetch — or empty when none did. What a row with no file of its own records as
     * its source: the repository that answered for the coordinate, never one that served nothing.
     */
    public Optional<MavenRepo> pomRepository(Coordinate coord) throws InterruptedException {
        try {
            return tryFetchPom(coord).map(RepoFetched::repo);
        } catch (IOException unreachable) {
            return Optional.empty();
        }
    }

    /**
     * As {@link #tryFetchArtifact(Coordinate)} with a cooperative abort signal: once
     * {@code abort} turns true the fetch stops at the next leg boundary — after a local probe,
     * before the network leg, before/after host-permit acquisition — with a
     * {@link MavenRepo.FetchAbortedException}. Legs in progress always complete cleanly.
     */
    public Optional<RepoFetched> tryFetchArtifact(Coordinate coord, BooleanSupplier abort)
            throws IOException, InterruptedException {
        String key = artifactKey(coord);
        boolean memo = memoizes(coord);
        RepoFetched hit = memo ? liveHit(ARTIFACT_HIT_CACHE, key) : null;
        if (hit != null) return Optional.of(hit);
        Optional<RepoFetched> found = tryFetch(
                coord,
                (repo, c) -> repo.tryLocalArtifact(c, null, abort),
                (repo, c) -> repo.fetchArtifact(c, abort),
                abort,
                pomHolder(coord),
                false);
        if (found.isPresent() && memo) {
            admit(ARTIFACT_HIT_CACHE, HIT_CACHE_MAX);
            ARTIFACT_HIT_CACHE.putIfAbsent(key, found.get());
        }
        return found;
    }

    /**
     * The SHA-256 a repository of this group publishes beside {@code coord}'s artifact, read without
     * the artifact ({@link MavenRepo#publishedSha256}): the repository that served its POM when known,
     * else each that serves its version, in order. Empty when none publishes one; a repository that
     * does not answer is passed over, and the caller downloads the artifact instead.
     */
    public Optional<RepoPublished> tryPublishedSha256(Coordinate coord) throws InterruptedException {
        MavenRepo holder = pomHolder(coord);
        List<MavenRepo> candidates = new ArrayList<>();
        if (holder != null) {
            candidates.add(holder);
        } else {
            for (MavenRepo repo : remotesFor(coord)) {
                if (repo.serves(coord.version())) candidates.add(repo);
            }
        }
        for (MavenRepo repo : candidates) {
            try {
                Optional<String> hex = repo.publishedSha256(coord);
                if (hex.isPresent()) return Optional.of(new RepoPublished(repo, hex.get()));
            } catch (IOException e) {
                Log.debug("no published checksum of " + coord + " from " + repo.name(), e);
            }
        }
        return Optional.empty();
    }

    /**
     * Have the repositories asked for {@code coord}'s artifact again where all that is known is that
     * they had none before {@code asOf}: a lock that is to say nobody publishes it says so of now, not
     * of the day a miss is remembered. What was answered since {@code asOf} stands, so the members of a
     * workspace, locked together, ask once between them. Offline nothing is forgotten.
     */
    public void forgetMiss(Coordinate coord, Instant asOf) {
        if (SessionContext.current().config().offlineOr(false)) return;
        for (MavenRepo repo : repos) repo.forgetMiss(coord, asOf);
    }

    /** A digest {@code repo} publishes for an artifact this group did not download. */
    public record RepoPublished(MavenRepo repo, String sha256) {}

    /**
     * The repository that served {@code coord}'s POM through this group, when the process memo still
     * holds it; null when no POM was asked here. Its answer on the artifact leg settles the coordinate:
     * a GAV's POM and its files are published together, so a jar it says is not there is not there.
     */
    private @Nullable MavenRepo pomHolder(Coordinate coord) {
        RepoFetched pom = liveHit(POM_HIT_CACHE, repoIdentity + "|" + coord.toGav());
        return pom == null ? null : pom.repo();
    }

    private String artifactKey(Coordinate coord) {
        return repoIdentity
                + "|"
                + coord.toGav()
                + "\0"
                + (coord.type() == null ? "" : coord.type())
                + "\0"
                + (coord.classifier() == null ? "" : coord.classifier());
    }

    /**
     * Fetch an artifact under its SHA-256 pin, preferring the POM's repository when known. A pinned
     * file is known to exist: empty means only that it was not found from here, offline too, and
     * every caller that needs the file refuses it.
     */
    public Optional<RepoFetched> tryFetchArtifact(Coordinate coord, @Nullable String expectedSha256Hex)
            throws IOException, InterruptedException {
        if (expectedSha256Hex == null) return tryFetchArtifact(coord);
        return tryFetchPinned(coord, expectedSha256Hex, null, NO_ABORT);
    }

    /**
     * Fetch a pinned file from its recorded source first and store it under that source. A group a
     * repository claims is asked of its claimants alone, whatever source the pin records: the
     * coordinate is not another repository's to see, though its bytes would be refused.
     */
    public Optional<RepoFetched> tryFetchPinned(
            Coordinate coord, String expectedSha256Hex, @Nullable MavenRepo source, BooleanSupplier abort)
            throws IOException, InterruptedException {
        Objects.requireNonNull(expectedSha256Hex, "sha256 pin");
        String key = artifactKey(coord);
        RepoFetched memo = ARTIFACT_HIT_CACHE.get(key);
        if (memo != null && !expectedSha256Hex.equalsIgnoreCase(memo.fetched().sha256())) {
            ARTIFACT_HIT_CACHE.remove(key, memo);
        }

        MavenRepo holder = source == null ? pomHolder(coord) : source;
        List<MavenRepo> remotes = remotesFor(coord);
        List<MavenRepo> candidates = new ArrayList<>();
        if (holder != null && (!claimed(coord) || isLocalInstall(holder) || sameSourceIn(remotes, holder)))
            candidates.add(holder);
        for (boolean builtIn : List.of(false, true)) {
            for (MavenRepo repo : remotes) {
                if (builtIns.contains(repo.name()) == builtIn
                        && repo.serves(coord.version())
                        && (holder == null || !sameSource(holder, repo))) {
                    candidates.add(repo);
                }
            }
        }

        if (source == null) {
            for (MavenRepo repo : repos.subList(repos.size() - localInstalls, repos.size())) {
                if (holder == null || !sameSource(holder, repo)) candidates.add(repo);
            }
        }

        FetchFanOut failures = new FetchFanOut(coord, source == null ? holder : null);
        IOException mismatch = null;
        for (MavenRepo repo : candidates) {
            if (abort.getAsBoolean()) throw new MavenRepo.FetchAbortedException("fetch aborted for " + coord);
            MavenRepo.Fetched fetched;
            try {
                fetched = RepoLegs.await(
                        RepoLegs.legs(List.of(repo), r -> r.fetchArtifact(coord, expectedSha256Hex, abort))
                                .getFirst()
                                .future());
            } catch (MavenRepo.ChecksumMismatchException wrongBytes) {
                if (mismatch == null) mismatch = wrongBytes;
                MavenRepo.notePinnedMismatch(coord, repo.name());
                continue;
            } catch (MavenRepo.ArtifactNotFoundException missing) {
                failures.missed(repo, missing, isLocalInstall(repo));
                continue;
            } catch (MavenRepo.FetchAbortedException | HeldOpen.Held stopped) {
                throw stopped;
            } catch (IOException transport) {
                failures.failed(repo, transport);
                continue;
            }
            if (source != null && repo != source) {
                fetched = source.placePinnedFallback(coord, fetched, expectedSha256Hex);
                SessionContext.current().io().alternateLockedFile();
                return Optional.of(new RepoFetched(source, fetched));
            }
            return Optional.of(new RepoFetched(repo, fetched));
        }
        if (mismatch != null) throw mismatch;
        failures.settle();
        return Optional.empty();
    }

    /** The repositories {@code coord}'s file may be asked of, in order, this machine's installs left out. */
    private List<MavenRepo> remotesFor(Coordinate coord) {
        List<MavenRepo> asked = claimed(coord) ? eligibleRepos(coord) : repos;
        List<MavenRepo> out = new ArrayList<>(asked.size());
        for (MavenRepo repo : asked) if (!isLocalInstall(repo)) out.add(repo);
        return out;
    }

    /** Whether a repository claims {@code coord}'s group, so that its claimants alone are asked. */
    public boolean claimed(Coordinate coord) {
        return !claimants(coord).isEmpty();
    }

    /**
     * The indices of the repositories that claim {@code coord}'s group, a blocked one's past the
     * last of {@link #repos}: its claim holds, so nobody is asked for what it alone may serve.
     */
    private List<Integer> claimants(Coordinate coord) {
        return claimants(coord.group());
    }

    private List<Integer> claimants(String group) {
        if (blocked.isEmpty()) return GroupClaims.claimants(exclusiveGroups, group);
        List<List<Claim>> all = new ArrayList<>(exclusiveGroups);
        for (RepositorySpec b : blocked) all.add(b.claims());
        return GroupClaims.claimants(all, group);
    }

    /**
     * Whether files of {@code group} under {@code tree}, a directory of the store's {@code repos/},
     * may be taken for what a repository here serves: no repository claims the group, or the tree is
     * a claimant's. What another repository served before the claim stays in the store beside it.
     */
    public boolean answersFrom(Path tree, String group) {
        List<Integer> claimants = claimants(group);
        if (claimants.isEmpty()) return true;
        for (int i : claimants) if (i < repos.size() && repos.get(i).keepsIn(tree)) return true;
        return false;
    }

    /**
     * Whether a lock row of {@code coord} from {@code source} ({@code <name>+<url>}) is from a
     * repository that may serve it: no repository claims the group, or a claimant has that URL.
     */
    public boolean answersFrom(String source, Coordinate coord) {
        if (!claimed(coord)) return true;
        String url = source.substring(source.indexOf('+') + 1);
        for (MavenRepo repo : eligibleRepos(coord)) {
            String own = repo.baseUrl().toString();
            if (trimmed(own).equals(trimmed(url))) return true;
        }
        return false;
    }

    private static String trimmed(String url) {
        return url.endsWith("/") ? url.substring(0, url.length() - 1) : url;
    }

    /**
     * Who claims what here, jk's own claims apart, as a short name for a directory: null when no
     * manifest or configuration claims a group. What the store keeps of a resolve made under claims
     * is kept by this name, so nothing another set of repositories answered stands in for it.
     */
    public @Nullable String claimsName() {
        // Sorted: members ask one set of repositories, each in an order of its own.
        Set<String> claims = new TreeSet<>();
        for (int i = 0; i < repos.size(); i++) {
            for (Claim c : exclusiveGroups.get(i)) {
                if (c.rank() < GroupClaims.BUILT_IN) {
                    claims.add(c.text() + " " + repos.get(i).baseUrl() + "\n");
                }
            }
        }
        for (Claim c : blockedClaims()) claims.add(c.text() + " blocked\n");
        if (claims.isEmpty()) return null;
        return Hashing.sha256Hex(String.join("", claims).getBytes(StandardCharsets.UTF_8))
                .substring(0, 16);
    }

    /**
     * The repositories, by name, that claim {@code group} and are not asked for it, since a stronger
     * claim gives it to {@link #claimantNames}: named when the group's packages are found nowhere.
     */
    public List<String> outranked(String group) {
        List<Integer> asked = claimants(group);
        List<String> out = new ArrayList<>();
        for (int i = 0; i < repos.size(); i++) {
            if (!asked.isEmpty() && !asked.contains(i) && claimsForPeople(exclusiveGroups.get(i), group))
                out.add(repos.get(i).name());
        }
        return out;
    }

    private static boolean claimsForPeople(List<Claim> claims, String group) {
        return claims.stream()
                .anyMatch(c -> c.rank() < GroupClaims.BUILT_IN && GroupClaims.matches(c.pattern(), group));
    }

    /** The names of the repositories {@code group} is asked of by claim, blocked ones among them; empty when none claims it. */
    public List<String> claimantNames(String group) {
        return claimants(group).stream()
                .map(i -> i < repos.size()
                        ? repos.get(i).name()
                        : blocked.get(i - repos.size()).name())
                .toList();
    }

    /** The groups claimed here, by whichever repository, blocked ones' among them. */
    public List<Claim> claims() {
        List<Claim> out = new ArrayList<>();
        for (List<Claim> own : exclusiveGroups) out.addAll(own);
        out.addAll(blockedClaims());
        return List.copyOf(out);
    }

    /** The claims of the repositories never asked: a group one of them holds is asked of nobody. */
    public List<Claim> blockedClaims() {
        return blocked.stream().flatMap(b -> b.claims().stream()).toList();
    }

    /** The groups {@code repo}, one of this group's, claims for itself. */
    public List<Claim> claims(MavenRepo repo) {
        return exclusiveGroups.get(repos.indexOf(repo));
    }

    private static boolean sameSourceIn(List<MavenRepo> repos, MavenRepo repo) {
        for (MavenRepo r : repos) if (sameSource(r, repo)) return true;
        return false;
    }

    private static boolean sameSource(MavenRepo a, MavenRepo b) {
        return a.name().equals(b.name()) && a.baseUrl().equals(b.baseUrl());
    }

    /**
     * Whether a hit for {@code coord} may be kept in a process memo: not a non-unique snapshot's,
     * whose bytes a re-install or a deploy replaces, so every fetch asks its repository again.
     */
    private static boolean memoizes(Coordinate coord) {
        return !Versions.isNonUniqueSnapshot(coord.version());
    }

    /**
     * Return a process-memo hit only when its on-disk payload is still a regular file of the size
     * the hit recorded (one stat); a path gone or changed under the memo (cache GC, a manual wipe,
     * a truncated file) is dropped so the store is asked again.
     */
    private @Nullable RepoFetched liveHit(ConcurrentHashMap<String, RepoFetched> cache, String key) {
        RepoFetched hit = cache.get(key);
        if (hit == null) return null;
        Path path = hit.fetched().cachePath();
        if (path != null) {
            try {
                BasicFileAttributes attrs = Files.readAttributes(path, BasicFileAttributes.class);
                if (attrs.isRegularFile() && attrs.size() == hit.fetched().size()) return rebound(hit);
            } catch (IOException gone) {
                // dropped below
            }
        }
        cache.remove(key, hit);
        return null;
    }

    /** {@link #availableVersions(Coordinate, Set, boolean)} wanting nothing in particular: releases only. */
    public List<String> availableVersions(Coordinate coord) throws IOException, InterruptedException {
        return availableVersions(coord, Set.of(), false);
    }

    /**
     * Release-version discovery across eligible remotes, the way Maven finds an exact version:
     * repos are asked in order (repo order is the precedence contract — Central before Google for
     * unbound GAs, exclusive claimants alone for claimed groups) and the walk stops at the first
     * repo that advertises a release, unless a version in {@code wanted} — an exact pin, a version
     * a POM edge wrote — is still missing, in which case the remaining repos are asked and their
     * catalogs unioned. A repo whose policy leaves out releases is not asked for them, and its
     * {@code -SNAPSHOT} entries are dropped from every repo whose policy leaves out snapshots.
     *
     * <p>{@code snapshots} adds the {@code -SNAPSHOT} entries of every snapshot-serving repo: the
     * {@code snapshot} selector, or a wanted version that is one. Without it a snapshot is never a
     * candidate, so a floating selector cannot land on one.
     *
     * <p>One {@code maven-metadata.xml} read per GAV is the common case: the first repo answers
     * and nothing is wanted beyond what it lists. When a version is wanted, every catalog is read
     * at once and the union is folded in repository order, so a catalog split across remotes costs
     * the slowest read rather than one read per remote.
     */
    public List<String> availableVersions(Coordinate coord, Set<String> wanted, boolean snapshots)
            throws IOException, InterruptedException {
        return availableVersions(coord, wanted, snapshots, null);
    }

    /**
     * The release versions the repositories list of a {@code group:artifact}, and the repositories
     * that were asked for them and gave no answer, in the order asked.
     */
    public record Listing(List<String> versions, Map<MavenRepo, Silence> silent) {}

    /**
     * Why a repository gave no answer, and whether the package can do without it: one the resolve
     * goes on without or declared {@code optional}, or one jk supplies itself and asks last, which
     * serves none of the package's group.
     */
    public record Silence(IOException why, boolean dispensable) {}

    /**
     * {@link #availableVersions(Coordinate)} for a caller that says which repositories did not
     * answer: none stops the walk, one that got no answer and one that answered an error alike, and
     * no list of versions remembered from an earlier ask hides either.
     */
    public Listing listing(Coordinate coord) throws InterruptedException {
        Map<MavenRepo, Silence> silent = new LinkedHashMap<>();
        try {
            return new Listing(availableVersions(coord, Set.of(), false, silent), silent);
        } catch (IOException unread) {
            throw new UncheckedIOException(unread); // none of a repository's: silent takes those
        }
    }

    /** As above; {@code silent}, when given, takes each repository that did not answer. */
    private List<String> availableVersions(
            Coordinate coord, Set<String> wanted, boolean snapshots, @Nullable Map<MavenRepo, Silence> silent)
            throws IOException, InterruptedException {
        // The session's offline flag changes what MavenRepo.availableVersions even measures for a
        // remote repository (local store listing vs remote metadata), so it is part of the question:
        // an --offline session's [] must not poison an online session for the TTL, nor may
        // network-derived lists leak into offline resolves.
        boolean offline = SessionContext.current().config().offlineOr(false);
        String key = (offline ? "offline|" : "online|") + (snapshots ? "snapshots|" : "") + repoIdentity + "|"
                + coord.group() + ":" + coord.artifact();
        // Force means the caller does not trust any cached view of what exists; a loopback
        // repository's answer speaks for the process that holds the port right now.
        boolean force = MavenMetadataCache.forceRevalidate()
                || SessionContext.current().config().forceOr(false);
        boolean memoable = !force && silent == null && memoizesEveryRepo();
        List<MavenRepo> eligible = eligibleRepos(coord);
        List<MavenRepo> candidates = new ArrayList<>(eligible);
        candidates.addAll(lastResortRepos(coord, eligible));
        if (memoable) {
            VersionsEntry cached = VERSIONS_CACHE.get(key);
            if (cached != null && !cached.expired()) {
                List<String> unlisted = missing(wanted, cached.versions());
                if (unlisted.isEmpty()) return cached.versions();
                // The catalogs are memoised; what this machine installed never is.
                List<String> installed = installedVersions(coord, candidates, unlisted);
                if (installed.size() == unlisted.size()) return withInstalled(cached.versions(), installed);
            }
            if (cached != null) VERSIONS_CACHE.remove(key, cached);
        }
        List<MavenRepo> asked = new ArrayList<>();
        int firstWave = 0; // the eligible repositories among asked; the last-resort ones follow
        for (MavenRepo repo : candidates) {
            if (isLocalInstall(repo)) continue;
            if (repo.servesReleases() || (snapshots && repo.servesSnapshots())) {
                asked.add(repo);
                if (eligible.contains(repo)) firstWave = asked.size();
            }
        }
        // With nothing asked for by name the first catalog that answers ends the walk, so it alone
        // is read. When a version is wanted, every catalog is read at once and folded in repository
        // order: the answer a repo-by-repo walk gives, at the wall of the slowest remote rather than
        // the sum of them. The last-resort repositories (the bound specialists: jk's shelf, Google's
        // Maven, which serve none of the group) are a second wave, started only when the eligible
        // ones left the walk unanswered: read at once with the first, they cost a request each for
        // every coordinate whose versions were listed, and their answers were skipped.
        boolean fanOut = asked.size() > 1 && (!wanted.isEmpty() || snapshots);
        List<RepoLegs.Leg<List<String>>> catalogs = new ArrayList<>();
        if (fanOut) catalogs.addAll(RepoLegs.legs(asked.subList(0, firstWave), repo -> repo.availableVersions(coord)));
        LinkedHashSet<String> union = new LinkedHashSet<>();
        boolean releaseFound = false;
        // A repository passed over said nothing about the coordinate, so the walk's answer is this
        // resolve's alone: the next one asks it again, and must not read this answer from the memo.
        boolean passedOver = false;
        IOException firstFailure = null;
        List<String> said = new ArrayList<>(); // what each repository read said, for a failure
        try {
            for (int i = 0; i < asked.size(); i++) {
                MavenRepo repo = asked.get(i);
                if (releaseFound && union.containsAll(wanted) && !(snapshots && repo.servesSnapshots())) continue;
                if (fanOut && i == catalogs.size()) {
                    // The second wave: every last-resort repository the walk may still read, at once.
                    List<MavenRepo> rest = new ArrayList<>();
                    for (MavenRepo r : asked.subList(i, asked.size())) {
                        if (!(releaseFound && union.containsAll(wanted)) || (snapshots && r.servesSnapshots()))
                            rest.add(r);
                    }
                    List<MavenRepo> wave = rest;
                    var legs = RepoLegs.legs(wave, r -> r.availableVersions(coord));
                    for (MavenRepo r : asked.subList(i, asked.size())) {
                        int at = wave.indexOf(r);
                        catalogs.add(at >= 0 ? legs.get(at) : RepoLegs.Leg.finished(new CompletableFuture<>()));
                    }
                }
                List<String> found;
                try {
                    found = fanOut ? RepoLegs.await(catalogs.get(i).future()) : repo.availableVersions(coord);
                } catch (MavenRepo.RepositoryUnreachableException dead) {
                    // Nothing answers there: the resolve stops, as on the POM leg, unless the
                    // repository is one it goes on without.
                    if (silent != null) {
                        silent.put(repo, silence(repo, dead, eligible));
                        continue;
                    }
                    if (!repo.passedOver()) throw dead;
                    passOver(repo);
                    passedOver = true;
                    continue;
                } catch (IOException transport) {
                    // One remote's 429, 5xx or reset is that remote's problem, not an answer about the
                    // coordinate: the remaining candidates are still asked. Said once per run per
                    // repository, because a warm multi-repo lock asks this hundreds of times.
                    if (silent != null) {
                        silent.put(repo, silence(repo, transport, eligible));
                        continue;
                    }
                    if (firstFailure == null) firstFailure = transport;
                    said.add(FetchFanOut.answer(repo, transport));
                    RunNotices.warnOnce(
                            "repo-unreachable:" + repo.name(),
                            () -> "jk: warning: repository " + repo.name() + " is unreachable (" + describe(transport)
                                    + "); trying the others");
                    continue;
                }
                // Offline a remote repository's versions are those the store holds of it: it was not asked.
                if (silent != null && offline && !repo.local())
                    silent.put(repo, silence(repo, new OfflineException(repo.baseUrl()), eligible));
                if (found.isEmpty()) said.add(FetchFanOut.answer(repo, null));
                fold(found, repo, snapshots, union);
                releaseFound |= union.stream().anyMatch(v -> !Versions.isSnapshot(v));
            }
        } finally {
            RepoLegs.settle(catalogs);
        }
        // A version asked for by name that no repository lists may be one this machine installed;
        // what the installs hold is read on every call and never memoised, since a jk install or a
        // removal changes it between two resolves.
        List<String> installed = installedVersions(coord, candidates, missing(wanted, union));
        // A catalog can end below a release its directory serves (Central's jfree:jfreechart lists
        // up to 1.0.1 and serves 1.0.13). Maven never reads the catalog for an exact version, so a
        // wanted version no catalog lists is probed by its POM before it is refused.
        for (String v : wanted) {
            if (union.contains(v) || installed.contains(v) || (Versions.isSnapshot(v) && !snapshots)) continue;
            if (servesUnlisted(Coordinate.of(coord.group(), coord.artifact(), v))) union.add(v);
        }
        // Every candidate failed to answer: that is the failure, not an empty catalog, and an
        // empty answer must not be memoised over it.
        if (union.isEmpty() && firstFailure != null)
            throw FetchFanOut.everyAnswer(coord.group() + ":" + coord.artifact() + "'s versions", firstFailure, said);
        // An empty answer is cached too, after a full miss — rare; avoids re-statting empty GAs
        // every expand. Expires like any other entry: an artifact that does not exist yet may exist
        // later.
        List<String> immutable = List.copyOf(union);
        if (memoable && !passedOver) {
            long now = Clock.SYSTEM.nanos();
            long swept = VERSIONS_SWEPT_AT.get();
            if (now - swept >= VERSIONS_TTL_NANOS && VERSIONS_SWEPT_AT.compareAndSet(swept, now)) {
                sweepExpired(VERSIONS_CACHE, now);
            }
            admit(VERSIONS_CACHE, VERSIONS_CACHE_MAX);
            VERSIONS_CACHE.put(key, new VersionsEntry(immutable, now + VERSIONS_TTL_NANOS));
        }
        return withInstalled(immutable, installed);
    }

    private Silence silence(MavenRepo repo, IOException why, List<MavenRepo> eligible) {
        boolean last = builtIns.contains(repo.name()) && !eligible.contains(repo);
        return new Silence(why, repo.passedOver() || repo.dispensable() || last);
    }

    /** The versions of {@code wanted} that {@code listed} leaves out, in order. */
    private static List<String> missing(Set<String> wanted, Collection<String> listed) {
        List<String> out = new ArrayList<>();
        for (String v : wanted) {
            if (!listed.contains(v)) out.add(v);
        }
        return out;
    }

    /**
     * The versions of {@code missing} that one of this machine's installs among {@code candidates}
     * holds, in the order the installs are asked. Only a version named is ever taken from an
     * install; an install that cannot be read answers nothing.
     */
    private List<String> installedVersions(Coordinate coord, List<MavenRepo> candidates, List<String> missing)
            throws InterruptedException {
        if (missing.isEmpty() || localInstalls == 0) return List.of();
        LinkedHashSet<String> out = new LinkedHashSet<>();
        for (MavenRepo repo : candidates) {
            if (!isLocalInstall(repo)) continue;
            List<String> held;
            try {
                held = repo.availableVersions(coord);
            } catch (IOException unreadable) {
                continue;
            }
            for (String v : missing) {
                if (held.contains(v) && repo.serves(v) && holdsPom(repo, coord, v)) out.add(v);
            }
        }
        return List.copyOf(out);
    }

    /**
     * True when the install's own directory holds {@code version}'s POM now. Offline, a {@code
     * file:} repository also lists what its store copy holds, and an install's copy outlives the
     * install: a version removed from the machine must not be offered from it.
     */
    private static boolean holdsPom(MavenRepo install, Coordinate coord, String version) {
        try {
            URI pom = install.fetchBase()
                    .resolve(MavenLayout.pomPath(Coordinate.of(coord.group(), coord.artifact(), version)));
            return Files.isRegularFile(Path.of(pom));
        } catch (IllegalArgumentException notAPath) {
            return false;
        }
    }

    /** {@code listed} followed by the {@code installed} versions it does not hold. */
    private static List<String> withInstalled(List<String> listed, List<String> installed) {
        if (installed.isEmpty()) return listed;
        LinkedHashSet<String> out = new LinkedHashSet<>(listed);
        out.addAll(installed);
        return List.copyOf(out);
    }

    /** Whether some repository here serves {@code coord}'s POM although no catalog listed its version. */
    private boolean servesUnlisted(Coordinate coord) throws InterruptedException {
        try {
            return tryFetchPom(coord).isPresent();
        } catch (IOException e) {
            return false; // unreachable or refusing: the catalogs' answer stands
        }
    }

    /**
     * True when every repository here is one whose answers the process memos may keep, judged by the
     * URL its requests open: a loopback mirror of a remote repository answers for whoever holds the
     * port. See {@link RepoMisses#memoizes}.
     */
    private boolean memoizesEveryRepo() {
        for (MavenRepo repo : repos) {
            if (isLocalInstall(repo)) continue; // asked past the memo, never through it
            if (!RepoMisses.memoizes(repo.fetchBase())) return false;
        }
        return true;
    }

    /** Add {@code found} to {@code union} under {@code repo}'s policy: releases always, snapshots only when asked. */
    private static void fold(List<String> found, MavenRepo repo, boolean snapshots, Set<String> union) {
        for (String v : found) {
            boolean snapshot = Versions.isSnapshot(v);
            if (snapshot ? snapshots && repo.servesSnapshots() : repo.servesReleases()) union.add(v);
        }
    }

    /**
     * The repositories {@code coord}'s group is asked of, in order: the eligible ones (exclusive
     * bindings applied) and then the last-resort specialists. For a diagnostic that names them.
     */
    public List<MavenRepo> repositoriesFor(Coordinate coord) {
        List<MavenRepo> eligible = eligibleRepos(coord);
        List<MavenRepo> out = new ArrayList<>(eligible);
        out.addAll(lastResortRepos(coord, eligible));
        return List.copyOf(out);
    }

    /**
     * Repos that may discover/fetch {@code coord}:
     *
     * <ul>
     * <li>When the group is exclusively claimed — only the claiming repos (dependency-confusion
     * defense).
     * <li>When the group is routed — only the routing repos; the rest are last resort.
     * <li>Otherwise — general (unbound) repos only. Bound specialists (e.g. JumpKick
     * first-party) are skipped so warm multi-repo re-locks do not HTTP-404 every Maven Central
     * GAV against them.
     * </ul>
     */
    List<MavenRepo> eligibleRepos(Coordinate coord) {
        List<MavenRepo> out = new ArrayList<>();
        List<Integer> claimants = claimants(coord);
        if (claimants.isEmpty()) claimants = GroupClaims.claimants(routedGroups, coord.group());
        if (!claimants.isEmpty()) {
            for (int i : claimants) {
                if (i < repos.size()) out.add(repos.get(i));
            }
            return out;
        }
        for (int i = 0; i < repos.size(); i++) {
            if (unbound(i)) out.add(repos.get(i));
        }
        // Safety: if every repo is bound and none claimed this group, fall back to
        // all of them (otherwise unbound coords would be unresolvable).
        if (out.isEmpty()) {
            out.addAll(repos);
        }
        return out;
    }

    /** {@code true} when repository {@code i} carries no binding of either kind. */
    private boolean unbound(int i) {
        return exclusiveGroups.get(i).isEmpty() && routedGroups.get(i).isEmpty();
    }

    /**
     * Repos asked after every eligible repo missed. For an <em>exclusively claimed</em> group
     * this is empty: the claimants' miss stays a miss (dependency-confusion defense). For a
     * <em>routed</em> group it is every other repository, the unbound ones first: the routing
     * repos serve part of the namespace and the rest lives elsewhere. For an <em>unclaimed</em>
     * group it is the bound specialists that did not claim it: Google Maven hosts plenty of groups
     * outside the built-in routing list ({@code com.google.gms}, {@code com.google.ar}, {@code
     * org.chromium.net}, ...) — skipping specialists on the fast path is a perf choice and must
     * not make those coordinates unresolvable.
     */
    private List<MavenRepo> lastResortRepos(Coordinate coord, List<MavenRepo> alreadyAsked) {
        if (claimed(coord)) {
            return List.of();
        }
        List<MavenRepo> out = new ArrayList<>();
        for (int i = 0; i < repos.size(); i++) {
            MavenRepo r = repos.get(i);
            if (unbound(i) && !alreadyAsked.contains(r)) out.add(r);
        }
        for (int i = 0; i < repos.size(); i++) {
            MavenRepo r = repos.get(i);
            if (!unbound(i) && !alreadyAsked.contains(r)) out.add(r);
        }
        return out;
    }

    /**
     * Per-repo local-then-remote, in repo order — each eligible repo's warm mirror is
     * probed before its remote leg, but a LATER repo's warm mirror can never shadow an EARLIER
     * repo — order is the precedence contract. (The no-HTTP-404 property still holds:
     * bound specialists are already skipped by {@link #eligibleRepos}, and the first
     * eligible repo's warm mirror short-circuits without network.)
     */
    /** The resolve leg — a POM or a metadata file: which versions exist and what they need. */
    private Optional<RepoFetched> tryFetch(Coordinate coord, LocalProbe localProbe, Fetcher fetcher)
            throws IOException, InterruptedException {
        return tryFetch(coord, localProbe, fetcher, NO_ABORT, null, true);
    }

    /**
     * @param holder the repository whose answer settles {@code coord} — the one that served its POM —
     *     or null when none is known, in which case every candidate's answer counts
     * @param resolve true on the resolve leg, where a repository nothing answers at stops the work;
     *     false on the artifact leg, where the POM holder settles a miss
     */
    private Optional<RepoFetched> tryFetch(
            Coordinate coord,
            LocalProbe localProbe,
            Fetcher fetcher,
            BooleanSupplier abort,
            @Nullable MavenRepo holder,
            boolean resolve)
            throws IOException, InterruptedException {
        List<MavenRepo> eligible = eligibleRepos(coord);
        List<MavenRepo> lastResort = lastResortRepos(coord, eligible);
        if (localInstalls > 0 && Versions.isSnapshot(coord.version())) {
            // A snapshot this machine installed is the one its resolve means: asked ahead of every
            // repository.
            List<MavenRepo> first = new ArrayList<>();
            for (MavenRepo repo : eligible) if (isLocalInstall(repo)) first.add(repo);
            for (MavenRepo repo : lastResort) if (isLocalInstall(repo)) first.add(repo);
            for (MavenRepo repo : eligible) {
                if (!isLocalInstall(repo)) first.add(repo);
            }
            eligible = first;
            lastResort = lastResort.stream().filter(r -> !isLocalInstall(r)).toList();
        }
        FetchFanOut fanOut = new FetchFanOut(coord, holder);
        Optional<RepoFetched> found =
                tryFetchFrom(serving(eligible, coord), coord, localProbe, fetcher, abort, fanOut, resolve);
        if (found.isPresent()) return found;
        // Full miss on the fast path: consult non-claiming specialists before giving up.
        found = tryFetchFrom(serving(lastResort, coord), coord, localProbe, fetcher, abort, fanOut, resolve);
        if (found.isPresent()) return found;
        try {
            fanOut.settle();
        } catch (IOException failed) {
            // The POM of an install settles a failed remote's miss only where it says there is no jar.
            if (resolve || holder == null || !isLocalInstall(holder) || !publishesNone(coord, fanOut)) throw failed;
            return Optional.empty();
        }
        if (!resolve) {
            IOException unanswered = fanOut.unanswered();
            if (unanswered != null && !publishesNone(coord, fanOut)) throw unanswered;
        }
        return Optional.empty();
    }

    /**
     * Whether {@code coord}, a file some repository could not be asked for, is known not to be
     * published: the repository that serves its POM answered so, or the POM itself says there is no
     * jar (a BOM's or an aggregator's {@code pom} packaging, an {@code aar}, a relocation).
     */
    private boolean publishesNone(Coordinate coord, FetchFanOut fanOut) throws IOException, InterruptedException {
        RepoFetched pom = tryFetchPom(coord).orElse(null);
        if (pom == null) return false;
        if (fanOut.answeredBy(pom.repo())) return true;
        boolean jar =
                (coord.type() == null || coord.type().isEmpty() || coord.type().equals("jar"))
                        && (coord.classifier() == null || coord.classifier().isEmpty());
        if (!jar) return false;
        try {
            Pom said = PomParser.parse(Files.readAllBytes(pom.fetched().cachePath()));
            return said.relocation() != null
                    || said.packaging().equalsIgnoreCase("pom")
                    || said.packaging().equalsIgnoreCase("aar");
        } catch (PomParseException unreadable) {
            return false;
        }
    }

    /** {@code repos} whose policy covers {@code coord}'s version: a snapshot is never asked of a releases-only repo. */
    private static List<MavenRepo> serving(List<MavenRepo> repos, Coordinate coord) {
        List<MavenRepo> out = new ArrayList<>(repos.size());
        for (MavenRepo repo : repos) {
            if (repo.serves(coord.version())) out.add(repo);
        }
        return out;
    }

    /**
     * The first candidate, in repository order, that has {@code coord}: a local mirror copy or a
     * network answer, asked of every candidate ahead of the first local copy.
     *
     * <p>On the resolve leg (POMs, metadata) those candidates are asked at once and the answers
     * read in order, so a coordinate a later repository holds costs the slowest earlier miss, never
     * the sum of them; the bodies are small.
     *
     * <p>Artifact bytes are asked one repository at a time, the one that served the coordinate's
     * POM first. A losing leg is cancelled only once an earlier one has answered, and a download is
     * never cut off mid-body, so asking at once streamed the whole artifact from every repository
     * that has it: a subtree whose POM declares a mirror of Central (Spark's does) downloaded each
     * jar twice. The POM's holder is the repository whose answer settles the artifact — a GAV's
     * POM and its files are published together — so the first request is nearly always the only
     * one, and the repositories ahead of it already missed the POM.
     */
    private Optional<RepoFetched> tryFetchFrom(
            List<MavenRepo> candidates,
            Coordinate coord,
            LocalProbe localProbe,
            Fetcher fetcher,
            BooleanSupplier abort,
            FetchFanOut fanOut,
            boolean resolve)
            throws IOException, InterruptedException {
        int networkLegs = candidates.size();
        Optional<RepoFetched> local = Optional.empty();
        MavenRepo holder = fanOut.holder();
        if (!resolve && holder != null && candidates.contains(holder)) {
            // The POM's holder settles the artifact, as its network answer does below (it is asked
            // first): its copy on this machine is the answer, and the repositories ahead of it, which
            // already missed the POM, are not asked for the file. Without this a warm resolve asked
            // a snapshot repository declared ahead of Central for every jar Central's copy held.
            Optional<MavenRepo.Fetched> held = localProbe.probe(holder, coord);
            if (held.isPresent()) return Optional.of(new RepoFetched(holder, held.get()));
        }
        for (int i = 0; i < candidates.size(); i++) {
            MavenRepo repo = candidates.get(i);
            Optional<MavenRepo.Fetched> hit = localProbe.probe(repo, coord);
            if (hit.isPresent()) {
                local = Optional.of(new RepoFetched(repo, hit.get()));
                networkLegs = i;
                break;
            }
        }
        if (networkLegs == 0) return local;
        // boundary between the local-probe leg and the network leg — a lock that
        // already failed must not start another download; the probes above still completed.
        if (abort.getAsBoolean()) {
            throw new MavenRepo.FetchAbortedException(
                    "fetch aborted before network leg for " + coord + " (lock already failed)");
        }
        List<MavenRepo> asked = candidates.subList(0, networkLegs);
        List<List<MavenRepo>> waves = resolve
                ? List.of(asked)
                : holderFirst(asked, fanOut.holder()).stream().map(List::of).toList();
        for (List<MavenRepo> wave : waves) {
            Optional<RepoFetched> answered = firstAnswer(wave, coord, fetcher, fanOut, resolve);
            if (answered.isPresent()) return answered;
        }
        return local;
    }

    /**
     * {@code hit} answered by this group's own repository at the same URL. The memo outlives the
     * group that filled it, and a later job's group holds other {@link MavenRepo} objects: under
     * their own names, credentials and reachability. Handing back the old one broke holder-first
     * ordering (an identity match), and let a lock record another project's repository name.
     */
    private @Nullable RepoFetched rebound(RepoFetched hit) {
        for (MavenRepo mine : repos) {
            if (mine == hit.repo()) return hit;
            if (mine.fetchBase().equals(hit.repo().fetchBase())) return new RepoFetched(mine, hit.fetched());
        }
        return null;
    }

    /** {@code asked} with {@code holder} moved to the front when it is among them; otherwise as is. */
    static List<MavenRepo> holderFirst(List<MavenRepo> asked, @Nullable MavenRepo holder) {
        if (holder == null || !asked.contains(holder) || asked.getFirst() == holder) return asked;
        List<MavenRepo> out = new ArrayList<>(asked.size());
        out.add(holder);
        for (MavenRepo repo : asked) if (repo != holder) out.add(repo);
        return out;
    }

    /** The first of {@code wave}'s legs, run at once and read in order, that answered with the file. */
    private Optional<RepoFetched> firstAnswer(
            List<MavenRepo> wave, Coordinate coord, Fetcher fetcher, FetchFanOut fanOut, boolean resolve)
            throws IOException, InterruptedException {
        List<RepoLegs.Leg<MavenRepo.Fetched>> legs = RepoLegs.legs(wave, repo -> fetcher.fetch(repo, coord));
        try {
            for (int i = 0; i < wave.size(); i++) {
                try {
                    return Optional.of(new RepoFetched(
                            wave.get(i), RepoLegs.await(legs.get(i).future())));
                } catch (MavenRepo.ArtifactNotFoundException notFound) {
                    fanOut.missed(wave.get(i), notFound, isLocalInstall(wave.get(i))); // the next candidate in order
                } catch (MavenRepo.FetchAbortedException aborted) {
                    throw aborted;
                } catch (MavenRepo.RepositoryUnreachableException dead) {
                    // Nothing answers at this repository's address. On the resolve leg the next
                    // candidate is not asked: a lock computed without a configured repository is not
                    // the lock that was asked for, so the resolve stops here naming it — unless the
                    // repository is passable, which is then a miss like a blocked one.
                    MavenRepo repo = wave.get(i);
                    if (resolve && repo.passedOver()) {
                        passOver(repo);
                        continue;
                    }
                    if (resolve) throw dead;
                    fanOut.failed(repo, dead);
                } catch (HeldOpen.Held held) {
                    // This machine's copy cannot be replaced; no other repository changes that.
                    throw held;
                } catch (IOException transport) {
                    fanOut.failed(wave.get(i), transport);
                }
            }
        } finally {
            RepoLegs.settle(legs);
        }
        return Optional.empty();
    }

    /**
     * Said once per run: a repository the resolve goes on without — one that got no answer in time,
     * or a passable one nothing answers at or that refuses access — is asked nothing more.
     */
    private static void passOver(MavenRepo repo) {
        RunNotices.warnOnce(
                "repo-passed-over:" + repo.name(),
                () -> "jk: warning: repository " + repo.name() + " at " + SafeUri.forMessage(repo.baseUrl())
                        + " skipped for the rest of this lock (" + repo.unreachableFault() + ")");
    }

    /**
     * The repositories here the resolve went on without ({@link MavenRepo#passedOver}): asked
     * nothing more, named when a package resolves nowhere.
     */
    public List<MavenRepo> passedOver() {
        List<MavenRepo> out = new ArrayList<>();
        for (MavenRepo repo : repos) {
            if (repo.passedOver()) out.add(repo);
        }
        return List.copyOf(out);
    }

    /** Abort supplier for fetch paths with no abort semantics (POM / metadata). */
    private static final BooleanSupplier NO_ABORT = () -> false;

    private static List<List<Claim>> normalizePatterns(int n, @Nullable List<List<Claim>> raw) {
        List<List<Claim>> out = new ArrayList<>(n);
        for (int i = 0; i < n; i++) {
            if (raw != null
                    && i < raw.size()
                    && raw.get(i) != null
                    && !raw.get(i).isEmpty()) {
                out.add(List.copyOf(raw.get(i)));
            } else {
                out.add(List.of());
            }
        }
        return List.copyOf(out);
    }

    public record RepoFetched(MavenRepo repo, MavenRepo.Fetched fetched) {}

    @FunctionalInterface
    private interface Fetcher {
        MavenRepo.Fetched fetch(MavenRepo repo, Coordinate coord) throws IOException, InterruptedException;
    }

    private interface LocalProbe {
        Optional<MavenRepo.Fetched> probe(MavenRepo repo, Coordinate coord) throws IOException, InterruptedException;
    }
    /** The failure and the root cause it wraps, because "failed after 6 attempts" alone names no fault. */
    static String describe(Throwable failure) {
        Throwable root = Errors.rootCause(failure);
        String head = failure.getClass().getSimpleName() + ": " + failure.getMessage();
        return root == failure ? head : head + " — " + root.getClass().getSimpleName() + ": " + root.getMessage();
    }
}
