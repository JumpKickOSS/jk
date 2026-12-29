// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.templates;

import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import cc.jumpkick.config.JkTemplatesConfig;
import cc.jumpkick.host.GitCommand;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.Settled;
import cc.jumpkick.testing.FakePrograms;
import cc.jumpkick.util.FileLocks;
import cc.jumpkick.util.GitProxy;
import cc.jumpkick.util.GitVersion;
import cc.jumpkick.util.StoreWriteGate;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

class OfficialTemplatesFreshenTest {

    @TempDir
    Path tmp;

    /**
     * The proxy rides git's environment, where {@code git config} reads it, and never its argv,
     * which every user of the host can list: the value can carry the proxy's credential.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void the_proxy_reaches_git_through_its_environment_and_not_its_argv() throws Exception {
        Path seen = tmp.resolve("seen.txt");
        Path script = script(
                "#!/bin/sh\ngit config --get http.proxy > '" + seen + "'\necho \"argv: $*\" >> '" + seen + "'\n");

        OfficialTemplatesFreshen.runGit(
                List.of(script.toString(), "clone", "https://github.com/a/b.git"),
                "http://u:s3cr3t@proxy.corp:3128",
                Duration.ofSeconds(30));

        assertEquals(
                List.of("http://u:s3cr3t@proxy.corp:3128", "argv: clone https://github.com/a/b.git"),
                Files.readAllLines(seen));
    }

    /**
     * A catalogue whose language directories hold templates with no framework ({@code java/app.g8})
     * is catalogue-shaped, so a freshen fetches it in place instead of wiping and re-cloning it.
     */
    @Test
    void templates_with_no_framework_are_a_catalogue() throws IOException {
        Files.createDirectories(tmp.resolve("flat/java/app.g8"));
        assertTrue(OfficialTemplatesFreshen.looksLikeTemplateMonorepo(tmp.resolve("flat")));
        Files.createDirectories(tmp.resolve("framed/templates/kotlin/spring-boot/webapp.g8"));
        assertTrue(OfficialTemplatesFreshen.looksLikeTemplateMonorepo(tmp.resolve("framed")));
        Files.createDirectories(tmp.resolve("bare/java/notes"));
        assertTrue(!OfficialTemplatesFreshen.looksLikeTemplateMonorepo(tmp.resolve("bare")));
    }

    /** A git before 2.31 reads no {@code GIT_CONFIG_*}: it is refused a proxy by version, never run. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_git_too_old_for_the_config_environment_is_refused_the_proxy_by_version() throws Exception {
        Path ran = tmp.resolve("ran");
        Path script = script("#!/bin/sh\n"
                + "if [ \"$1\" = --version ]; then echo 'git version 2.30.9'; exit 0; fi\n"
                + "touch '" + ran + "'\n");

        IOException refused = assertThrows(
                IOException.class,
                () -> OfficialTemplatesFreshen.runGit(
                        List.of(script.toString(), "clone", "https://git.corp/t.git"),
                        "http://u:s3cr3t@proxy.corp:3128",
                        Duration.ofSeconds(30)));

        String message = Objects.requireNonNull(refused.getMessage());
        assertTrue(message.contains("git 2.30"), message);
        assertTrue(message.contains("git.corp"), message);
        assertTrue(!message.contains("s3cr3t"), message);
        assertTrue(!Files.exists(ran), "the old git never ran");
    }

    /** A subprocess that never exits must be killed within the timeout, not awaited to EOF. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void runGitKillsHungSubprocessWithinTimeout() throws Exception {
        // Holds stdout open and sleeps forever.
        Path script = script("#!/bin/sh\nsleep 600\n");
        long start = System.nanoTime();
        IOException e = assertThrows(
                IOException.class,
                () -> OfficialTemplatesFreshen.runGit(List.of(script.toString()), Duration.ofMillis(200)));
        long elapsedMs = (System.nanoTime() - start) / 1_000_000;
        // Prefix plus containment, not equality — same contract as the exit-code message: what
        // went wrong, then which invocation.
        String message = String.valueOf(e.getMessage());
        assertTrue(
                message.startsWith("git timed out after 200ms"),
                () -> "expected the timeout and its budget up front, got: " + message);
        assertTrue(
                message.contains(script.toString()), () -> "expected the stalled command to be named, got: " + message);
        // LIVENESS, not performance: the script sleeps 600s and runGit was given a 200ms timeout, so
        // anything under 30s proves the timeout fired rather than the read blocking to EOF.
        assertTrue(
                elapsedMs < 30_000,
                "LIVENESS: the git timeout did not fire — the call took " + elapsedMs
                        + "ms against a helper that sleeps 600s");
    }

    /** Large output must not deadlock the pipe (discarded at the OS level). */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void runGitDiscardsLargeOutputWithoutDeadlock() throws Exception {
        // 8 MB of output overflows any pipe buffer if unread.
        Path script = script("#!/bin/sh\ndd if=/dev/zero bs=1024 count=8192 2>/dev/null\nexit 0\n");
        OfficialTemplatesFreshen.runGit(List.of(script.toString()), 30);
    }

    /**
     * The two failures nothing used to cover. {@code runGit} discards the subprocess's output at
     * the OS level, so its {@code IOException} message is the only thing a caller ever sees; every
     * way out of it has to name the invocation, not just the one that happened to have a test.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void runGitNamesTheCommandWhenItCannotStart() {
        Path missing = tmp.resolve("no-such-git-binary");
        IOException e =
                assertThrows(IOException.class, () -> OfficialTemplatesFreshen.runGit(List.of(missing.toString()), 10));
        String message = String.valueOf(e.getMessage());
        assertTrue(
                message.startsWith("git not on PATH"),
                () -> "expected the not-on-PATH reason up front, got: " + message);
        assertTrue(message.contains(missing.toString()), () -> "expected the command to be named, got: " + message);
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    void runGitNamesTheCommandWhenTheWaitIsInterrupted() throws Exception {
        Path script = script("#!/bin/sh\nsleep 600\n");
        AtomicReference<IOException> caught = new AtomicReference<>();
        // A generous timeout, so the only way out is the interrupt — not the timeout branch.
        Thread waiter = new Thread(() -> {
            try {
                OfficialTemplatesFreshen.runGit(List.of(script.toString()), 600);
            } catch (IOException e) {
                caught.set(e);
            }
        });
        waiter.start();
        waiter.interrupt();
        waiter.join(30_000);
        assertTrue(!waiter.isAlive(), "runGit did not settle after the interrupt");

        IOException e =
                Objects.requireNonNull(caught.get(), "expected runGit to surface the interrupt as an IOException");
        String message = String.valueOf(e.getMessage());
        assertTrue(
                message.startsWith("git interrupted"), () -> "expected the interrupt reason up front, got: " + message);
        assertTrue(message.contains(script.toString()), () -> "expected the command to be named, got: " + message);
    }

    /**
     * The exit code, which invocation produced it, and what git said on stderr. Asserted as a prefix
     * plus containments rather than the whole string, so more context cannot break it.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void runGitSurfacesNonZeroExitTheCommandAndGitsStderr() throws Exception {
        Path script = script("#!/bin/sh\necho 'progress noise' >&2\necho 'fatal: repository not found' >&2\nexit 3\n");
        IOException e =
                assertThrows(IOException.class, () -> OfficialTemplatesFreshen.runGit(List.of(script.toString()), 10));
        String message = String.valueOf(e.getMessage());
        assertTrue(message.startsWith("git exit 3"), () -> "expected the exit code up front, got: " + message);
        assertTrue(
                message.contains(script.toString()), () -> "expected the failing command to be named, got: " + message);
        assertTrue(
                message.endsWith("fatal: repository not found"),
                () -> "expected git's stderr to end the message, got: " + message);
    }

    /** A hung transport child must die with the git it belongs to, or the stalled connection lives on. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void runGitKillsTheDescendantsOfATimedOutGit() throws Exception {
        // The script reports its child's pid and the test takes that process's handle while git is
        // still running, so the check follows the one process this test spawned rather than any
        // sleeper on the machine (another checkout may run this test at the same time).
        Path pidFile = tmp.resolve("sleeper.pid");
        Path script = script("#!/bin/sh\nsleep 600 &\necho $! > '" + pidFile + ".part'\nmv '" + pidFile + ".part' '"
                + pidFile + "'\nwait\n");
        ExecutorService pool = Executors.newSingleThreadExecutor();
        try {
            Future<?> git = pool.submit(() -> {
                OfficialTemplatesFreshen.runGit(List.of(script.toString()), Duration.ofMillis(800));
                return null;
            });
            long reported = System.nanoTime() + TimeUnit.SECONDS.toNanos(3);
            while (!Files.exists(pidFile) && System.nanoTime() < reported) {
                Thread.sleep(10);
            }
            assertTrue(Files.exists(pidFile), "the script never reported its sleeper's pid");
            // A handle carries its process's start time, so once the sleeper dies a newer process
            // that the OS hands the same pid reads as a different process, not this one alive.
            ProcessHandle sleeper = ProcessHandle.of(
                            Long.parseLong(Files.readString(pidFile).strip()))
                    .orElseThrow();

            ExecutionException timedOut = assertThrows(ExecutionException.class, () -> git.get(30, TimeUnit.SECONDS));
            assertTrue(timedOut.getCause() instanceof IOException, () -> "expected git's timeout, got: " + timedOut);

            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
            while (sleeper.isAlive() && System.nanoTime() < deadline) {
                Thread.sleep(50);
            }
            assertTrue(!sleeper.isAlive(), "the sleeper git spawned outlived the kill");
        } finally {
            pool.shutdownNow();
        }
    }

    /** The quiet paths log every failure, cut to a width a log line can carry. */
    @Test
    void aQuietFailureIsLoggedOnOneLineHoweverLongItsMessage() {
        String argv = "git exit 128: git clone --depth 1 https://example.invalid/x.git " + "/very/long/".repeat(60)
                + " — fatal: unable to access";
        String line = OfficialTemplatesFreshen.skipped(new IOException(argv));

        assertTrue(line.startsWith("jk engine: templates freshen skipped (IOException: git exit 128: git clone"), line);
        assertTrue(line.length() <= OfficialTemplatesFreshen.SKIPPED_WIDTH + 64, () -> "too wide: " + line.length());
        assertEquals(
                "jk engine: templates freshen skipped (IllegalStateException)",
                OfficialTemplatesFreshen.skipped(new IllegalStateException()));
    }

    /** One git attempt per cache key per TTL — success or failure — so a missing
     * short name on an offline host can't re-run a 60–120s git attempt on every retry. */
    @Test
    void aCatalogueUrlWithALoginIsRefusedWithoutSayingIt() {
        assertThatThrownBy(() -> OfficialTemplatesFreshen.parse("https://bob:zqxlogin@h.example/t.git#main"))
                .hasMessageContaining("h.example/t.git")
                .hasMessageContaining("~/.netrc")
                .hasMessageNotContaining("zqxlogin");
    }

    @Test
    void sourceRefEncodesUrlAndRev() {
        var plain = new JkTemplatesConfig.Source("acme", "https://github.com/acme/jk-g8");
        var pinned = new JkTemplatesConfig.Source("corp", "https://git.example/corp/jk-templates.git", "main");
        org.assertj.core.api.Assertions.assertThat(plain.gitRef()).isEqualTo("https://github.com/acme/jk-g8");
        org.assertj.core.api.Assertions.assertThat(pinned.gitRef())
                .isEqualTo("https://git.example/corp/jk-templates.git#main");
        // Distinct cache dirs per source — a rev pin never shadows the unpinned clone.
        org.assertj.core.api.Assertions.assertThat(
                        OfficialTemplatesFreshen.parse(pinned.gitRef()).cacheKey())
                .isEqualTo("git.example_corp_jk-templates_main")
                .isNotEqualTo(OfficialTemplatesFreshen.parse(plain.gitRef()).cacheKey());
    }

    @Test
    void attemptGuardAllowsFirstBlocksWithinTtlAndReopensAfter() {
        OfficialTemplatesFreshen.resetAttemptGuardForTests();
        long t0 = 1_000L;
        assertTrue(OfficialTemplatesFreshen.markAttempt("key-a", t0));
        assertTrue(
                !OfficialTemplatesFreshen.markAttempt("key-a", t0 + OfficialTemplatesFreshen.ATTEMPT_TTL_NANOS - 1),
                "second attempt within the TTL must be suppressed");
        assertTrue(OfficialTemplatesFreshen.markAttempt("key-b", t0), "keys are independent");
        assertTrue(
                OfficialTemplatesFreshen.markAttempt("key-a", t0 + OfficialTemplatesFreshen.ATTEMPT_TTL_NANOS),
                "attempt slot reopens after the TTL");
        OfficialTemplatesFreshen.resetAttemptGuardForTests();
    }

    private Path script(String body) throws IOException {
        return FakePrograms.warmed(tmp.resolve("fake-git.sh"), body);
    }

    /**
     * A catalog-shaped cache directory that is not a repository of its own is re-cloned, never
     * fetched into: {@code git -C} on such a directory acts on the repository enclosing it, and a
     * shallow fetch plus a hard reset there once wiped jk's own checkout from a test sandbox seeded
     * under the source tree. The enclosing repository keeps its head and stays unshallow.
     */
    @Test
    void a_catalog_directory_without_its_own_repository_is_recloned_not_fetched_into() throws Exception {
        Path official = tmp.resolve("official");
        Files.createDirectories(official.resolve("java/spring/hello.g8"));
        Files.writeString(official.resolve("java/spring/hello.g8/default.properties"), "name=hello\n");
        git(official, "init", "-q");
        git(official, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "seed");
        git(official, "add", ".");
        git(official, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "catalog");

        Path enclosing = tmp.resolve("checkout");
        Files.createDirectories(enclosing);
        Files.writeString(enclosing.resolve("work.txt"), "the user's work\n");
        git(enclosing, "init", "-q");
        git(enclosing, "add", ".");
        git(enclosing, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "user work");
        String headBefore = gitOut(enclosing, "rev-parse", "HEAD");

        String ref = official.toUri().toString();
        // Shallow on purpose: the cache root only has to sit inside the enclosing repository for
        // this test to mean anything, and a deep mirror of a real jk home spends MAX_PATH budget the
        // clone underneath it needs.
        Path cacheRoot = enclosing.resolve("tpl");
        Path dest = cacheRoot.resolve(OfficialTemplatesFreshen.parse(ref).cacheKey());
        Files.createDirectories(dest.resolve("java/spring/stale.g8"));
        assertTrue(OfficialTemplatesFreshen.looksLikeTemplateMonorepo(dest), "the fixture is catalog-shaped");
        assertTrue(!OfficialTemplatesFreshen.isRepositoryRoot(dest), "but not a repository of its own");

        OfficialTemplatesFreshen.refreshRef(ref, cacheRoot, s -> {}, GitProxy.NONE);

        assertEquals(headBefore, gitOut(enclosing, "rev-parse", "HEAD"), "the enclosing checkout is untouched");
        assertTrue(Files.isRegularFile(enclosing.resolve("work.txt")), "the working copy is untouched");
        assertTrue(
                !Files.exists(enclosing.resolve(".git/shallow")), "the enclosing repository was not shallow-fetched");
        assertTrue(OfficialTemplatesFreshen.isRepositoryRoot(dest), "the cache is now a clone of its own");
        assertTrue(Files.isDirectory(dest.resolve("java/spring/hello.g8")), "with the official catalog in it");
    }

    /**
     * The state the check cannot cover: {@code dest} is not a repository at the moment the fetch and
     * reset run. {@link OfficialTemplatesFreshen#isRepositoryRoot} passing and then the directory going
     * away — a sandbox teardown, a sibling test JVM, a {@code clean} — is the window the check cannot
     * close.
     *
     * <p>Calling the refresh directly is the point: through {@code refreshRef} the check would route
     * this to a clone and the invocations would never run. What has to hold is that they are pinned to a
     * named repository, so a missing one fails the command rather than choosing the enclosing one.
     *
     * <p>The enclosing repository is a full stand-in for a developer's checkout — an {@code origin} it
     * is behind, and an uncommitted edit. Without the remote the fetch fails for the wrong reason and
     * the test passes whether the invocations are pinned or not.
     */
    @Test
    void a_refresh_of_a_vanished_cache_fails_instead_of_resetting_the_enclosing_repository() throws Exception {
        Path upstream = tmp.resolve("upstream");
        Files.createDirectories(upstream);
        Files.writeString(upstream.resolve("work.txt"), "committed\n");
        git(upstream, "init", "-q", "-b", "main");
        git(upstream, "add", ".");
        git(upstream, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "first");

        Path enclosing = tmp.resolve("checkout");
        git(tmp, "clone", "-q", upstream.toUri().toString(), enclosing.toString());
        String headBefore = gitOut(enclosing, "rev-parse", "HEAD");

        // Upstream moves on, so a reset to FETCH_HEAD would be a visible move, and the developer has
        // work in the tree that such a reset would take with it.
        Files.writeString(upstream.resolve("work.txt"), "upstream moved\n");
        git(upstream, "add", ".");
        git(upstream, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "second");
        Files.writeString(enclosing.resolve("work.txt"), "edited, never committed\n");

        // Inside the enclosing repository, catalog-shaped, and not a repository of its own — what is
        // left once the clone that passed the check is deleted underneath it.
        Path dest = enclosing.resolve("tpl/github.com_jumpkickoss_jk-templates");
        Files.createDirectories(dest.resolve("java/spring/stale.g8"));
        assertTrue(!OfficialTemplatesFreshen.isRepositoryRoot(dest), "the fixture is not a repository");

        assertThrows(
                IOException.class,
                () -> OfficialTemplatesFreshen.fetchAndReset(dest, null, null),
                "a refresh of something that is not a repository must fail, not pick another one");

        assertEquals(headBefore, gitOut(enclosing, "rev-parse", "HEAD"), "the enclosing branch did not move");
        assertEquals(
                "edited, never committed\n",
                Files.readString(enclosing.resolve("work.txt")),
                "the uncommitted edit survived");
        assertTrue(
                !Files.exists(enclosing.resolve(".git/shallow")), "the enclosing repository was not shallow-fetched");
    }

    /**
     * A hygiene refresh reaches the store gate only after a wipe that holds it lets go, and by then
     * the wipe is a fact it must honour: the store the nuke reported gone stays gone. The
     * user-action refresh is the one that repopulates. The wipe leaves this JVM's gate marked
     * wiped until the test ends.
     */
    @Test
    void a_hygiene_refresh_that_reaches_the_gate_after_a_wipe_clones_nothing_and_a_user_action_does() throws Exception {
        Path official = tmp.resolve("official");
        Files.createDirectories(official.resolve("java/spring/hello.g8"));
        Files.writeString(official.resolve("java/spring/hello.g8/default.properties"), "name=hello\n");
        git(official, "init", "-q");
        git(official, "add", ".");
        git(official, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "catalog");
        String ref = official.toUri().toString();
        JkTemplatesConfig cfg = new JkTemplatesConfig(ref, List.of());
        Path store = tmp.resolve("store");
        Path clone = store.resolve(JkDirs.TEMPLATES_DIR)
                .resolve(OfficialTemplatesFreshen.parse(ref).cacheKey());
        System.setProperty("jk.env.JK_STORE_DIR", store.toString());
        ExecutorService pool = Executors.newSingleThreadExecutor();
        try {
            Future<?> hygiene;
            StoreWriteGate.Held wipe = StoreWriteGate.wipe();
            try {
                hygiene = pool.submit(() -> {
                    OfficialTemplatesFreshen.refresh(cfg, s -> {}, true, GitProxy.NONE);
                    return null;
                });
                assertThrows(
                        TimeoutException.class,
                        () -> hygiene.get(300, TimeUnit.MILLISECONDS),
                        "a refresh waits for the wipe that holds the gate");
            } finally {
                wipe.close();
            }
            hygiene.get(30, TimeUnit.SECONDS);
            assertTrue(!Files.exists(clone), "the hygiene refresh stood down after the wipe");

            OfficialTemplatesFreshen.refresh(cfg, s -> {}, false, GitProxy.NONE);
            assertTrue(Files.isDirectory(clone.resolve("java/spring/hello.g8")), "a user action repopulates");
        } finally {
            pool.shutdownNow();
        }
    }

    /**
     * The update manifest names a catalog commit: the clone moves to exactly that commit, an older
     * one included, and a revision that is not a full commit id is refused before git runs.
     */
    @Test
    void the_catalog_moves_to_the_commit_the_manifest_names() throws Exception {
        Path official = tmp.resolve("official");
        Files.createDirectories(official.resolve("java/app.g8"));
        Files.writeString(official.resolve("java/app.g8/default.properties"), "name=first\n");
        git(official, "init", "-q");
        git(official, "add", ".");
        git(official, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "first");
        String first = gitOut(official, "rev-parse", "HEAD");
        Files.writeString(official.resolve("java/app.g8/default.properties"), "name=second\n");
        git(official, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-am", "second");
        String ref = official.toUri().toString();
        Path cacheRoot = tmp.resolve("tpl");
        Path dest = cacheRoot.resolve(OfficialTemplatesFreshen.parse(ref).cacheKey());

        OfficialTemplatesFreshen.freshenAt(ref, first, cacheRoot, s -> {}, GitProxy.NONE);

        assertEquals(first, gitOut(dest, "rev-parse", "HEAD"));
        assertEquals("name=first\n", Files.readString(dest.resolve("java/app.g8/default.properties")));
        assertThrows(
                IOException.class,
                () -> OfficialTemplatesFreshen.freshenAt(ref, "main", cacheRoot, s -> {}, GitProxy.NONE));
    }

    /**
     * Every {@code jk new} freshens the catalog before it scaffolds, so two at once refresh one
     * clone together. Neither may take the clone away from the other: a fetch that loses to a
     * concurrent one must not delete the clone and clone it again while a scaffold reads it.
     */
    @Test
    void concurrent_refreshes_of_one_clone_never_take_a_template_file_away() throws Exception {
        Path official = tmp.resolve("official");
        Path main = Path.of("java/app.g8/src/main/g8/src/main/java/Main.java");
        Files.createDirectories(official.resolve(main).getParent());
        Files.writeString(official.resolve("java/app.g8/default.properties"), "name=app\n");
        Files.writeString(official.resolve(main), "class Main {}\n");
        git(official, "init", "-q");
        git(official, "add", ".");
        git(official, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "catalog");
        String ref = official.toUri().toString();
        Path cacheRoot = tmp.resolve("tpl");
        Path watched = cacheRoot
                .resolve(OfficialTemplatesFreshen.parse(ref).cacheKey())
                .resolve(main);
        OfficialTemplatesFreshen.refreshRef(ref, cacheRoot, s -> {}, GitProxy.NONE);
        assertTrue(Files.isRegularFile(watched), "the first refresh clones the catalog");

        int writers = 4;
        ExecutorService pool = Executors.newFixedThreadPool(writers);
        AtomicBoolean gone = new AtomicBoolean();
        try {
            List<Future<?>> refreshes = new ArrayList<>();
            for (int w = 0; w < writers; w++) {
                refreshes.add(pool.submit(() -> {
                    for (int i = 0; i < 8; i++) {
                        OfficialTemplatesFreshen.refreshRef(ref, cacheRoot, s -> {}, GitProxy.NONE);
                    }
                    return null;
                }));
            }
            while (refreshes.stream().anyMatch(f -> !f.isDone())) {
                if (!Files.isRegularFile(watched)) gone.set(true);
            }
            for (Future<?> f : refreshes) f.get(2, TimeUnit.MINUTES);
        } finally {
            pool.shutdownNow();
        }
        assertTrue(!gone.get(), "a reader of the clone saw the template file vanish");
        assertTrue(Files.isRegularFile(watched), "the clone survives every refresh");
    }

    /**
     * A scaffold renders from a copy of its template taken while no refresh holds the clone, so a
     * refresh in flight is waited out rather than read half done; a template outside every clone is
     * not copied.
     */
    @Test
    void a_template_is_copied_out_of_its_clone_only_between_refreshes() throws Exception {
        Path store = tmp.resolve("store");
        String key = "github.com_acme_templates";
        Path clone = store.resolve(JkDirs.TEMPLATES_DIR).resolve(key);
        Path template = clone.resolve("java/app.g8");
        Files.createDirectories(template.resolve(".git"));
        Files.writeString(template.resolve("default.properties"), "name=app\n");
        String before = System.getProperty("jk.env.JK_STORE_DIR");
        System.setProperty("jk.env.JK_STORE_DIR", store.toString());
        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            Path lock = OfficialTemplatesFreshen.lockFile(store.resolve(JkDirs.TEMPLATES_DIR), key);
            CountDownLatch held = new CountDownLatch(1);
            CountDownLatch release = new CountDownLatch(1);
            Future<?> refresh = pool.submit(() -> {
                FileLocks.withLock(lock, () -> {
                    held.countDown();
                    try {
                        release.await();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                });
                return null;
            });
            assertTrue(held.await(30, TimeUnit.SECONDS), "the refresh holds the clone");
            Future<Path> copy = pool.submit(() -> OfficialTemplatesFreshen.copyFromClone(template));
            assertThrows(
                    TimeoutException.class,
                    () -> copy.get(300, TimeUnit.MILLISECONDS),
                    "the copy waits for the refresh");
            release.countDown();
            refresh.get(30, TimeUnit.SECONDS);
            Path copied = Objects.requireNonNull(copy.get(30, TimeUnit.SECONDS));
            assertEquals("name=app\n", Files.readString(copied.resolve("default.properties")));
            assertTrue(!Files.exists(copied.resolve(".git")), "git's own directory stays behind");

            Path elsewhere = Files.createDirectories(tmp.resolve("local/app.g8"));
            assertEquals(null, OfficialTemplatesFreshen.copyFromClone(elsewhere), "a local template is read in place");
        } finally {
            pool.shutdownNow();
            if (before == null) System.clearProperty("jk.env.JK_STORE_DIR");
            else System.setProperty("jk.env.JK_STORE_DIR", before);
        }
    }

    private static void git(Path dir, String... args) throws Exception {
        gitOut(dir, args);
    }

    private static String gitOut(Path dir, String... args) throws Exception {
        List<String> cmd = GitCommand.of("-C", dir.toString());
        cmd.addAll(List.of(args));
        Processes.Captured run = Processes.capture(cmd, Duration.ofMinutes(1));
        if (!run.ok()) throw new IOException("git " + String.join(" ", args) + " failed: " + run.output());
        return run.output().strip();
    }

    /**
     * The cache key names a directory under the shared store that a refresh deletes and re-clones.
     * A source that reduces to {@code .} or {@code ..} would name the templates directory or the
     * store itself, so such a source is refused before anything resolves a path from it.
     */
    @Test
    void a_source_that_reduces_to_a_dot_directory_is_refused() {
        for (String source : List.of(".", "..", "https://..", "https://.", "git@..")) {
            assertThrows(
                    IllegalArgumentException.class,
                    () -> OfficialTemplatesFreshen.parse(source),
                    "source " + source + " must not yield a cache directory");
        }
    }

    @Test
    void a_cache_directory_is_always_a_direct_child_of_the_store(@TempDir Path store) throws Exception {
        assertEquals(
                store.resolve("github.com_acme_t"), OfficialTemplatesFreshen.destination(store, "github.com_acme_t"));
        for (String key : List.of("..", ".", "", "a/b", "../x")) {
            assertThrows(
                    IOException.class,
                    () -> OfficialTemplatesFreshen.destination(store, key),
                    "key " + key + " must not resolve to a deletable directory");
        }
    }

    @Test
    void a_refresh_of_a_dot_source_leaves_the_store_untouched(@TempDir Path store) throws Exception {
        Path sentinel = store.resolve("jdks.json");
        Files.writeString(sentinel, "{}");
        assertThrows(
                IllegalArgumentException.class,
                () -> OfficialTemplatesFreshen.refreshRef("https://..", store, line -> {}, GitProxy.NONE));
        assertTrue(Files.exists(sentinel), "nothing under the store was deleted");
    }

    @Test
    void a_real_source_key_is_its_host_and_path() {
        // The bound only fires past MAX_CACHE_KEY; a real source keys as its readable host and path.
        assertEquals(
                "github.com_jumpkickoss_jk-templates",
                OfficialTemplatesFreshen.parse("https://github.com/JumpKickOSS/jk-templates.git")
                        .cacheKey());
    }

    @Test
    void a_long_source_key_is_bounded_and_still_unique() {
        String deep = "file:///C:/Users/someone/src/oss/jk-some-worktree/shared/core/build/tmp/"
                + "junit-17705283888040414576/official/";
        String other = deep.replace("official", "another");

        String a = OfficialTemplatesFreshen.parse(deep).cacheKey();
        String b = OfficialTemplatesFreshen.parse(other).cacheKey();

        assertTrue(a.length() <= 60, "key is bounded, was " + a.length() + ": " + a);
        assertTrue(b.length() <= 60, "key is bounded, was " + b.length() + ": " + b);
        assertNotEquals(a, b, "two long sources must not collide once truncated");
        assertEquals(a, OfficialTemplatesFreshen.parse(deep).cacheKey(), "the key is deterministic");
        assertTrue(a.startsWith("file_c_users_someone"), "the readable prefix survives: " + a);
    }

    @Test
    void a_pinned_rev_still_separates_long_sources() {
        String deep =
                "file:///C:/Users/someone/src/oss/jk-some-worktree/shared/core/build/tmp/junit-1770528388/official/";
        String a = OfficialTemplatesFreshen.parse(deep + "#v1").cacheKey();
        String b = OfficialTemplatesFreshen.parse(deep + "#v2").cacheKey();
        assertNotEquals(a, b, "a pin is part of the identity even when the key is truncated");
        assertTrue(a.length() <= 60 && b.length() <= 60);
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_git_version_is_remembered_only_once_answered_and_only_while_the_file_is_unchanged(@TempDir Path dir)
            throws Exception {
        Path git = dir.resolve("git");
        Settled.aheadForTests(Duration.ofMinutes(1));
        try {
            assertEquals(
                    new GitVersion(2, 31),
                    OfficialTemplatesFreshen.gitVersion(git.toString()),
                    "a missing git is taken to read GIT_CONFIG_*");

            fakeGit(git, "git version 2.20.0");
            assertEquals(
                    new GitVersion(2, 20),
                    OfficialTemplatesFreshen.gitVersion(git.toString()),
                    "the miss was not remembered");

            Files.delete(git);
            // Another size: on ext4 a same-size rewrite inside one clock tick reuses the inode and
            // every stamp (size, mtime, ctime) in about 1 of 40 tries, and the settled clock above
            // tells the memo to trust a stamp it cannot tell from the old one.
            fakeGit(git, "git version 2.40.10");
            assertEquals(new GitVersion(2, 40), OfficialTemplatesFreshen.gitVersion(git.toString()));
        } finally {
            Settled.aheadForTests(null);
        }
    }

    /** A fake git printing {@code versionLine}, run once untimed so a first-exec scan misses the probe's bound. */
    private static void fakeGit(Path file, String versionLine) throws IOException {
        FakePrograms.warmed(file, "#!/bin/sh\nprintf '%s\\n' '" + versionLine + "'\n");
    }
}
