// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.http;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.time.Clock;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URI;
import java.net.http.HttpHeaders;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.time.Instant;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * When Maven Central refuses this host, route Central traffic to Google's GCS mirror for a while.
 *
 * <p>Central refuses a host two ways. Sonatype enforces a <b>per-IP</b> quota and answers HTTP 429
 * above it; Cloudflare, which fronts Central's edge, blocks a host it judges abusive and answers
 * HTTP 403 with {@code Server: cloudflare} (or {@code cf-mitigated}) on every request — a plain
 * 403 without those headers is a permission answer and is handed back as one. Both are sticky:
 * once tripped, they do not clear for hours, and a rejected request still costs something. jk's own
 * request rate is not the problem — a single-dependency project is refused just as readily as a
 * large one — so throttling further would not help. The only recovery is to ask somewhere else.
 *
 * <h2>Why a wholesale, sticky switch</h2>
 *
 * Per-request failover would let one resolve read some coordinates from Central and others from the
 * mirror. If the mirror lags even slightly, that mixes two views of "which versions exist" inside a
 * single resolve, and the resulting {@code jk-lock.toml} would depend on the order requests happened to
 * fail. Switching <em>everything</em> Central-bound for a fixed window keeps one resolve on one
 * source, which is the property that matters.
 *
 * <p>The window is tracked by a stamp file's mtime, the same way {@link
 * cc.jumpkick.http.Http}'s callers already age other on-disk state — so it survives an engine
 * restart, which matters because {@code jk engine stop} between attempts would otherwise forget the
 * rate limit and go straight back to hammering Central.
 *
 * <h2>The mirror first, Central for what it lacks</h2>
 *
 * Apart from the refusal window there is a standing preference ({@link #routeForDownload}): release
 * POMs and artifacts, and the {@code .sha1} that verifies an unpinned one, are asked of the mirror
 * first, and of Central only when the mirror does not have them (a release too fresh for it, a
 * checksum it lacks). A cold lock then sends Central almost nothing: its version lists ({@code
 * maven-metadata.xml}), which change and which the mirror can lag, stay on Central until Central
 * refuses. A release file's bytes are immutable, so the mirror can lag only by a 404, never by
 * different bytes; a pinned file is checked against the lock's sha256 whoever served it.
 *
 * <p>{@code JK_CENTRAL_MIRROR=bytes} keeps the stricter split, where the mirror carries the bytes
 * and Central vouches for them: the {@code .sha1} of an unpinned file is asked of Central, so a
 * mirror serving altered bytes with a matching checksum cannot reach a first lock. It costs one
 * request to Central per file a cold lock pins, which is what trips Central's per-address limit;
 * while the window is open the checksums come from the mirror anyway, and the run says so.
 *
 * <h2>What this deliberately does not do</h2>
 *
 * It does not rewrite the repository's identity. The lockfile records the repo's configured URL, so a
 * lock written while mirrored is byte-identical to one written normally: the mirror is a transport
 * detail, not a source of record. Nor does it touch any repository other than Central.
 *
 * <p>Note the {@code /maven2/} prefix. Google also serves {@code /repos/central/data/}, which answers
 * HTTP 200 with a <b>2019 snapshot</b> — using that would silently resolve floating selectors to
 * years-old versions instead of failing, which is worse than a rate limit.
 */
public final class CentralMirror {

    /** Maven Central's canonical host. Only traffic to this host is ever rewritten. */
    public static final String CENTRAL_HOST = "repo.maven.apache.org";

    /** Google's GCS-hosted Central mirror. The {@code /maven2/} prefix is the live one. */
    public static final String MIRROR_BASE = "https://maven-central.storage-download.googleapis.com/maven2";

    /** How long one refusal keeps us on the mirror. */
    public static final Duration DEFAULT_WINDOW = Duration.ofHours(4);

    /**
     * Set to {@code off}/{@code false}/{@code 0} to keep using Central even when rate-limited; to
     * {@code bytes} for the mirror to carry bytes while Central vouches for them ({@link
     * #vouches()}).
     */
    public static final String ENV_DISABLE = "JK_CENTRAL_MIRROR";

    /** The {@link #ENV_DISABLE} value under which Central, not the mirror, vouches for the mirror's bytes. */
    public static final String BYTES_ONLY = "bytes";

    /**
     * Why the window is open, recorded as the stamp's first line so the note can name it. A stamp
     * without a recognisable first line — one armed by hand with {@code touch} — reads as a rate
     * limit.
     */
    enum Cause {
        RATE_LIMITED("rate-limited", "Maven Central is rate-limiting this host (HTTP 429)"),
        BLOCKED("blocked", "Maven Central is blocking this host (Cloudflare)");

        final String line;
        final String text;

        Cause(String line, String text) {
            this.line = line;
            this.text = text;
        }

        static Cause parse(@Nullable String firstLine) {
            for (Cause c : values()) {
                if (c.line.equals(firstLine)) return c;
            }
            return RATE_LIMITED;
        }
    }

    /** How long the mirror's 404 for a file asked of it by name spares the fallback that follows from asking again. */
    static final Duration MISS_MEMORY = Duration.ofMinutes(1);

    /** The one instance production uses; see {@link #standard()}. */
    private static final CentralMirror STANDARD = new CentralMirror(
            JkDirs.cache(),
            DEFAULT_WINDOW,
            enabledByEnv(ProcessEnv::get),
            CENTRAL_HOST,
            MIRROR_BASE,
            !centralVouchesByEnv(ProcessEnv::get));

    private final Path cacheDir;
    private final Path stamp;
    private final Duration window;
    private final boolean enabled;
    private final String centralHost;
    private final String mirrorBase;
    /** Whether the mirror's own checksums verify the bytes it carries ({@link #vouches()}). */
    private final boolean mirrorVouches;
    /** Mirror files that answered 404 while the window was open, each with when it did. */
    private final Map<URI, Instant> misses = new ConcurrentHashMap<>();

    /**
     * The test seam. Package-private so {@link #standard()} is the only way production obtains a
     * mirror, which is what keeps the window to one directory.
     *
     * @param centralHost the host to treat as rate-limitable (normally {@link #CENTRAL_HOST})
     * @param mirrorBase the base URL to route to, no trailing slash (normally {@link #MIRROR_BASE})
     */
    CentralMirror(Path cacheDir, Duration window, boolean enabled, String centralHost, String mirrorBase) {
        this(cacheDir, window, enabled, centralHost, mirrorBase, true);
    }

    /** As above; {@code mirrorVouches} false is {@link #BYTES_ONLY}: Central vouches for the mirror's bytes. */
    CentralMirror(
            Path cacheDir,
            Duration window,
            boolean enabled,
            String centralHost,
            String mirrorBase,
            boolean mirrorVouches) {
        this.cacheDir = cacheDir;
        this.stamp = CacheTree.CENTRAL_RATE_LIMITED.under(cacheDir);
        this.window = window;
        this.enabled = enabled;
        this.centralHost = centralHost;
        this.mirrorBase = mirrorBase.endsWith("/") ? mirrorBase.substring(0, mirrorBase.length() - 1) : mirrorBase;
        this.mirrorVouches = mirrorVouches;
    }

    CentralMirror(Path cacheDir, Duration window, boolean enabled) {
        this(cacheDir, window, enabled, CENTRAL_HOST, MIRROR_BASE);
    }

    /**
     * The shared instance: stamp under {@link JkDirs#cache()}, a four-hour window, honouring
     * {@link #ENV_DISABLE}.
     *
     * <p>It takes no directory, and there is only one of it. The window is a single fact about this
     * machine's IP, and both legs of a build act on it — the transport reroutes enumeration, the
     * artifact fetch reroutes bytes. A caller that named its own directory would record a 429 where the
     * other leg cannot read it, leaving a switch that is meant to be wholesale sticky for only half the
     * build. {@code JK_CACHE_DIR} and {@code JK_CENTRAL_MIRROR} are both forwarded to a spawned engine,
     * so client and engine read the same stamp.
     *
     * <p>Resolved once per process: the layout is fixed at JVM start and {@link System#getenv} cannot
     * change, so deriving it per caller can only produce disagreement.
     */
    public static CentralMirror standard() {
        return STANDARD;
    }

    /**
     * A mirror whose window lives under {@code cacheDir} instead of the machine's cache, for a test
     * in another package that drives a repository against Central's canonical host through a fake
     * transport. Production code has no use for it: a second window is the half-sticky switch
     * {@link #standard()} exists to prevent.
     */
    public static CentralMirror isolated(Path cacheDir, boolean enabled) {
        return new CentralMirror(cacheDir, DEFAULT_WINDOW, enabled);
    }

    /** Visible for tests: the single file that carries the window. */
    Path stampFile() {
        return stamp;
    }

    static boolean enabledByEnv(Function<String, @Nullable String> env) {
        return centralVouchesByEnv(env)
                || EnvValues.parseBool(env.apply(ENV_DISABLE)).orElse(true);
    }

    /** True when {@link #ENV_DISABLE} is {@link #BYTES_ONLY}. */
    static boolean centralVouchesByEnv(Function<String, @Nullable String> env) {
        String v = env.apply(ENV_DISABLE);
        return v != null && v.trim().equalsIgnoreCase(BYTES_ONLY);
    }

    /**
     * True when a Central-bound file's checksum is asked of the mirror first, beside its bytes, and of
     * Central only when the mirror lacks it: the default. False with the mirror off, and under {@link
     * #BYTES_ONLY}, where Central alone vouches until it refuses this host.
     */
    public boolean vouches() {
        return enabled && mirrorVouches;
    }

    /** This mirror, sharing its window, with Central vouching for its bytes ({@link #BYTES_ONLY}); for tests. */
    public CentralMirror centralVouches() {
        return new CentralMirror(cacheDir, window, enabled, centralHost, mirrorBase, false);
    }

    /** True unless {@link #ENV_DISABLE} switched the mirror off, leaving Central's refusals as the answer. */
    public boolean enabled() {
        return enabled;
    }

    /**
     * Cloudflare's block of this host reaching a caller with the mirror switched off: there is
     * nowhere to reissue the request, so the block itself is the answer, named as such with the
     * switch that keeps the mirror off. Not retried — every retry feeds a block that escalates on
     * traffic.
     */
    public static final class BlockedException extends IOException {
        public BlockedException(URI uri) {
            super(Cause.BLOCKED.text + ": HTTP 403 fetching " + SafeUri.forMessage(uri) + "; unset " + ENV_DISABLE
                    + " to use the mirror " + MIRROR_BASE);
        }
    }

    /** True when {@code uri} targets the host this instance treats as Central. */
    public boolean matches(URI uri) {
        return uri != null && centralHost.equalsIgnoreCase(uri.getHost());
    }

    /** True when {@code uri} is a file on the mirror. */
    public boolean carries(URI uri) {
        return uri != null && uri.toString().startsWith(mirrorBase + "/");
    }

    /** The refusal the open window records, or null while Central is asked directly. */
    @Nullable
    Cause window() {
        return active() ? recordedCause() : null;
    }

    /**
     * Whether {@code asked}, a Central file the mirror does not have while the window {@code why} is
     * open, is asked of Central itself once Central's {@link HostCooldown} has lapsed. Only under a
     * rate limit, where one request per mirror miss is a small cost against a file that cannot be
     * fetched for hours; never under a Cloudflare block, which escalates on any traffic. Never for
     * {@code maven-metadata.xml}, so version enumeration stays on one source for the window.
     */
    static boolean asksCentralFor(URI asked, Cause why) {
        String path = asked.getPath();
        if (why != Cause.RATE_LIMITED || path == null) return false;
        return !path.substring(path.lastIndexOf('/') + 1).startsWith("maven-metadata.xml");
    }

    /**
     * Record that the mirror answered 404 for {@code mirrored}, a file asked of it by name, so the
     * fallback to Central's URL that follows does not ask the mirror again ({@link #missed}). Kept
     * only while the window is open, the one time that fallback is routed back to the mirror.
     */
    void noteMiss(URI mirrored) {
        if (!active()) return;
        Instant now = Clock.SYSTEM.instant();
        misses.values().removeIf(at -> at.plus(MISS_MEMORY).isBefore(now));
        misses.put(mirrored, now);
    }

    /** True, once, when the mirror answered 404 for {@code mirrored} within {@link #MISS_MEMORY}. */
    boolean missed(URI mirrored) {
        Instant at = misses.remove(mirrored);
        return at != null && !at.plus(MISS_MEMORY).isBefore(Clock.SYSTEM.instant());
    }

    /**
     * True when {@code status} and {@code headers} are Cloudflare blocking the requesting host: a 403
     * whose {@code Server} is {@code cloudflare} or that carries {@code cf-mitigated}. A 403 from
     * anything else, and every other status Cloudflare merely passes through, is not a block.
     */
    public static boolean isCloudflareBlock(int status, HttpHeaders headers) {
        if (status != 403) return false;
        boolean cloudflare = headers.firstValue("server")
                .map(v -> v.trim().equalsIgnoreCase("cloudflare"))
                .orElse(false);
        return cloudflare || headers.firstValue("cf-mitigated").isPresent();
    }

    /** True while a recent refusal still has us on the mirror. */
    public boolean active() {
        if (!enabled) return false;
        try {
            if (!Files.isRegularFile(stamp)) return false;
            Instant seen = Files.getLastModifiedTime(stamp).toInstant();
            return Duration.between(seen, Clock.SYSTEM.instant()).compareTo(window) < 0;
        } catch (IOException e) {
            return false; // unreadable stamp: prefer Central over guessing
        }
    }

    /**
     * Record that Central rate-limited us (HTTP 429), starting (or restarting) the window.
     *
     * <p>A later refusal legitimately extends the window, because it means the refusal is still in
     * force.
     */
    public void noteRateLimited() {
        note(Cause.RATE_LIMITED);
    }

    /** Record that Cloudflare is blocking this host on Central's behalf, starting (or restarting) the window. */
    public void noteBlocked() {
        note(Cause.BLOCKED);
    }

    /**
     * Start or extend the window under {@code cause}. The stamp is touched when it already names
     * {@code cause} and rewritten when the cause changed, so the note always names the latest refusal.
     */
    private void note(Cause cause) {
        if (!enabled) return;
        try {
            Files.createDirectories(stamp.getParent());
            if (Files.exists(stamp) && recordedCause() == cause) {
                Files.setLastModifiedTime(stamp, FileTime.from(Clock.SYSTEM.instant()));
                return;
            }
            Files.writeString(
                    stamp,
                    cause.line + "\n" + cause.text + ". Central-bound requests route to\n" + mirrorBase
                            + " until this file is older than " + window.toHours()
                            + "h. Delete it to retry Central immediately.\n");
        } catch (IOException e) {
            // Losing the stamp loses the window: the refused request is still reissued against
            // the mirror, but the next one asks Central again. Never fail a build over it.
        }
    }

    /** The cause the stamp records; a rate limit when the stamp is missing, empty or hand-made. */
    private Cause recordedCause() {
        try (var lines = Files.lines(stamp)) {
            return Cause.parse(lines.findFirst().orElse(null));
        } catch (IOException | UncheckedIOException e) {
            return Cause.RATE_LIMITED;
        }
    }

    /**
     * The one line the results carry while the window is open — which refusal Central gave and how
     * long Central-bound requests go to the mirror — or empty when Central is being asked directly.
     */
    public Optional<String> note() {
        if (!active()) return Optional.empty();
        return Optional.of(recordedCause().text + "; using the mirror for " + window.toHours() + " h");
    }

    /** When the window expires, or null when not currently mirrored. */
    public @Nullable Instant activeUntil() {
        try {
            if (!Files.isRegularFile(stamp)) return null;
            return Files.getLastModifiedTime(stamp).toInstant().plus(window);
        } catch (IOException e) {
            return null;
        }
    }

    /**
     * {@code uri} redirected to the mirror when it is Central-bound and the window is open;
     * unchanged otherwise.
     */
    public URI route(URI uri) {
        if (!matches(uri) || !active()) return uri;
        return toMirror(uri);
    }

    /**
     * The mirror URI for a Central-bound <em>file</em> fetch — a POM or an artifact — regardless of
     * the window.
     *
     * <p>{@link #route} is the refusal reaction: only reroute once Central has refused. This is the
     * standing preference for immutable release files and their checksums: an unpinned file's bytes
     * are checked against the {@code .sha1} the mirror publishes beside them, Central's when the
     * mirror has none (Central's alone under {@link #BYTES_ONLY}), and a pinned one against the
     * lock's sha256. A lagging mirror cannot serve stale content for a
     * release coordinate, only a 404, which falls back to Central. While the window is open that
     * fallback reaches Central only as {@link #asksCentralFor} allows, and otherwise fails naming the
     * refusal. Version <em>enumeration</em> is the opposite case: {@code maven-metadata.xml} changes,
     * the mirror can lag, so it keeps asking Central and only falls back once refused.
     *
     * <p>Also spends the mirror's much larger concurrency budget instead of Sonatype's per-IP quota, which
     * is the point of {@link HostRateLimiter#MIRROR_PERMITS}.
     */
    public URI routeForDownload(URI uri) {
        if (!enabled || !matches(uri)) return uri;
        return toMirror(uri);
    }

    /**
     * The mirror URI for a Central URI, preserving the path below {@code /maven2}.
     *
     * <p>Central's path is already {@code /maven2/<coords>} and the mirror uses the same layout, so
     * this is a host swap — but the path is taken apart rather than string-replaced so a repository
     * configured with a different Central prefix still lands in the right place.
     */
    URI toMirror(URI uri) {
        String path = uri.getRawPath() == null ? "" : uri.getRawPath();
        String suffix = path.startsWith("/maven2/") ? path.substring("/maven2/".length()) : trimLeadingSlash(path);
        String query = uri.getRawQuery() == null ? "" : "?" + uri.getRawQuery();
        return URI.create(mirrorBase + "/" + suffix + query);
    }

    private static String trimLeadingSlash(String s) {
        return s.startsWith("/") ? s.substring(1) : s;
    }
}
