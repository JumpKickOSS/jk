// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.TomlFile;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.host.GitCommand;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.lock.ProjectIds;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.SecureRandom;
import java.time.Duration;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Durable project identity for history, metrics, and dashboard routes.
 *
 * <p>Resolution order (first hit wins):
 *
 * <ol>
 *   <li>Explicit root-level {@code id} in {@code jk.toml} (rare override)
 *   <li>{@code project-id} in root {@code jk-lock.toml} (normal auto-id)
 *   <li>Git remote + path relative to worktree root
 *   <li>Absolute path (last resort)
 * </ol>
 *
 * <p>Coord ({@code group:name}) is display metadata and is deliberately absent from the hash
 * material — renaming a project must not split its identity.
 *
 * <p>{@link #path()} is the checkout this resolution ran in, not the identity: every worktree of a
 * repository shares the id its committed lock carries.
 */
public record ProjectIdentity(
        String id,
        String coord,
        Path path,
        Source source,
        @Nullable String gitRemote,
        @Nullable String gitRelPath) {

    public enum Source {
        EXPLICIT,
        LOCK,
        GIT,
        PATH
    }

    private static final SecureRandom RANDOM = new SecureRandom();

    public ProjectIdentity {
        if (id == null || id.isBlank()) throw new IllegalArgumentException("id");
        if (coord == null || coord.isBlank()) coord = "unknown:unknown";
        path = canonical(path == null ? WorkingDirectory.current() : path);
        if (source == null) source = Source.PATH;
        id = ProjectIds.normalize(id);
    }

    /**
     * The one spelling of a checkout: its real path while the directory exists, so a symlinked
     * spelling and the directory it points at are one checkout in the set, in the records and in
     * the links; the absolute normalized path once it is gone.
     */
    public static Path canonical(Path dir) {
        Path abs = WorkingDirectory.resolve(dir);
        if (!Files.isDirectory(abs)) return abs;
        try {
            return abs.toRealPath();
        } catch (IOException | RuntimeException unreadable) {
            return abs;
        }
    }

    /** Resolve identity for a project or workspace root directory. */
    public static ProjectIdentity resolve(@Nullable Path projectDir) {
        Path abs = projectDir == null ? WorkingDirectory.current() : WorkingDirectory.resolve(projectDir);
        String coord = coordOf(abs);
        // The checkout's one spelling: a symlinked path and the directory it points at hash to one id.
        Path real = canonical(abs);

        Optional<String> explicit = explicitId(abs);
        if (explicit.isPresent()) {
            return new ProjectIdentity(explicit.get(), coord, abs, Source.EXPLICIT, null, null);
        }

        Optional<String> lockId = lockId(abs);
        if (lockId.isPresent()) {
            return new ProjectIdentity(lockId.get(), coord, abs, Source.LOCK, null, null);
        }

        Optional<GitInfo> git = gitInfo(real);

        // Coord (group:name) is display metadata, NOT identity material: hashing it in
        // would split a lockless project's identity on rename. The remote+relPath (GIT)
        // or the absolute path (PATH) alone are the identity.
        if (git.isPresent()) {
            GitInfo g = git.get();
            String material = "git\0" + g.remote() + "\0" + g.relPath();
            return new ProjectIdentity(hashId(material), coord, abs, Source.GIT, g.remote(), g.relPath());
        }

        String material = "path\0" + real;
        return new ProjectIdentity(hashId(material), coord, abs, Source.PATH, null, null);
    }

    /** Mint a new random 128-bit hex id (32 chars). */
    public static String mintId() {
        byte[] bytes = new byte[16];
        RANDOM.nextBytes(bytes);
        return Hashing.hex(bytes);
    }

    private static final String GROUP = JavaTable.key("group");

    /**
     * Display {@code group:name}, also of a manifest the model refuses. Missing group
     * inherits from the workspace root when this dir is a listed member.
     */
    public static String coordOf(Path projectDir) {
        Path dir = projectDir.toAbsolutePath().normalize();
        Path toml = ManifestPaths.manifestIn(dir);
        var local = TomlFile.read(toml);
        String g = blankToEmpty(local.get(GROUP));
        String n = blankToEmpty(local.get("name"));
        if (g.isEmpty()) {
            Optional<Path> root = WorkspaceScan.findRoot(dir);
            if (root.isPresent()) {
                String inherited =
                        TomlFile.read(ManifestPaths.manifestIn(root.get())).get(GROUP);
                g = blankToEmpty(inherited);
            }
        }
        if (g.isEmpty() && n.isEmpty()) return "unknown:unknown";
        return g + ":" + n;
    }

    private static String blankToEmpty(@Nullable String s) {
        return s == null || s.isBlank() ? "" : s.strip();
    }

    /**
     * Root-level {@code id} — an unadvertised escape hatch, deliberately not on {@code
     * Project}.
     */
    private static Optional<String> explicitId(Path projectDir) {
        String id = TomlFile.read(ManifestPaths.manifestIn(projectDir)).get("id");
        if (id == null || id.isBlank()) return Optional.empty();
        return Optional.of(ProjectIds.normalize(id));
    }

    /** {@code raw} as a normalized id; empty when blank or not an id at all. */
    private static Optional<String> validId(@Nullable String raw) {
        if (raw == null || raw.isBlank()) return Optional.empty();
        try {
            return Optional.of(ProjectIds.normalize(raw));
        } catch (RuntimeException notAnId) {
            return Optional.empty();
        }
    }

    /**
     * The id the root lock records. Scanned from the lock's head, as {@link #coordOf} scans the
     * manifest: the writer puts {@code project-id} among the top-level scalars before the first
     * {@code [[artifact]]}, so routing a project's history reads a few lines, not a megabyte of
     * rows — and a lock this jk cannot read as a whole, one a newer writer's schema moved on,
     * still names its project.
     */
    private static Optional<String> lockId(Path projectDir) {
        return recordedId(LockPaths.lockFile(projectDir)).flatMap(ProjectIdentity::validId);
    }

    /** The {@code project-id} scalar {@code lockFile} carries, verbatim; empty when absent or blank. */
    public static Optional<String> recordedId(Path lockFile) {
        if (!Files.isRegularFile(lockFile)) return Optional.empty();
        String id = TomlFile.head(lockFile).get("project-id");
        return id == null || id.isBlank() ? Optional.empty() : Optional.of(id);
    }

    private static String hashId(String material) {
        try {
            // 32 hex chars (128 bits) — URL-safe, distinct from minted random ids only by content
            return Hashing.sha256Hex(material).substring(0, 32);
        } catch (Exception e) {
            return mintId();
        }
    }

    private record GitInfo(String remote, String relPath) {}

    /** The remote and the path within its worktree of {@code projectDir}, both read through symlinks. */
    private static Optional<GitInfo> gitInfo(Path projectDir) {
        Path top = gitTopLevel(projectDir);
        if (top == null) return Optional.empty();
        String remote = gitRemote(top);
        if (remote == null || remote.isBlank()) return Optional.empty();
        remote = canonicalizeRemote(remote);
        Path abs = canonical(projectDir);
        Path rel;
        try {
            rel = top.relativize(abs);
        } catch (IllegalArgumentException e) {
            return Optional.empty();
        }
        String relStr = rel.toString().replace('\\', '/');
        if (relStr.isEmpty()) relStr = ".";
        return Optional.of(new GitInfo(remote, relStr));
    }

    private static @Nullable Path gitTopLevel(Path dir) {
        String out = git(dir, "rev-parse", "--show-toplevel");
        if (out == null || out.isBlank()) return null;
        Path p = Path.of(out.trim());
        return Files.isDirectory(p) ? canonical(p) : null;
    }

    private static @Nullable String gitRemote(Path top) {
        String origin = git(top, "remote", "get-url", "origin");
        if (origin != null && !origin.isBlank()) return origin.trim();
        String remotes = git(top, "remote");
        if (remotes == null || remotes.isBlank()) return null;
        String first = remotes.lines()
                .map(String::trim)
                .filter(s -> !s.isEmpty())
                .findFirst()
                .orElse(null);
        if (first == null) return null;
        String url = git(top, "remote", "get-url", first);
        return url == null ? null : url.trim();
    }

    private static String canonicalizeRemote(String remote) {
        String r = remote.trim();
        // git@host:path.git → https://host/path (stable-ish)
        if (r.startsWith("git@")) {
            int colon = r.indexOf(':');
            if (colon > 4) {
                String host = r.substring(4, colon);
                String path = r.substring(colon + 1);
                if (path.endsWith(".git")) path = path.substring(0, path.length() - 4);
                r = "https://" + host + "/" + path;
            }
        }
        if (r.endsWith(".git")) r = r.substring(0, r.length() - 4);
        if (r.endsWith("/")) r = r.substring(0, r.length() - 1);
        return r.toLowerCase(Locale.ROOT);
    }

    private static @Nullable String git(Path cwd, String... args) {
        return run(cwd, GIT_TIMEOUT, GitCommand.of(args));
    }

    /** How long one git probe may take before the identity falls back to the path tier. */
    private static final Duration GIT_TIMEOUT = Duration.ofSeconds(5);

    /**
     * {@code command}'s output (stderr merged) when it exits 0 within {@code timeout}; {@code null}
     * on a non-zero exit, a timeout, or a command that cannot start. The output is drained on its
     * own thread so the bound holds for a command that neither exits nor closes its pipe — a git
     * blocked on a credential prompt or a hung filesystem must not hang a lock write with it. A
     * timed-out command is killed with its descendants.
     */
    static @Nullable String run(Path cwd, Duration timeout, List<String> command) {
        return Processes.outputIfOk(
                new ProcessBuilder(command).directory(cwd.toFile()).redirectErrorStream(true), timeout);
    }
}
