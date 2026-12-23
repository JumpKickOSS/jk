// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.model.Coordinate;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What the network legs of one coordinate's fan-out across a {@link RepoGroup} said, over the
 * eligible pass and the last-resort pass: the first transport failure, and whether the repository
 * that holds the coordinate's POM answered. A failure is the fan-out's answer unless the holder
 * answered not-found — a GAV's POM and its files are published together, so a jar the holder says
 * is not there is not there; the failure is then that remote's problem, said once per run, and the
 * coordinate has no artifact.
 *
 * <p>When the failure is the answer and more than one repository was asked, it names each of them
 * and what each said ({@link #everyAnswer}): a 429 from one and a 503 from the next is one fault of
 * two repositories, and a message naming the last alone sends the reader to the wrong one.
 */
final class FetchFanOut {

    private final Coordinate coord;
    private final @Nullable MavenRepo holder;
    private @Nullable IOException firstFailure;
    private @Nullable MavenRepo failed;
    private boolean holderAnswered;
    /** The repositories that answered not-found themselves. */
    private final Set<MavenRepo> answered = new HashSet<>();
    /** The first leg that could not ask its repository: offline, with no copy on this machine. */
    private MavenRepo.@Nullable NotAskedException notAsked;
    /** What each repository asked said, in the order they were read: {@code <name>: <answer>}. */
    private final List<String> said = new ArrayList<>();

    /** @param holder the repository that served {@code coord}'s POM, or null when none is known */
    FetchFanOut(Coordinate coord, @Nullable MavenRepo holder) {
        this.coord = coord;
        this.holder = holder;
    }

    /** The repository that served the coordinate's POM, or null when none is known. */
    @Nullable
    MavenRepo holder() {
        return holder;
    }

    /**
     * {@code repo}'s leg missed: its own not-found answer, or offline no answer at all. An {@code
     * install} of this machine ({@link RepoGroup#isLocalInstall}) says only what is here: Maven
     * leaves the POM of a version it mediated away without its jar, so its miss settles nothing.
     */
    void missed(MavenRepo repo, MavenRepo.ArtifactNotFoundException miss, boolean install) {
        if (miss instanceof MavenRepo.NotAskedException unasked) {
            if (notAsked == null) notAsked = unasked;
            return;
        }
        said.add(answer(repo, null));
        if (install) return;
        answered.add(repo);
        if (repo == holder) holderAnswered = true;
    }

    /** Whether {@code repo} itself answered that it has no such file. */
    boolean answeredBy(MavenRepo repo) {
        return answered.contains(repo);
    }

    /**
     * Why the miss is no answer, or null when it is one: a repository could not be asked, and the
     * one that holds the coordinate's POM did not say itself that the file is not there. It is never
     * an {@link MavenRepo.ArtifactNotFoundException}: a caller that catches one reads an absent file.
     */
    @Nullable
    IOException unanswered() {
        if (notAsked == null || holderAnswered) return null;
        return new IOException(
                coord + " is needed and this run is offline: run once with the network to fetch it ("
                        + notAsked.getMessage() + ")",
                notAsked);
    }

    /** {@code repo}'s leg failed in transport: a reset, a 5xx, a timeout. */
    void failed(MavenRepo repo, IOException transport) {
        said.add(answer(repo, transport));
        if (firstFailure == null) {
            firstFailure = transport;
            failed = repo;
        }
    }

    /**
     * Called once every candidate has missed: throws the failure when nobody who counts answered,
     * otherwise warns once per run per repository and lets the miss stand.
     */
    void settle() throws IOException {
        if (firstFailure == null) return;
        if (!holderAnswered || holder == null || failed == null)
            throw everyAnswer(coord.toString(), firstFailure, said);
        MavenRepo unreachable = failed;
        IOException cause = firstFailure;
        MavenRepo answered = holder;
        RunNotices.warnOnce(
                "repo-unreachable:" + unreachable.name(),
                () -> "jk: warning: repository " + unreachable.name() + " is unreachable (" + RepoGroup.describe(cause)
                        + "); fetched " + coord + " from " + answered.name());
    }

    /** One repository's answer as {@link #everyAnswer} lists it: its failure, or null for not found. */
    static String answer(MavenRepo repo, @Nullable IOException failure) {
        if (failure == null) return repo.name() + ": not found";
        String m = failure.getMessage();
        return repo.name() + ": "
                + (m == null || m.isBlank() ? failure.getClass().getSimpleName() : m);
    }

    /**
     * {@code first} — the first repository's failure, when every repository asked for {@code what}
     * failed or missed it — as the failure to throw: itself when it is the only answer, else a
     * failure naming every repository asked and what each said, caused by {@code first}.
     */
    static IOException everyAnswer(String what, IOException first, List<String> said) {
        if (said.size() < 2) return first;
        return new IOException("no repository served " + what + ": " + String.join("; ", said), first);
    }
}
