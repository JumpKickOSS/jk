// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
        Thread.sleep(FileStamp.RACY_MILLIS + 500);
        Workspaces ws = new Workspaces();
        read(ws, a);
        read(ws, b);
        String stampB = ws.<String>with(params(b), w -> w.manifests.stamp());
        assertThat(stampB).as("covers its own root only").contains(b.toString()).doesNotContain(a.toString());
        Set<Path> filesA =
                ws.<Set<Path>>with(params(a), w -> w.manifests.texts().keySet());
        assertThat(filesA).allSatisfy(f -> assertThat(f.startsWith(a)).isTrue());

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
        }
        assertThat(ws.evict(2, Long.MAX_VALUE)).as("none idle long enough").isZero();
        // One in flight is never dropped, whatever its age.
        int dropped = ws.with(params(roots.get(0)), w -> ws.evict(2, 0));
        assertThat(dropped).isEqualTo(3);
        assertThat(ws.roots()).containsExactlyInAnyOrder(roots.get(0), roots.get(4), roots.get(5));
        // A dropped workspace is read again on its next request.
        assertThat(read(ws, roots.get(1))).containsEntry("name", "w1");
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
}
