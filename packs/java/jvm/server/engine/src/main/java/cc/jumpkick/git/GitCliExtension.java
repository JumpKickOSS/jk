// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.git;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.forge.ForgeGitCredentials;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.GitCommand;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.util.GitProxy;
import cc.jumpkick.util.GitUrl;
import cc.jumpkick.util.GitVersion;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import org.jspecify.annotations.Nullable;

/**
 * {@link GitBackend} that shells out to a locally installed {@code git} command via {@code
 * ProcessBuilder}. Preferred over {@link JGitExtension} whenever a usable {@code git} is on {@code
 * PATH}. Reproduces JGit's resolved SHAs, commit times and nearest-tag behaviour byte-for-byte, and
 * uses the same on-disk cache layout ({@code db/<hash>} bare clone, {@code co/<hash>/<sha>}
 * checkout).
 *
 * <p>Credentials (forge tokens, HTTP Basic over https) are fed to git through the child process
 * <em>environment</em> ({@code GIT_CONFIG_*} → a URL-scoped {@code http.<url>.extraHeader}) so the
 * secret never appears in {@code argv} ({@code ps}) or on disk. The {@code http.proxy} jk chose for
 * the remote ({@link GitProxy}) travels the same way, after the credential.
 *
 * <p>git is a worker like every other fork: it runs with the {@link WorkerEnv} allow-list plus what
 * this class adds for it, never the engine's whole environment. The shell that started the daemon
 * carries every {@code JK_REPO_*_TOKEN}, cloud key and {@code GIT_DIR}/{@code GIT_CONFIG_GLOBAL}
 * override, and all of it would otherwise reach git, its transport helpers and the user's hooks.
 * What git does get is the caller's own {@code GIT_*} settings ({@link #passes}): a fetch is pinned
 * by its commit, so they change how git reaches a remote, never what a build computes.
 */
public final class GitCliExtension implements GitBackend {

    @Override
    public String id() {
        return "git-cli";
    }

    private static final Duration LOCAL_TIMEOUT = Duration.ofMinutes(2);
    private static final Duration NETWORK_TIMEOUT = Duration.ofMinutes(10);

    /** A detected, usable {@code git} executable and its version. */
    public record GitCli(String exe, int major, int minor) {
        /** The version, as {@link GitProxy#route} and the credential channel judge it. */
        GitVersion version() {
            return new GitVersion(major, minor);
        }

        /** {@code git} ≥ 2.31 supports {@code GIT_CONFIG_COUNT}/{@code GIT_CONFIG_KEY_n} config env. */
        boolean supportsConfigEnv() {
            return version().readsConfigEnv();
        }
    }

    /** A usable git by the command that names it, while the file that command ran keeps its stat. */
    private static final StampedMemo<String, FileStamp, Optional<GitCli>> DETECTED =
            StampedMemo.<String, FileStamp, Optional<GitCli>>bounded(4).keeping(Optional::isPresent);

    /**
     * A usable {@code git}: {@code JK_GIT} or {@code git} on the PATH. A found git is remembered
     * while the file it ran keeps its stat; an absent or broken one is probed again on the next
     * ask, so installing git, or fixing {@code JK_GIT}, takes effect without an engine restart.
     */
    public static Optional<GitCli> detect() {
        String override = BuildEnv.get("JK_GIT");
        String exe = (override != null && !override.isBlank()) ? override.trim() : "git";
        FileStamp stamp = FileStamp.of(locate(exe));
        if (stamp == null) return probe(exe, PROBE_TIMEOUT_MS);
        return DETECTED.get(exe, stamp, () -> probe(exe, PROBE_TIMEOUT_MS));
    }

    /**
     * The file {@code exe} runs: itself when it names a path, else the first runnable match on this
     * process's PATH, where the probe's start looks; {@code null} when there is none.
     */
    static @Nullable Path locate(String exe) {
        Path named = SearchPath.path(exe);
        if (named != null && (named.isAbsolute() || named.getNameCount() > 1)) return named;
        List<String> names = Os.isWindows() ? List.of(exe + ".exe", exe) : List.of(exe);
        for (String dir : SearchPath.entries(ProcessEnv.get("PATH"))) {
            Path d = SearchPath.path(dir);
            if (d == null) continue;
            for (String name : names) {
                Path candidate = d.resolve(name);
                if (Files.isRegularFile(candidate) && PathUtil.isRunnable(candidate)) return candidate;
            }
        }
        return null;
    }

    /** How long {@code git --version} gets before the command is judged unusable. */
    private static final long PROBE_TIMEOUT_MS = 5_000L;

    /**
     * Run {@code exe --version} and read its version, or empty when it is not a usable git — one
     * that cannot be started, exits non-zero, prints something else, or has not exited within
     * {@code timeoutMs}. Every {@link GitFetcher} waits on this probe's lock, so its stdout is
     * drained off-thread and the bound applies to the process, not to reaching end-of-stream.
     */
    static Optional<GitCli> probe(String exe, long timeoutMs) {
        Process p = null;
        try {
            // ProcessBuilder resolves git.exe on Windows via CreateProcess's implicit .exe search;
            // no PATH scanning needed. It does NOT go through cmd.exe, so git.bat/.cmd shims are not
            // found — the canonical installs ship git.exe, which is what we target.
            ProcessBuilder pb = new ProcessBuilder(exe, "--version").redirectErrorStream(true);
            replaceEnvironment(pb, Map.of("LC_ALL", "C"));
            p = JobWorkers.start(pb);
            p.getOutputStream().close();
            ByteArrayOutputStream buf = new ByteArrayOutputStream();
            Thread reader = drain(p, buf);
            if (!p.waitFor(timeoutMs, TimeUnit.MILLISECONDS)) {
                JobWorkers.destroyTree(p);
                return Optional.empty();
            }
            reader.join(1_000);
            if (p.exitValue() != 0) return Optional.empty();
            return GitVersion.parse(buf.toString(StandardCharsets.UTF_8))
                    .map(v -> new GitCli(exe, v.major(), v.minor()));
        } catch (IOException e) { // command-not-found lands here
            return Optional.empty();
        } catch (InterruptedException e) {
            if (p != null) JobWorkers.destroyTree(p);
            Thread.currentThread().interrupt();
            return Optional.empty();
        }
    }

    private final Path gitRoot;
    private final ForgeGitCredentials credentials;
    private final GitCli git;
    private final Duration localTimeout;
    private final Duration networkTimeout;
    private final GitProxy proxy;

    /** Mirrors this instance has fully fetched; each is fetched at most once per instance. */
    private final Set<Path> fetched = ConcurrentHashMap.newKeySet();

    public GitCliExtension(Path gitRoot, ForgeGitCredentials credentials, GitCli git, GitProxy proxy) {
        this(gitRoot, credentials, git, proxy, LOCAL_TIMEOUT, NETWORK_TIMEOUT);
    }

    /** With explicit timeouts for local and network commands; tests shorten them. */
    GitCliExtension(
            Path gitRoot,
            ForgeGitCredentials credentials,
            GitCli git,
            GitProxy proxy,
            Duration localTimeout,
            Duration networkTimeout) {
        this.gitRoot = Objects.requireNonNull(gitRoot, "gitRoot");
        this.credentials = Objects.requireNonNull(credentials, "credentials");
        this.git = Objects.requireNonNull(git, "git");
        this.proxy = Objects.requireNonNull(proxy, "proxy");
        this.localTimeout = Objects.requireNonNull(localTimeout, "localTimeout");
        this.networkTimeout = Objects.requireNonNull(networkTimeout, "networkTimeout");
    }

    // --- operations ----------------------------------------------------------

    @Override
    public GitFetcher.RemoteRefs listRefs(GitSource source) throws IOException {
        String url = source.canonicalUrl();
        ProcResult r = exec(null, url, List.of("ls-remote", url), networkTimeout);
        if (r.exit != 0) throw new IOException("git ls-remote failed: " + r.output.strip());
        List<String> tags = new ArrayList<>();
        String head = null;
        for (String line : r.output.split("\n")) {
            int tab = line.indexOf('\t');
            if (tab < 0) continue;
            String sha = line.substring(0, tab).strip();
            String name = line.substring(tab + 1).strip();
            if (name.startsWith("refs/tags/")) {
                if (name.endsWith("^{}")) continue; // peeled duplicate of an annotated tag
                tags.add(name.substring("refs/tags/".length()));
            } else if ("HEAD".equals(name) && !sha.isEmpty()) {
                head = sha;
            }
        }
        tags.sort(String::compareTo); // ls-remote order differs from JGit's; normalize
        return new GitFetcher.RemoteRefs(List.copyOf(tags), head);
    }

    @Override
    public GitFetcher.Fetched fetch(GitSource source, boolean noCache) throws IOException {
        Path bareDir = ensureBareClone(source);
        String sha = resolveRefSha(source, bareDir);
        return new GitFetcher.Fetched(sha, ensureCheckout(source, bareDir, sha, noCache));
    }

    @Override
    public void verifyLocked(GitSource source, String expected) throws IOException {
        String actual = resolveRefSha(source, ensureBareClone(source));
        if (!actual.equalsIgnoreCase(expected)) {
            throw new GitFetcher.TagRewriteException(source, expected, actual);
        }
    }

    @Override
    public GitFetcher.RefInfo resolveRef(GitSource source) throws IOException {
        Path bareDir = ensureBareClone(source);
        String sha = resolveRefSha(source, bareDir);
        ProcResult t =
                exec(bareDir, null, List.of("show", "-s", "--format=%ct", "--end-of-options", sha), localTimeout);
        if (t.exit != 0) throw new IOException("git show failed for " + sha + ": " + t.output.strip());
        long epoch;
        try {
            epoch = Long.parseLong(t.output.strip());
        } catch (NumberFormatException e) {
            throw new IOException("unexpected commit-time output: " + t.output.strip(), e);
        }
        return new GitFetcher.RefInfo(sha, Instant.ofEpochSecond(epoch), describeNearestTag(bareDir, sha));
    }

    @Override
    public Optional<GitFetcher.Worktree> describeWorktree(Path dir) throws IOException {
        if (!Files.isDirectory(dir)) return Optional.empty();
        // Two commands, not five: a build with [java.build-info] asks this on every run. The branch
        // header of one status names HEAD's commit and branch beside the dirty entries, and one
        // show prints the commit time and, on git 2.32+, the nearest tag. The checkout is the
        // user's: without --no-optional-locks the status takes index.lock to refresh the index,
        // which a git command of theirs then trips over, and a status killed mid-refresh leaves.
        ProcResult status = exec(
                dir,
                null,
                List.of("--no-optional-locks", "status", "--porcelain=v2", "--branch", "--untracked-files=normal"),
                localTimeout);
        if (status.exit != 0) {
            if (status.output.contains("not a git repository")) return Optional.empty();
            throw new IOException("git status failed: " + status.output.strip());
        }
        String sha = "";
        String branch = "";
        boolean dirty = false;
        for (String line : status.output.split("\n")) {
            if (line.startsWith("# branch.oid "))
                sha = line.substring("# branch.oid ".length()).strip();
            else if (line.startsWith("# branch.head "))
                branch = line.substring("# branch.head ".length()).strip();
            else if (!line.isBlank() && !line.startsWith("# ")) dirty = true;
        }
        if (sha.isEmpty() || sha.equals("(initial)")) return Optional.empty(); // an unborn HEAD
        // Detached, the header says "(detached)"; the build names the commit instead.
        if (branch.isEmpty() || branch.equals("(detached)")) branch = sha;
        boolean describeFormat = git.major() > 2 || (git.major() == 2 && git.minor() >= 32);
        String format = describeFormat ? "%ct%n%(describe:tags=true,abbrev=0)" : "%ct";
        ProcResult show =
                exec(dir, null, List.of("show", "-s", "--format=" + format, "--end-of-options", sha), localTimeout);
        if (show.exit != 0) throw new IOException("git show failed for " + sha + ": " + show.output.strip());
        String[] lines = show.output.strip().split("\n", 2);
        long epoch;
        try {
            epoch = Long.parseLong(lines[0].strip());
        } catch (NumberFormatException e) {
            throw new IOException("unexpected commit-time output: " + show.output.strip(), e);
        }
        Optional<String> tag;
        if (!describeFormat) tag = describeNearestTag(dir, sha);
        else if (lines.length < 2 || lines[1].isBlank()) tag = Optional.empty();
        else tag = Optional.of(lines[1].strip());
        return Optional.of(new GitFetcher.Worktree(sha, branch, Instant.ofEpochSecond(epoch), dirty, tag));
    }

    // --- cache primitives ----------------------------------------------------

    private Path ensureBareClone(GitSource source) throws IOException {
        String url = source.canonicalUrl();
        Path bareDir = gitRoot.resolve("db").resolve(GitUrl.canonicalHash(url));
        return GitCacheDirs.locked(bareDir, () -> {
            if (GitCacheDirs.complete(bareDir)) {
                if (fetched.contains(bareDir) || hasLocalRev(source, bareDir)) return bareDir;
                ProcResult r = exec(
                        bareDir,
                        url,
                        List.of(
                                "fetch",
                                "--prune",
                                "--prune-tags",
                                "origin",
                                "+refs/heads/*:refs/heads/*",
                                "+refs/tags/*:refs/tags/*"),
                        networkTimeout);
                if (r.exit != 0) throw new IOException("git fetch failed: " + r.output.strip());
                fetched.add(bareDir);
                return bareDir;
            }
            GitCacheDirs.publish(bareDir, false, staging -> {
                List<String> args = new ArrayList<>(List.of("clone", "--bare"));
                // Explicit tag entries request a shallow clone (depth 1) to save bandwidth; all other
                // ref types use a full clone. `shallow` is set iff the ref is a Tag (GitSource), so pin
                // the clone to that tag with --branch: a bare `--depth 1` only fetches the
                // default-branch tip, which would omit a tag that points elsewhere (JGit's clone
                // auto-follows the tag instead).
                if (source.shallow()) {
                    args.add("--depth");
                    args.add("1");
                    if (source.ref() instanceof GitRefSpec.Tag t) {
                        args.add("--branch");
                        args.add(t.name());
                    }
                }
                args.add("--");
                args.add(url);
                args.add(staging.toString());
                ProcResult r = exec(null, url, args, networkTimeout);
                if (r.exit != 0) throw new IOException("git clone failed: " + r.output.strip());
            });
            if (!source.shallow()) fetched.add(bareDir);
            return bareDir;
        });
    }

    /** Whether {@code source} pins a commit the mirror already holds, so no fetch can change it. */
    private boolean hasLocalRev(GitSource source, Path bareDir) throws IOException {
        if (!(source.ref() instanceof GitRefSpec.Rev r)) return false;
        return exec(
                                bareDir,
                                null,
                                List.of("rev-parse", "--verify", "--quiet", "--end-of-options", r.sha() + "^{commit}"),
                                localTimeout)
                        .exit
                == 0;
    }

    private String resolveRefSha(GitSource source, Path bareDir) throws IOException {
        GitRefSpec ref = source.ref();
        String rev;
        String display;
        switch (ref) {
            case GitRefSpec.Rev r -> {
                rev = r.sha();
                display = r.sha();
            }
            case GitRefSpec.Tag t -> {
                // ^{commit} peels annotated AND lightweight tags to the commit, matching JGit's
                // getPeeledObjectId-else-getObjectId.
                rev = "refs/tags/" + t.name() + "^{commit}";
                display = "refs/tags/" + t.name();
            }
            case GitRefSpec.Branch b -> {
                rev = "refs/heads/" + b.name();
                display = "refs/heads/" + b.name();
            }
        }
        ProcResult res = exec(bareDir, null, List.of("rev-parse", "--verify", "--end-of-options", rev), localTimeout);
        if (res.exit != 0) {
            String detail = res.output.strip();
            throw new IOException("ref " + display + " not found" + (detail.isEmpty() ? "" : ": " + detail));
        }
        return res.output.strip();
    }

    private Path ensureCheckout(GitSource source, Path bareDir, String sha, boolean noCache) throws IOException {
        Path dir = gitRoot.resolve("co")
                .resolve(GitUrl.canonicalHash(source.canonicalUrl()))
                .resolve(sha);
        return GitCacheDirs.locked(
                dir,
                () -> GitCacheDirs.publish(dir, noCache, staging -> {
                    // Local clone from the bare mirror; pass the bare dir as a plain filesystem path (not a
                    // file:// URI) so it works on Windows.
                    ProcResult clone = exec(
                            null,
                            null,
                            List.of("clone", "--no-checkout", "--", bareDir.toString(), staging.toString()),
                            localTimeout);
                    if (clone.exit != 0) throw new IOException("checkout clone failed: " + clone.output.strip());
                    // NB: no `--end-of-options` here. Unlike rev-parse/show/describe, `git checkout --detach`
                    // rejects it — git parses the token as a pathspec and fails with "--detach does not take
                    // a path argument '--end-of-options'" (seen on git 2.43). `sha` is an already-resolved
                    // full 40-hex commit id (resolveRefSha → rev-parse --verify), so it can't be mistaken for
                    // an option or a path; the plain form is safe and works across git versions.
                    ProcResult co = exec(staging, null, List.of("checkout", "--detach", sha), localTimeout);
                    if (co.exit != 0) throw new IOException("checkout failed: " + co.output.strip());
                }));
    }

    private Optional<String> describeNearestTag(Path bareDir, String sha) throws IOException {
        ProcResult d = exec(bareDir, null, List.of("describe", "--tags", "--end-of-options", sha), localTimeout);
        if (d.exit != 0) return Optional.empty(); // "fatal: No names found"
        String out = d.output.strip();
        if (out.isEmpty()) return Optional.empty();
        Matcher m = JGitExtension.DESCRIBE_SUFFIX.matcher(out);
        return Optional.of(m.matches() ? m.group(1) : out);
    }

    // --- process plumbing ----------------------------------------------------

    private record ProcResult(int exit, String output) {}

    /** {@code timeout} in whole seconds, as {@code 120s}, or in milliseconds when it has a fraction. */
    private static String spoken(Duration timeout) {
        long ms = timeout.toMillis();
        return ms % 1_000 == 0 ? ms / 1_000 + "s" : ms + "ms";
    }

    /**
     * Run {@code git <args>} with the worker allow-list environment plus git's own switches (no
     * prompts, no pager, C locale). {@code remoteUrl} names the remote a network command talks to:
     * git reaches it through the {@code http.proxy} jk chose for it, and when it is a https URL
     * with resolvable forge credentials, an {@code Authorization: Basic} header scoped to that URL
     * is injected through the environment (never argv). A command that outlives {@code timeout} dies with its whole
     * process tree: {@code git-remote-https} and {@code ssh} are children that would otherwise
     * keep the transfer, and the stdout pipe, going.
     */
    private ProcResult exec(@Nullable Path cwd, @Nullable String remoteUrl, List<String> args, Duration timeout)
            throws IOException {
        List<String> lead = new ArrayList<>();
        Map<String, String> credEnv = new HashMap<>();
        if (remoteUrl != null) prepareCredentials(remoteUrl, lead, credEnv);

        List<String> cmd = GitCommand.of(git.exe(), lead);
        cmd.addAll(args);

        ProcessBuilder pb = new ProcessBuilder(cmd).redirectErrorStream(true);
        if (cwd != null) pb.directory(cwd.toFile());
        Map<String, String> extras = new LinkedHashMap<>();
        extras.put("GIT_TERMINAL_PROMPT", "0");
        extras.put("GIT_PAGER", "cat");
        extras.put("LC_ALL", "C");
        extras.putAll(credEnv);
        if (remoteUrl != null) {
            Optional<String> route = proxy.httpProxy(remoteUrl);
            if (route.isPresent()) routeThrough(route.get(), remoteUrl, extras);
        }
        replaceEnvironment(pb, extras);

        Process p;
        try {
            p = JobWorkers.start(pb);
        } catch (IOException e) {
            throw new IOException("failed to launch git: " + e.getMessage(), e);
        }
        try {
            p.getOutputStream().close();
        } catch (IOException ignored) {
        }
        ByteArrayOutputStream buf = new ByteArrayOutputStream();
        Thread reader = drain(p, buf);

        boolean done;
        try {
            done = p.waitFor(timeout.toMillis(), TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            JobWorkers.destroyTree(p);
            Thread.currentThread().interrupt();
            throw new IOException("git interrupted", e);
        }
        if (!done) {
            JobWorkers.destroyTree(p);
            throw new IOException("git timed out after " + spoken(timeout) + ": git " + String.join(" ", args));
        }
        try {
            reader.join(1000);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        return new ProcResult(p.exitValue(), buf.toString(StandardCharsets.UTF_8));
    }

    /**
     * Hand git the route {@code value} among {@code extras} by {@link GitProxy#route}, the rule the
     * template catalog's git follows too; a refusal adds the way out a git dependency has besides
     * upgrading.
     */
    private void routeThrough(String value, String remoteUrl, Map<String, String> extras) throws IOException {
        try {
            GitProxy.route(extras, value, git.version(), remoteUrl);
        } catch (IOException tooOld) {
            throw new IOException(
                    tooOld.getMessage() + " Or set " + GitFetcher.BACKEND_ENV + "=jgit to use JumpKick's built-in git.",
                    tooOld);
        }
    }

    /**
     * The child's whole environment: the worker allow-list, the caller's {@code GIT_*} settings that
     * {@link #passes}, {@code SSH_AUTH_SOCK} so an ssh remote can still reach the user's agent (a
     * socket path, not a secret), then {@code extras} on top.
     * The inherited map is cleared first — never the engine's own plus additions.
     */
    private static void replaceEnvironment(ProcessBuilder pb, Map<String, String> extras) {
        Map<String, String> layered = new LinkedHashMap<>();
        BuildEnv.callerEnv().forEach((name, value) -> {
            if (passes(name)) layered.put(name, value);
        });
        String agent = BuildEnv.get("SSH_AUTH_SOCK");
        if (agent != null && !agent.isBlank()) layered.put("SSH_AUTH_SOCK", agent);
        layered.putAll(extras);
        ChildEnv.replace(pb, WorkerEnv.strict().with(layered).environment());
    }

    /**
     * Whether the caller's {@code name} reaches git: its {@code GIT_*} transport, auth and tracing
     * settings, but not the variables that say which repository to work on (a git hook running
     * {@code jk} has {@code GIT_DIR} and {@code GIT_INDEX_FILE} pointing at the user's checkout, not
     * jk's cache), nor the {@code GIT_CONFIG_COUNT} channel this class injects credentials and the proxy through.
     */
    static boolean passes(String name) {
        if (!name.startsWith("GIT_") || GIT_LOCATION.contains(name)) return false;
        return !name.equals("GIT_CONFIG_COUNT")
                && !name.equals("GIT_CONFIG_PARAMETERS")
                && !name.startsWith("GIT_CONFIG_KEY_")
                && !name.startsWith("GIT_CONFIG_VALUE_");
    }

    private static final Set<String> GIT_LOCATION = Set.of(
            "GIT_DIR",
            "GIT_WORK_TREE",
            "GIT_INDEX_FILE",
            "GIT_INDEX_VERSION",
            "GIT_OBJECT_DIRECTORY",
            "GIT_ALTERNATE_OBJECT_DIRECTORIES",
            "GIT_COMMON_DIR",
            "GIT_NAMESPACE",
            "GIT_CEILING_DIRECTORIES",
            "GIT_DISCOVERY_ACROSS_FILESYSTEM",
            "GIT_PREFIX",
            "GIT_QUARANTINE_PATH");

    /** Copy the child's merged stdout/stderr into {@code buf} on a daemon thread until EOF. */
    private static Thread drain(Process p, ByteArrayOutputStream buf) {
        // Byte pump for the git child's output; reads no session.
        Thread reader = new Thread(() -> {
            try {
                p.getInputStream().transferTo(buf);
            } catch (IOException ignored) {
                // the pipe closed under a kill; whatever arrived is the output
            }
        });
        reader.setDaemon(true);
        reader.start();
        return reader;
    }

    /** Populate leading {@code -c} args and/or credential env for an authenticated https remote. */
    private void prepareCredentials(String url, List<String> lead, Map<String, String> env) {
        if (!url.startsWith("https://")) return;
        String[] c = credentials.resolveCredentials(url);
        if (c == null || c[0] == null || c[0].isBlank()) return;
        String user = c[0];
        String pass = c[1] != null ? c[1] : "";
        if (git.supportsConfigEnv()) {
            String basic = Base64.getEncoder().encodeToString((user + ":" + pass).getBytes(StandardCharsets.UTF_8));
            // URL-scoped so the Authorization header can't leak on a cross-host redirect.
            env.put("GIT_CONFIG_COUNT", "1");
            env.put("GIT_CONFIG_KEY_0", "http." + url + ".extraHeader");
            env.put("GIT_CONFIG_VALUE_0", "Authorization: Basic " + basic);
        } else {
            // git < 2.31: inline credential helper that reads the secret from the environment
            // (Git-for-Windows runs helpers via its bundled sh). Secret stays out of argv.
            env.put("JK_GIT_CRED_USER", user);
            env.put("JK_GIT_CRED_PASS", pass);
            lead.add("-c");
            lead.add("credential.helper=");
            lead.add("-c");
            lead.add("credential.helper=!f() { test \"$1\" = get && "
                    + "echo username=$JK_GIT_CRED_USER && echo password=$JK_GIT_CRED_PASS; }; f");
        }
    }
}
