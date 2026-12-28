// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestScope;
import cc.jumpkick.testing.FakeClock;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * One host serves every workspace whose plan needs it: two workspaces whose only member is {@code
 * "."}, with different manifests, read alternately and at once, each get their own answers, and an
 * edit in one moves nothing of the other.
 */
class WorkspacesTest {

    @Test
    void twoWorkspacesOfMemberDotEachGetTheirOwnAnswers(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"), "alpha", 21);
        Path b = workspace(tmp.resolve("b"), "beta", 25);
        Workspaces ws = new Workspaces();
        for (int round = 0; round < 3; round++) {
            assertThat(read(ws, a)).containsEntry("name", "alpha");
            assertThat(read(ws, b)).containsEntry("name", "beta");
        }
        assertThat(release(ws, a)).isEqualTo(21);
        assertThat(release(ws, b)).isEqualTo(25);

        ExecutorService pool = Executors.newFixedThreadPool(8);
        try {
            List<Future<Map<String, Object>>> answers = new ArrayList<>();
            for (int i = 0; i < 40; i++) {
                Path root = i % 2 == 0 ? a : b;
                answers.add(pool.submit((Callable<Map<String, Object>>) () -> read(ws, root)));
            }
            for (int i = 0; i < answers.size(); i++) {
                assertThat(answers.get(i).get()).containsEntry("name", i % 2 == 0 ? "alpha" : "beta");
            }
        } finally {
            pool.shutdownNow();
        }
        assertThat(ws.roots()).containsExactly(a, b);
    }

    @Test
    void anEditInOneWorkspaceMovesNothingOfTheOther(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"), "alpha", 21);
        Path b = workspace(tmp.resolve("b"), "beta", 25);
        // Settled, so the stamps vouch for the files (a manifest written just now stamps nothing).
        Workspaces ws = new Workspaces(ManifestsTest.settled());
        read(ws, a);
        read(ws, b);
        String stampB = ws.<String>with(params(b), w -> w.manifests.stamp());
        assertThat(stampB).as("covers its own root only").contains(b.toString()).doesNotContain(a.toString());
        String stampA = ws.<String>with(params(a), w -> w.manifests.stamp());
        assertThat(stampA).contains(a.toString()).doesNotContain(b.toString());

        Files.writeString(a.resolve("jk.toml"), manifest("alpha2", 21));
        assertThat(read(ws, a)).containsEntry("name", "alpha2");
        String stampB2 = ws.<String>with(params(b), w -> w.manifests.stamp());
        assertThat(stampB2).isEqualTo(stampB);
        assertThat(read(ws, b)).containsEntry("name", "beta");
    }

    @Test
    void theSettleDropsAllButTheMostRecentlyUsedIdleWorkspaces(@TempDir Path tmp) throws Exception {
        Workspaces ws = new Workspaces();
        List<Path> roots = new ArrayList<>();
        for (int i = 0; i < 6; i++) {
            Path r = workspace(tmp.resolve("w" + i), "w" + i, 25);
            roots.add(r);
            read(ws, r);
            CompileClasspaths.record(r, ".:java:compile", CompileClasspaths.begin(), List.of(r.resolve("jk.toml")));
        }
        assertThat(ws.evict(2, Long.MAX_VALUE)).as("none idle long enough").isZero();
        // One in flight is never dropped, whatever its age.
        int dropped = ws.with(params(roots.get(0)), w -> ws.evict(2, 0));
        assertThat(dropped).isEqualTo(3);
        assertThat(ws.roots()).containsExactlyInAnyOrder(roots.get(0), roots.get(4), roots.get(5));
        assertThat(CompileClasspaths.under(roots.get(1)))
                .as("its other state goes with it")
                .isEmpty();
        assertThat(CompileClasspaths.under(roots.get(5))).hasSize(1);
        // A dropped workspace is read again on its next request.
        assertThat(read(ws, roots.get(1))).containsEntry("name", "w1");
    }

    /**
     * {@code util} leaves the workspace (removed, or renamed to {@code tools}) and the app takes the
     * published artifact of its name: the host once kept it as a sibling for its life, so that
     * dependency was dropped from the app's graph without a word.
     */
    @Test
    void aMemberThatLeftIsNoSiblingOfALaterPlan(@TempDir Path root) throws Exception {
        Workspaces ws = new Workspaces();
        Path jar = Files.writeString(root.resolve("lib.jar"), "x");
        List<String> before = List.of("app", "util", "other");
        for (String id : before) member(ws, root, before, id, id.equals("app") ? "util.workspace = true\n" : "");
        CompileClasspaths.record(root.resolve("util"), "util:java:compile", CompileClasspaths.begin(), List.of(jar));
        assertThat(held(ws, root, before)).containsExactly("app", "other", "util");
        assertThat(held(ws, root, List.of("app")))
                .as("a plan of one member of three")
                .hasSize(3);

        List<String> after = List.of("app", "tools", "other");
        member(ws, root, after, "app", "util = { group = \"g\", version = \"1.0\" }\n");
        member(ws, root, after, "tools", "");
        // Only the members a plan is about were read again: the listing they brought is the workspace.
        assertThat(held(ws, root, List.of("app"))).containsExactly("app", "other", "tools");
        assertThat(CompileClasspaths.under(root)).isEmpty();
        Map<String, Object> p = J.obj("root", root.toString());
        assertThat(ws.<Map<String, String>>with(p, w -> w.resolutions.siblingModules(w.members.get("app"))))
                .isEmpty();
    }

    /** The members a request about {@code asked} finds held. */
    private static List<String> held(Workspaces ws, Path root, List<String> asked) throws Exception {
        List<Object> members = new ArrayList<>();
        for (String id : asked) members.add(J.obj("member", id));
        Map<String, Object> p = J.obj("root", root.toString(), "members", members);
        return ws.with(p, w -> {
            w.forgetAbsent(p);
            return List.copyOf(w.members.all().keySet());
        });
    }

    private static void member(Workspaces ws, Path root, List<String> listed, String id, String deps) throws Exception {
        List<Object> workspace = new ArrayList<>();
        for (String m : listed) workspace.add(J.obj("member", m, "name", m, "packs", List.of("java")));
        Path dir = Files.createDirectories(root.resolve(id));
        Files.writeString(dir.resolve("jk.toml"), manifest(id, 25) + "[java.dependencies]\n" + deps);
        Map<String, Object> p = J.obj(
                "root", root.toString(), "member", id, "dir", dir.toString(), "version", "1.0", "workspace", workspace);
        assertThat(J.maps(ws.<Map<String, Object>>with(p, w -> w.members.read(p)), "diagnostics"))
                .isEmpty();
    }

    @Test
    void aRequestAboutAWorkspaceThatNamesNoneIsRefused() {
        assertThatThrownBy(() -> new Workspaces().with(J.obj("member", "."), w -> 1))
                .isInstanceOf(Rpc.Failure.class)
                .hasMessageContaining("names no workspace root");
    }

    private static Map<String, Object> read(Workspaces ws, Path root) throws Exception {
        Map<String, Object> p = params(root);
        return ws.with(p, w -> {
            w.manifests.learn(p);
            return w.manifests.reading(() -> w.members.read(p));
        });
    }

    private static int release(Workspaces ws, Path root) throws Exception {
        return ws.with(params(root), w -> w.members.get(".").release());
    }

    private static Map<String, Object> params(Path root) {
        return J.obj("root", root.toString(), "member", ".", "dir", root.toString(), "version", "1.0");
    }

    private static Path workspace(Path dir, String name, int release) throws Exception {
        Files.createDirectories(dir);
        Files.writeString(dir.resolve("jk.toml"), manifest(name, release));
        return dir.toAbsolutePath().normalize();
    }

    private static String manifest(String name, int release) {
        return "name = \"" + name + "\"\n[java]\nversion = " + release + "\ngroup = \"g\"\n";
    }

    /** A host that only plans never compiles, so no settle follows: its requests bound what it holds. */
    @Test
    void aHostThatOnlyPlansHoldsABoundedNumberOfWorkspaces(@TempDir Path tmp) throws Exception {
        FakeClock clock = new FakeClock();
        Workspaces ws = new Workspaces(clock);
        List<Path> roots = new ArrayList<>();
        for (int i = 0; i < 9; i++) {
            Path r = workspace(tmp.resolve("w" + i), "w" + i, 25);
            roots.add(r);
            read(ws, r);
            clock.advance(Duration.ofNanos(Workspaces.DROP_IDLE_NANOS + 1));
        }
        assertThat(ws.roots()).hasSizeLessThanOrEqualTo(Workspaces.keep() + 1).contains(roots.get(8));
        assertThat(read(ws, roots.get(0))).containsEntry("name", "w0");
    }

    /**
     * A build that pauses between its members' reads and its plan while other workspaces are served
     * finds what it told the host: jkd holds its workspace. Dropped there, the plan met a sibling
     * no request had named as an unknown package.
     */
    @Test
    void aHeldWorkspaceIsNeverDropped(@TempDir Path tmp) throws Exception {
        FakeClock clock = new FakeClock();
        Workspaces ws = new Workspaces(clock);
        Path root = Files.createDirectories(tmp.resolve("held"));
        Map<String, Object> about = J.obj("root", root.toString());
        List<String> ids = List.of("web", "app");
        ws.hold(about, true);
        ws.hold(about, true); // a job and the plan of another, at once
        for (String id : ids) member(ws, root, ids, id, id.equals("app") ? "web.workspace = true\n" : "");
        for (int i = 0; i < 6; i++) {
            clock.advance(Duration.ofNanos(Workspaces.DROP_IDLE_NANOS + 1));
            read(ws, workspace(tmp.resolve("other" + i), "other" + i, 25));
        }
        ws.evict(1, 0);
        assertThat(held(ws, root, List.of("app"))).containsExactly("app", "web");

        ws.hold(about, false);
        ws.evict(0, 0);
        assertThat(ws.roots()).as("one hold is left").containsExactly(root);
        ws.hold(about, false);
        ws.evict(0, 0);
        assertThat(ws.roots()).isEmpty();
    }

    /** What a request derived and listed ends with it, though a thread of it still holds the request. */
    @Test
    void aRequestsDerivedFactsGoWithIt() throws Exception {
        Request held = new Manifests().reading(() -> {
            RequestScope.current().get("fact", k -> "derived");
            assertThat(RequestScope.current().size()).isEqualTo(1);
            return requireNonNull(Request.current());
        });
        int left = held.call(() -> RequestScope.current().size());
        assertThat(left).isZero();
    }
}
