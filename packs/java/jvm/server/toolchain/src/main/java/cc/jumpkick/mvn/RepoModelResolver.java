// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.host.Errors;
import cc.jumpkick.http.HttpStatusException;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.PomParseException;
import cc.jumpkick.repo.PomParser;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import java.util.stream.Collectors;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.Parent;
import org.apache.maven.model.Repository;
import org.apache.maven.model.building.FileModelSource;
import org.apache.maven.model.building.ModelSource;
import org.apache.maven.model.resolution.ModelResolver;
import org.apache.maven.model.resolution.UnresolvableModelException;
import org.jspecify.annotations.Nullable;

/**
 * Maven's parent / BOM lookup routed through jk's repository client: the caller's {@link
 * RepoGroup} (global repositories over the public baseline, the {@code ~/.m2} probe and the store
 * included), with every {@code <repository>} the POM under import declares consulted first. A
 * fetched POM passes through jk's hardened XML parser before Maven reads it. Every copy shares one
 * count of completed reads, one phase sentence and one first-read hook, which the import's stall
 * watch samples and opens with.
 */
// ModelResolver's own signatures name the ModelSource type Maven 3.9 deprecates.
@SuppressWarnings("deprecation")
final class RepoModelResolver implements ModelResolver {

    /** A read the stall watch interrupted: the import stops here instead of writing a manifest with holes. */
    static final class ReadInterrupted extends RuntimeException {
        ReadInterrupted(String message) {
            super(message);
        }
    }

    /** A repository that did not say whether it has a parent or a BOM: the POM's meaning is not known. */
    static final class Unanswered extends RuntimeException {
        Unanswered(String message, IOException cause) {
            super(message, cause);
        }
    }

    private final LockRepositories lock;
    /** The group of each set of declared repositories, so what is learnt of one that is down is kept. */
    private final Map<List<RepositorySpec>, RepoGroup> groups;

    private RepoGroup repos;
    private List<RepositorySpec> declared;
    private final AtomicLong reads;
    private final AtomicReference<String> phase;
    private final AtomicReference<@Nullable Runnable> firstRead;

    RepoModelResolver(LockRepositories lock) {
        this(
                lock,
                new ConcurrentHashMap<>(),
                List.of(),
                new AtomicLong(),
                new AtomicReference<>("reading the POM"),
                new AtomicReference<>());
    }

    private RepoModelResolver(
            LockRepositories lock,
            Map<List<RepositorySpec>, RepoGroup> groups,
            List<RepositorySpec> declared,
            AtomicLong reads,
            AtomicReference<String> phase,
            AtomicReference<@Nullable Runnable> firstRead) {
        this.lock = lock;
        this.groups = groups;
        this.declared = declared;
        this.repos = with(declared);
        this.reads = reads;
        this.phase = phase;
        this.firstRead = firstRead;
    }

    /**
     * Run {@code hook} on the thread of the next read, right before it goes to a repository, and
     * never again: the import's stall window opens there, so the model building that precedes the
     * first read, however long it takes on a loaded machine, is not counted as a read standing still.
     * {@code null} withdraws a hook no read has run.
     */
    void onFirstRead(@Nullable Runnable hook) {
        firstRead.set(hook);
    }

    /** Parent, BOM and POM reads completed so far, across every copy. */
    long readsCompleted() {
        return reads.get();
    }

    /** What is being read right now, as {@code reading the parent org.demo:parent:1.0}, across every copy. */
    String phase() {
        return phase.get();
    }

    /** What this resolver reads: the lock's repositories with those the POMs read so far declare. */
    RepoGroup repos() {
        return repos;
    }

    /** What the lock of a project declaring {@code repositories} reads. */
    RepoGroup with(List<RepositorySpec> repositories) {
        List<RepositorySpec> key = List.copyOf(repositories);
        return groups.computeIfAbsent(key, lock::with);
    }

    @Override
    public ModelSource resolveModel(String groupId, String artifactId, String version)
            throws UnresolvableModelException {
        return resolveModel("the POM", groupId, artifactId, version);
    }

    private ModelSource resolveModel(String what, String groupId, String artifactId, String version)
            throws UnresolvableModelException {
        Coordinate coord = Coordinate.of(groupId, artifactId, version);
        phase.set("reading " + what + " " + coord.toGav());
        Runnable opening = firstRead.getAndSet(null);
        if (opening != null) opening.run();
        try {
            Optional<RepoGroup.RepoFetched> hit = repos.tryFetchPom(coord);
            if (hit.isEmpty()) {
                throw new UnresolvableModelException(
                        "no repository has " + coord.toGav() + " (asked " + repoNames() + ")",
                        groupId,
                        artifactId,
                        version);
            }
            Path pom = hit.get().fetched().cachePath();
            PomParser.parseXml(Files.readAllBytes(pom));
            return new FileModelSource(pom.toFile());
        } catch (IOException e) {
            if (!answered(e)) {
                throw new Unanswered(
                        phase.get() + ": " + e.getMessage() + ". Nothing is imported without it; import again", e);
            }
            throw new UnresolvableModelException(
                    coord.toGav() + ": " + e.getMessage(), groupId, artifactId, version, e);
        } catch (PomParseException | IllegalArgumentException e) {
            // IllegalArgumentException: a coordinate still carrying a ${placeholder} is not a path.
            throw new UnresolvableModelException(
                    coord.toGav() + ": " + e.getMessage(), groupId, artifactId, version, e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new ReadInterrupted("interrupted " + phase.get());
        } finally {
            reads.incrementAndGet();
        }
    }

    /**
     * Whether {@code e} is as much of an answer as there will be: access refused, or a run that is
     * offline. A server that is failing, limiting its callers or not there may say another thing
     * later.
     */
    private static boolean answered(IOException e) {
        for (Throwable at : Errors.chain(e)) {
            if (at instanceof HttpStatusException status) return status.refusesAccess();
            if (at instanceof OfflineException || at instanceof MavenRepo.ArtifactNotFoundException) return true;
        }
        return false;
    }

    @Override
    public ModelSource resolveModel(Parent parent) throws UnresolvableModelException {
        return resolveModel("the parent", parent.getGroupId(), parent.getArtifactId(), parent.getVersion());
    }

    @Override
    public ModelSource resolveModel(Dependency dependency) throws UnresolvableModelException {
        return resolveModel("the BOM", dependency.getGroupId(), dependency.getArtifactId(), dependency.getVersion());
    }

    @Override
    public void addRepository(Repository repository) {
        addRepository(repository, false);
    }

    /**
     * A {@code <repository>} of the POM under import or of a parent; Central is already in the
     * group. Maven hands the URL over uninterpolated, so a published parent's snapshot repository
     * spelled {@code ${vertx.snapshotRepository}} arrives as written: Maven itself keeps such a
     * repository and fails only on a fetch from it, so here it is left out and the lookup goes on
     * through the repositories that do parse.
     */
    @Override
    public void addRepository(Repository repository, boolean replace) {
        String url = repository.getUrl();
        if (url == null || url.isBlank() || isCentral(url) || CiFriendlyVersions.hasPlaceholder(url)) return;
        String id = repository.getId() == null || repository.getId().isBlank() ? url : repository.getId();
        if (declared.stream().anyMatch(r -> r.name().equals(id))) return;
        try {
            RepositorySpec spec = spec(repository, id);
            if (repos.repos().stream().anyMatch(r -> r.baseUrl().equals(spec.url()))) return;
            List<RepositorySpec> more = new ArrayList<>(declared);
            more.add(spec);
            repos = with(more);
            declared = more;
        } catch (URISyntaxException | IllegalArgumentException e) {
            // Not a URL a request can go to: the lookup goes on through the others.
        }
    }

    /**
     * {@code repository} as {@code [java.repositories]} declares it under {@code name}: with its
     * policy, blocked when it is plain http as Maven blocks it, else one the lock can do without.
     */
    static RepositorySpec spec(Repository repository, String name) throws URISyntaxException {
        URI url = RepositorySpec.normalizedUrl(new URI(repository.getUrl().trim()));
        boolean releases =
                repository.getReleases() == null || repository.getReleases().isEnabled();
        boolean snapshots =
                repository.getSnapshots() == null || repository.getSnapshots().isEnabled();
        RepositorySpec spec = new RepositorySpec(name, url).withPolicy(releases, snapshots);
        boolean plain = "http".equalsIgnoreCase(url.getScheme()) && !RepositorySpec.loopback(url.getHost());
        return plain ? spec.withBlocked() : spec.withOptional();
    }

    @Override
    public ModelResolver newCopy() {
        return new RepoModelResolver(lock, groups, declared, reads, phase, firstRead);
    }

    private String repoNames() {
        return repos.repos().stream().map(MavenRepo::name).collect(Collectors.joining(", "));
    }

    static boolean isCentral(String url) {
        return url.startsWith(RepositorySpec.MAVEN_CENTRAL.url().toString())
                || url.startsWith("https://repo.maven.apache.org/")
                || url.startsWith("https://repo1.maven.org/");
    }
}
