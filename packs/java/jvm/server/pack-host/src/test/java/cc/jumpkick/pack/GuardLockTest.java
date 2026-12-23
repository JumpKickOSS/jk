// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** The lock a guard's rules read, by way of its spec ({@link GuardLock}). */
class GuardLockTest {

    private static final Lockfile.Artifact SHARED = test("org.jspecify:jspecify", "1.0.0");
    private static final Lockfile.Artifact NEW = test("org.junit.jupiter:junit-jupiter", "6.1.3");
    private static final Lockfile.Artifact OLD = test("org.junit.jupiter:junit-jupiter", "6.0.3");
    private static final GuardPins.Pin PIN =
            new GuardPins.Pin(".", "cc.jumpkick.guards:library", "0.75.0", "ab".repeat(32), "pack:java");

    private static Lockfile.Artifact test(String ga, String version) {
        return LockRows.jar(ga, version, "0".repeat(64), Scope.TEST);
    }

    /** What the worker reads of the spec it was sent as JSON. */
    @SuppressWarnings("unchecked")
    private static Lockfile sent(Map<String, Object> data) {
        return GuardLock.read((Map<String, Object>) MiniJson.parse(MiniJson.write(data)));
    }

    @Test
    void oneMembersRowsAreThePlainRows() {
        Lockfile only = LockRows.lock(NEW).withKotlin("2.4.21");
        assertThat(sent(GuardLock.data(Map.of(".", only), ".", List.of()))).isEqualTo(only);
    }

    @Test
    void membersOnTwoVersionsAreTwoClasspathsNotOne() {
        Map<String, Lockfile> byMember =
                Map.of("client", LockRows.lock(SHARED, NEW), "server", LockRows.lock(SHARED, OLD));
        Lockfile lock = sent(GuardLock.data(byMember, "client", List.of()));
        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::version, Lockfile.Artifact::members)
                .containsExactlyInAnyOrder(
                        tuple("1.0.0", List.of()), // every member's: a plain row
                        tuple("6.1.3", List.of("client")),
                        tuple("6.0.3", List.of("server")));
        assertThat(lock.forMember("server").artifacts())
                .extracting(Lockfile.Artifact::version)
                .containsExactlyInAnyOrder("1.0.0", "6.0.3");
    }

    @Test
    void aRulePackPinIsAPluginRowAndTheOwnersCompilersAreTheWorkspaces() {
        Map<String, Lockfile> byMember = Map.of(
                "a", LockRows.lock().withKotlin("2.4.10"), "b", LockRows.lock().withKotlin("2.4.21"));
        Lockfile lock = sent(GuardLock.data(byMember, "b", List.of(PIN)));
        assertThat(lock.kotlin()).isEqualTo("2.4.21");
        assertThat(lock.plugins()).containsExactly(PIN.plugin());
        // A root no member of which resolved (explain) still holds its packs.
        assertThat(sent(GuardLock.data(Map.of(), null, List.of(PIN))).plugins()).containsExactly(PIN.plugin());
    }

    @Test
    void aRulePackRowWithNoDigestIsRefused() {
        Map<String, Object> row = new LinkedHashMap<>(PIN.row());
        row.remove("sha256");
        assertThatThrownBy(() -> sent(Map.of("owner", ".", "rows", Map.of("guards", List.of(row)))))
                .hasMessageContaining("names no sha256");
    }

    /** One order for one lock, by name and version, not by which member holds a row (a generated block). */
    @Test
    void theRowsOfMembersComeInOneOrder() {
        Lockfile.Artifact first = test("a:first", "1");
        Lockfile.Artifact last = test("z:last", "1");
        Map<String, Lockfile> byMember =
                Map.of("client", LockRows.lock(last, NEW), "server", LockRows.lock(first, OLD));
        assertThat(sent(GuardLock.data(byMember, "client", List.of())).artifacts())
                .extracting(Lockfile.Artifact::name, Lockfile.Artifact::version)
                .containsExactly(
                        tuple(first.name(), "1"),
                        tuple(OLD.name(), "6.0.3"),
                        tuple(NEW.name(), "6.1.3"),
                        tuple(last.name(), "1"));
    }

    /** The guard's action and its kept verdicts are keyed on this data: what a rule could read moves it. */
    @Test
    void theDataSaysTheSameForTheSameLockAndAnotherForEachFactThatMoves() {
        Map<String, Lockfile> locks = new LinkedHashMap<>();
        locks.put("a", LockRows.lock(SHARED, NEW));
        locks.put("b", LockRows.lock(SHARED));
        String was = MiniJson.write(GuardLock.data(locks, "a", List.of(PIN)));

        Map<String, Lockfile> reordered = new LinkedHashMap<>();
        reordered.put("b", LockRows.lock(SHARED));
        reordered.put("a", LockRows.lock(NEW, SHARED));
        assertThat(MiniJson.write(GuardLock.data(reordered, "a", List.of(PIN)))).isEqualTo(was);

        GuardPins.Pin otherBytes = new GuardPins.Pin(".", PIN.pack(), PIN.version(), "cd".repeat(32), PIN.source());
        GuardPins.Pin otherVersion = new GuardPins.Pin(".", PIN.pack(), "0.76.0", PIN.sha256(), PIN.source());
        assertThat(List.of(
                        GuardLock.data(locks, "a", List.of(otherBytes)),
                        GuardLock.data(locks, "a", List.of(otherVersion)),
                        GuardLock.data(locks, "a", List.of()),
                        GuardLock.data(locks, "b", List.of(PIN)),
                        GuardLock.data(
                                Map.of("a", LockRows.lock(SHARED, OLD), "b", LockRows.lock(SHARED)), "a", List.of(PIN)),
                        GuardLock.data(Map.of("a", LockRows.lock(SHARED, NEW)), "a", List.of(PIN))))
                .extracting(MiniJson::write)
                .doesNotContain(was)
                .doesNotHaveDuplicates();
    }
}
