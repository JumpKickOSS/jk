// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Platform;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptorStore;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.PluginSdkFloor;
import cc.jumpkick.runtime.TaskDecl;
import cc.jumpkick.runtime.base.PluginDescriptorOps;
import cc.jumpkick.tool.TrustedPlugins;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Third-party build plugins: the jars a member declares under {@code [java.plugins]}, pinned by
 * their sha256, which run through the same bridge as jk's own plugins ({@link Plugins}) once this
 * machine's user has trusted them, never before.
 *
 * <ul>
 *   <li>Declared: a path pin ({@code hello = { path = "…/hello-plugin-0.1.0.jar", sha256 = "…" }})
 *       is hashed as a copy in jk's store; a coordinate pin ({@code hello = { coordinate =
 *       "com.example:hello-plugin:0.1.0", sha256 = "…" }}) is fetched from the member's
 *       repositories at those bytes only. Only a store copy whose bytes match the pin is used: its
 *       {@code jk-plugin.toml} (data, read without loading a class) is what the member's table
 *       validates against, and the store copy is what forks, so a jar swapped after the check, or
 *       re-published under the same version, never runs.
 *   <li>Locked: {@link #pin} writes the {@code plugin} row with the plugin's closure: every
 *       other jar its fork runs on, each by its digest (a coordinate pin's POM runtime closure; the
 *       SDK a path pin compiled against, {@code jk-plugin-sdk} and {@code jk-host} at its manifest's
 *       {@code sdk}). {@link #closure} fetches and loads each at the digest the lock names and
 *       nothing else; {@link FrozenCoverage} refuses a lock that does not cover a declaration.
 *   <li>Trusted: {@link #gate} refuses the member, before any plan of it and before anything of the
 *       plugin is loaded or forked (no describe, no step), unless the user's {@code
 *       trusted-plugins.toml} (jk's state directory, written by {@code jk trust plugin}) names the
 *       jar's bytes ({@code sha256:<hex>}). Every declared plugin is gated, whatever its group; a
 *       changed jar has another digest and is untrusted again. The trust file and each declared jar
 *       are reads of the plan, so a cached plan never outlives a revoke or a rebuilt jar.
 * </ul>
 */
final class ThirdPartyPlugins {

    private ThirdPartyPlugins() {}

    /** A declared plugin's state: the verified store copy of its jar, or why there is none. */
    record Checked(
            PluginDeclaration declaration,
            @Nullable Path jar,
            @Nullable String problem,
            @Nullable Path declared) {}

    /**
     * The digests of jar files already hashed, by path and {@link FileStamp}: a no-op plan hashes
     * nothing, a rebuilt jar of the same size with its modification time put back (cp -p, an
     * unpacked archive) is hashed again, and a jar written too close to when it was hashed is not
     * remembered at all. Where the stamp is the content's (Windows) it is the digest.
     */
    private static final Map<Path, Stamped> HASHED = new ConcurrentHashMap<>();

    private record Stamped(String stamp, String sha256) {}

    /** The file a path pin names, against the member's directory. */
    static Path declaredPath(Path moduleDir, PluginDeclaration d) {
        Path p = Path.of(Objects.requireNonNull(d.path(), "path"));
        return (p.isAbsolute() ? p : moduleDir.resolve(p)).toAbsolutePath().normalize();
    }

    /** The repositories a coordinate pin's jar is fetched from when jk's store lacks it, built on first use. */
    @FunctionalInterface
    interface Repos {
        RepoGroup get() throws IOException;
    }

    /** {@link #check(Path, PluginDeclaration, Repos)} fetching nothing: what is in jk's store already. */
    static Checked check(Path moduleDir, PluginDeclaration d) {
        return check(moduleDir, d, null);
    }

    /**
     * {@code d} checked against its pin, its jar put in jk's store and its manifest extracted for
     * the parser when the bytes match. A coordinate pin's jar the store lacks is fetched through
     * {@code repos} at the pinned bytes only (none: refused, naming the pin). Nothing of the jar is
     * loaded or run.
     */
    static Checked check(Path moduleDir, PluginDeclaration d, @Nullable Repos repos) {
        Cas cas = JkStores.storeCas();
        Path file = null;
        Path blob;
        try {
            if (d.isPathPin()) {
                file = declaredPath(moduleDir, d);
                if (!Files.isRegularFile(file)) {
                    return new Checked(
                            d,
                            null,
                            "plugin " + d.alias() + ": [java.plugins] " + d.alias() + " path `" + d.path()
                                    + "` is not a readable file (" + file + ")",
                            file);
                }
                String sha = hashed(file, cas);
                if (!sha.equals(d.sha256())) {
                    return new Checked(
                            d,
                            null,
                            "plugin " + d.alias() + ": [java.plugins] " + d.alias() + " sha256 mismatch: declared "
                                    + d.sha256() + " but " + file + " is " + sha
                                    + "; if you built or chose this jar, set sha256 = \"" + sha + "\"",
                            file);
                }
                blob = cas.pathFor(sha);
            } else {
                blob = cas.pathFor(d.sha256());
                file = blob;
                if (!stored(blob, d.sha256(), cas)) {
                    if (repos == null) {
                        return new Checked(
                                d,
                                null,
                                "plugin " + d.alias() + " (" + d.coordinateWithVersion() + ", sha256 " + d.sha256()
                                        + ") is not in jk's store; nothing of it ran. A build fetches it from the"
                                        + " member's repositories",
                                file);
                    }
                    fetchJar(d, repos.get(), cas);
                }
            }
            Path manifest = PluginDescriptorStore.fileFor(moduleDir, d.sha256());
            if (!Files.isRegularFile(manifest)) {
                try {
                    PluginDescriptorOps.materialize(moduleDir, d.sha256(), blob, d.coordinate());
                } catch (IOException notAPlugin) {
                    return new Checked(d, null, "plugin " + d.alias() + ": " + notAPlugin.getMessage(), file);
                }
            }
            return new Checked(d, blob, null, file);
        } catch (IOException | RuntimeException e) {
            return new Checked(d, null, "plugin " + d.alias() + ": " + e.getMessage(), file);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return new Checked(d, null, "plugin " + d.alias() + ": interrupted", file);
        }
    }

    /**
     * Whether jk's store holds {@code sha} at {@code blob} with those bytes: hashed again once its
     * stamp moved ({@link #hashed}). A blob whose bytes are not its name is deleted, so the next
     * fetch puts the pinned bytes back rather than finding the store's copy and trusting it.
     */
    static boolean stored(Path blob, String sha, Cas cas) throws IOException {
        if (!Files.isRegularFile(blob)) return false;
        if (rehashed(blob).equals(sha)) return true;
        Files.deleteIfExists(blob);
        HASHED.remove(blob);
        return false;
    }

    /** {@code file}'s sha256, read again only once its {@link FileStamp} moved. */
    private static String rehashed(Path file) throws IOException {
        FileStamp stamp = FileStamp.of(file, Clock.SYSTEM.millis(), FileStamp.CHANGE_TIMES);
        if (stamp.sha256() != null) return stamp.sha256();
        Stamped known = HASHED.get(file);
        if (known != null && known.stamp().equals(stamp.text())) return known.sha256();
        String sha = Hashing.sha256Hex(file);
        if (HASHED.size() > 1024) HASHED.clear();
        if (!stamp.racy()) HASHED.put(file, new Stamped(stamp.text(), sha));
        return sha;
    }

    /**
     * {@code d}'s jar fetched from {@code repos} at the bytes its pin names, into jk's store. A
     * repository serving other bytes under that version is refused, naming the pin: never stored,
     * never read.
     */
    private static void fetchJar(PluginDeclaration d, RepoGroup repos, Cas cas)
            throws IOException, InterruptedException {
        Coordinate coord = Coordinate.of(d.group(), d.name(), d.version());
        Optional<RepoGroup.RepoFetched> hit;
        try {
            hit = repos.tryFetchArtifact(coord, d.sha256());
        } catch (MavenRepo.ChecksumMismatchException other) {
            throw new IOException(
                    "[java.plugins] " + d.alias() + " pins " + coord.toGav() + " at sha256 " + d.sha256()
                            + ", but the repositories serve other bytes under that version; nothing of it ran."
                            + " If the new jar is the one you chose, set sha256 to its digest and run `jk lock`",
                    other);
        }
        if (hit.isEmpty()) {
            throw new IOException(coord.toGav() + " is in no repository the member reads; nothing of it ran."
                    + " Add the repository that publishes it to [java.repositories]");
        }
        Cas.Stored copy = cas.putFile(hit.get().fetched().cachePath());
        if (!copy.sha256().equals(d.sha256())) {
            throw new IOException("[java.plugins] " + d.alias() + " pins " + coord.toGav() + " at sha256 " + d.sha256()
                    + ", but the jar fetched is " + copy.sha256() + "; nothing of it ran");
        }
    }

    /** {@code file}'s sha256, as the store holds a copy of it (copied first, then hashed). */
    private static String hashed(Path file, Cas cas) throws IOException {
        return hashed(file, cas, Clock.SYSTEM.millis(), FileStamp.CHANGE_TIMES);
    }

    /** {@link #hashed(Path, Cas)} at {@code now}, the stamp read by change time or, without, by content. */
    static String hashed(Path file, Cas cas, long now, boolean changeTimes) throws IOException {
        FileStamp stamp = FileStamp.of(file, now, changeTimes);
        Stamped known = HASHED.get(file);
        String sha = stamp.sha256();
        if (sha == null && known != null && known.stamp().equals(stamp.text())) sha = known.sha256();
        if (sha != null && Files.isRegularFile(cas.pathFor(sha))) return sha;
        sha = cas.putFile(file).sha256();
        if (HASHED.size() > 1024) HASHED.clear();
        if (stamp.sha256() == null && !stamp.racy()) HASHED.put(file, new Stamped(stamp.text(), sha));
        else HASHED.remove(file);
        return sha;
    }

    /**
     * Every declaration of {@code b} checked ({@link #check}), a coordinate pin's jar fetched through
     * {@code repos} when jk's store lacks it; true when a manifest was newly extracted. A
     * declaration that takes a name of jk's own plugins ({@link #claimsOfBuiltIns}) throws, with
     * why.
     */
    static boolean materialize(Path moduleDir, JkBuild b, @Nullable Repos repos) {
        boolean wrote = false;
        for (PluginDeclaration d : b.plugins()) {
            boolean had = Files.isRegularFile(PluginDescriptorStore.fileFor(moduleDir, d.sha256()));
            Checked c = check(moduleDir, d, repos);
            if (!had && c.jar() != null) wrote = true;
        }
        // A declared plugin that takes a name of jk's own is refused here, before anything runs.
        List<String> claims = claimsOfBuiltIns(moduleDir, b);
        if (!claims.isEmpty()) throw new IllegalStateException(String.join("\n", claims));
        return wrote;
    }

    /** The trust list's key for {@code d}: its jar's bytes, however it is pinned. */
    static String trustKey(PluginDeclaration d) {
        return "sha256:" + d.sha256();
    }

    /** The user's plugin trust list, in jk's state directory: what a plan names as read, never opened here. */
    static Path trustFile() {
        return JkdTrust.file();
    }

    /** The trust list jkd checked and read ({@link JkdTrust}); its refusal as the exception. */
    static TrustedPlugins trustList() throws IOException {
        return JkdTrust.load();
    }

    /**
     * Why {@code d} may not run, or null when the user trusts it in {@code list}: not listed, or the
     * list trusts nothing ({@code problem}, jkd's refusal of the file: it names the file, the
     * account that may write it and the fix).
     */
    static @Nullable String untrusted(PluginDeclaration d, @Nullable TrustedPlugins list, @Nullable String problem) {
        if (list != null && list.isTrusted(trustKey(d))) return null;
        return problem == null ? refusal(d) : refusal(d) + " The trust list trusts nothing: " + problem;
    }

    /** {@link #untrusted} against the list jkd hands over now. */
    static @Nullable String untrusted(PluginDeclaration d) {
        try {
            return untrusted(d, trustList(), null);
        } catch (IOException | RuntimeException e) {
            return untrusted(d, null, String.valueOf(e.getMessage()));
        }
    }

    /** The refusal for an untrusted plugin: what it is, its pin, and the one command that trusts it. */
    static String refusal(PluginDeclaration d) {
        String what = d.isPathPin()
                ? "plugin " + d.alias() + " (" + d.coordinateWithVersion() + ", the jar at " + d.path() + ", sha256 "
                        + d.sha256() + ")"
                : "plugin " + d.alias() + " (" + d.coordinateWithVersion() + ", sha256 " + d.sha256() + ")";
        return what + " is not trusted to run build code on this machine; nothing of it ran."
                + " Trust it first: jk trust plugin " + trustKey(d);
    }

    /**
     * The names jk's own plugins answer to, lower-cased: every built-in plugin's id and table, the
     * plugins laid down beside the pack and the ones that may run in the pack host. A declared
     * plugin takes none of them, as its alias, its id or its table ({@link #claimsOfBuiltIns}).
     */
    static Set<String> builtInNames() {
        Set<String> out = new TreeSet<>();
        for (Map.Entry<String, String> e : PluginTableRegistry.builtInTables().entrySet()) {
            out.add(lower(e.getKey()));
            out.add(lower(e.getValue()));
        }
        for (String id : Plugins.bundled().keySet()) out.add(lower(id));
        for (String id : Plugins.CARRIED) out.add(lower(id));
        for (String id : InHostPlugins.IDS) out.add(lower(id));
        return out;
    }

    private static String lower(String s) {
        return s.strip().toLowerCase(Locale.ROOT);
    }

    /**
     * Why each of {@code b}'s declared plugins that claims one of jk's own plugins' names may not
     * be read (empty: none does): its alias, or the id or table its {@code jk-plugin.toml} declares
     * (data read from the verified jar, never a class), in any case. The member is refused as its
     * manifest is read, before its lock is resolved and before anything is forked or loaded: a
     * declared {@code quarkus} would otherwise have made the lock's closure fork jk's own Quarkus
     * worker for it before the planner's gate refused it.
     */
    static List<String> claimsOfBuiltIns(Path moduleDir, JkBuild b) {
        if (b.plugins().isEmpty()) return List.of();
        Set<String> builtIns = builtInNames();
        List<String> out = new ArrayList<>();
        for (PluginDeclaration d : b.plugins()) {
            List<String> claims = new ArrayList<>();
            if (builtIns.contains(lower(d.alias()))) claims.add("the alias `" + d.alias() + "`");
            PluginDescriptor manifest =
                    PluginDescriptorStore.manifestFor(moduleDir, d).orElse(null);
            if (manifest != null && builtIns.contains(lower(manifest.id())))
                claims.add("the id `" + manifest.id() + "`");
            if (manifest != null
                    && builtIns.contains(lower(manifest.table()))
                    && !lower(manifest.table()).equals(lower(manifest.id())))
                claims.add("the table [" + manifest.path() + "]");
            if (claims.isEmpty()) continue;
            out.add("plugin " + d.alias() + ": [java.plugins] " + d.alias() + " takes " + String.join(" and ", claims)
                    + ", a name of one of jk's own plugins; a third-party plugin may not take a built-in plugin's"
                    + " id, table or alias. Rename it (the alias here, and the id and table of its jk-plugin.toml)."
                    + " Nothing of it ran");
        }
        return out;
    }

    /** What the gate decided for a member: why it is not built (empty: it is), and the files that decided. */
    record Gate(List<String> refusals, Set<String> reads) {}

    /**
     * Whether {@code m}'s declared plugins may run: each pin checked against its jar and each jar
     * trusted. A refusal leaves the member unplanned, so nothing of it, and nothing of the plugin,
     * runs. The trust list and each declared jar are what the answer read.
     */
    static Gate gate(Members.Member m, Resolutions resolutions) {
        List<String> refusals = new ArrayList<>();
        Set<String> reads = new LinkedHashSet<>();
        reads.add(trustFile().toString());
        TrustedPlugins list = null;
        String listProblem = null;
        if (!m.build().plugins().isEmpty()) {
            try {
                list = trustList();
            } catch (IOException | RuntimeException e) {
                listProblem = String.valueOf(e.getMessage());
            }
        }
        for (PluginDeclaration d : m.build().plugins()) {
            Checked c = check(m.dir(), d, () -> resolutions.repositories(m));
            Path file = c.declared();
            if (file != null) reads.add(file.toString());
            String problem = c.problem();
            if (problem != null) {
                refusals.add(problem);
            } else if (untrusted(d, list, listProblem) instanceof String why) {
                refusals.add(why);
            } else {
                PluginDescriptor manifest =
                        PluginDescriptorStore.manifestFor(m.dir(), d).orElse(null);
                if (manifest == null) {
                    refusals.add("plugin " + d.alias() + ": its jk-plugin.toml could not be read");
                } else if (PluginTableRegistry.isBuiltIn(manifest.id())
                        || PluginTableRegistry.builtInTables().containsValue(manifest.table())) {
                    // jk's own plugins run as the pack lays them down; a declared jar does not stand in.
                    refusals.add("plugin " + d.alias() + " declares id `" + manifest.id() + "` and table ["
                            + manifest.path() + "], which jk's own " + manifest.id()
                            + " plugin owns; a declared plugin may not replace one of jk's in the Java pack");
                }
            }
        }
        return new Gate(List.copyOf(refusals), reads);
    }

    /**
     * Why the bridge does not run {@code step} of a declared plugin yet, or null: what it runs of
     * no plugin ({@link Plugins#unsupported}), and a step that
     * replaces the compiled classes, feeds the test JVMs or is the packager's product goes through
     * paths that know jk's own plugins only.
     */
    static @Nullable String unsupported(TaskDecl step, PluginDeclarations decls) {
        String any = Plugins.unsupported(step, decls);
        if (any != null) return any;
        if (ClassesTransform.runs(step)) return "replaces the compiled classes, which " + NOT_YET;
        if (Plugins.feedsTestJvm(step)) return "feeds the test JVMs, which " + NOT_YET;
        if (Plugins.product(step, decls)) return "is read by the packager, which " + NOT_YET;
        return null;
    }

    private static final String NOT_YET = "a declared plugin may not do in the Java pack yet";

    /** What of a declared plugin's declarations beyond its steps the bridge does not run: errors and warnings. */
    static void shapeProblems(ActivePlugin a, PluginDeclarations decls, List<String> errors, List<String> problems) {
        if (decls.packager() != null && ActivePlugins.packagesMainArtifact(a)) {
            errors.add("[" + a.manifest().path() + "] packages the main artifact, which " + NOT_YET);
        }
        if (!a.manifest().contributions().providedClasspath().isEmpty()) {
            errors.add(
                    "[" + a.manifest().path() + "] provides jars to the compiles and the test JVMs, which " + NOT_YET);
        }
        if (!decls.commands().isEmpty()) {
            problems.add("[" + a.manifest().path() + "] commands ("
                    + decls.commands().size() + "): a declared plugin's commands are not run by the Java pack yet");
        }
    }

    /**
     * Whether the bridge runs {@code a}: one of jk's own it carries, or one the member declares,
     * whose jar runs only once the planner's gate found it pinned and trusted. A declared
     * plugin's step the bridge does not run ({@link #unsupported}) is an error: its output would
     * be missing.
     */
    static boolean runs(ActivePlugin a) {
        return declared(a) || Plugins.carries(a.manifest().id());
    }

    /**
     * Whether {@code a} is one of jk's own plugins the bridge carries: carried, and not a declared
     * plugin's, whatever id that takes.
     */
    static boolean jksOwn(ActivePlugin a) {
        return !declared(a) && Plugins.carries(a.manifest().id());
    }

    /** Whether {@code a} is a declared plugin (its jar the member's pin), not one laid down beside the pack. */
    static boolean declared(ActivePlugin a) {
        return a.declaration() != null;
    }

    // ---- the lock ------------------------------------------------------------------------------

    /**
     * {@code lock} with {@code b}'s declared plugins pinned: a {@code plugin} row per declaration
     * that checks out (its coordinate, or {@code path:<alias>}; its jar's sha256; the repository a
     * coordinate pin came from) carrying its closure ({@link #closureOf}). A row {@code previous}
     * holds for the same pin is kept as it is, closure and all, unless {@code refresh} names the
     * plugin ({@code jk update}, or a row jk did not write): a lock never takes other bytes for a plugin's jars on its own. A
     * declaration that does not check out fails the lock with the reason: no build is covered by a
     * lock without its row.
     */
    static Lockfile pin(
            Lockfile lock,
            @Nullable Lockfile previous,
            Predicate<PluginDeclaration> refresh,
            Path moduleDir,
            JkBuild b,
            RepoGroup repos,
            Consumer<String> note)
            throws IOException, InterruptedException {
        if (b.plugins().isEmpty()) return lock;
        List<Lockfile.PluginEntry> entries = new ArrayList<>();
        for (Lockfile.PluginEntry e : lock.plugins()) {
            boolean declared = b.plugins().stream()
                    .anyMatch(d ->
                            d.coordinate().equals(e.coordinate()) && d.version().equals(e.version()));
            if (!declared) entries.add(e);
        }
        for (PluginDeclaration d : b.plugins()) {
            Checked c = check(moduleDir, d, () -> repos);
            if (c.jar() == null) throw new IOException(String.valueOf(c.problem()));
            Lockfile.PluginEntry kept = previous == null ? null : row(previous, d);
            if (kept != null
                    && !refresh.test(d)
                    && covers(kept, d, moduleDir) == null
                    && previous.closureServes(kept.closureFiles().keySet(), lock.lockPlatforms())) {
                entries.add(kept);
                continue;
            }
            PluginDescriptor manifest =
                    PluginDescriptorStore.manifestFor(moduleDir, d).orElse(null);
            String source = null;
            if (!d.isPathPin()) {
                var hit = repos.tryFetchArtifact(Coordinate.of(d.group(), d.name(), d.version()), d.sha256());
                if (hit.isPresent())
                    source = hit.get().repo().name() + "+" + hit.get().repo().baseUrl();
            }
            entries.add(new Lockfile.PluginEntry(
                    d.coordinate(),
                    d.version(),
                    "sha256:" + d.sha256(),
                    source,
                    closureOf(d, manifest, lock.lockPlatforms(), repos, note)));
        }
        return lock.withPlugins(entries);
    }

    /** {@code lock}'s {@code plugin} row for {@code d}'s coordinate and version, or null. */
    static Lockfile.@Nullable PluginEntry row(Lockfile lock, PluginDeclaration d) {
        for (Lockfile.PluginEntry e : lock.plugins()) {
            if (d.coordinate().equals(e.coordinate()) && d.version().equals(e.version())) return e;
        }
        return null;
    }

    /**
     * What {@code row} lacks to pin {@code d}, as words for an error, or null when it pins it: the
     * jar's bytes the declaration names, and a closure when the plugin forks third-party code.
     */
    static @Nullable String covers(Lockfile.@Nullable PluginEntry row, PluginDeclaration d, Path moduleDir) {
        String what = "plugin " + d.alias() + " (" + d.coordinateWithVersion() + ")";
        if (row == null) return "it has no plugin row for " + what;
        if (!d.sha256().equals(row.sha256Hex())) {
            return "its plugin row for " + what + " pins " + row.checksum() + ", not the sha256 [java.plugins] "
                    + d.alias() + " pins (" + d.sha256() + ")";
        }
        PluginDescriptor manifest =
                PluginDescriptorStore.manifestFor(moduleDir, d).orElse(null);
        if (row.closure().isEmpty() && forks(d, manifest)) {
            return "its plugin row for " + what + " names no jar the plugin runs on (its closure)";
        }
        return null;
    }

    /** Whether {@code d} forks third-party code: a code layer, and not jk's own group. */
    private static boolean forks(PluginDeclaration d, @Nullable PluginDescriptor manifest) {
        return PluginSdkFloor.needsFloor(d) && (manifest == null || manifest.code() != null);
    }

    /**
     * The closure lines of {@code d}: every jar its fork runs on besides its own, each fetched from
     * {@code repos} and pinned by the digest of what was fetched, in classpath order. A coordinate
     * pin's are its POM's runtime closure; the SDK it compiled against ({@code jk-plugin-sdk} and
     * {@code jk-host} at its manifest's {@code sdk}) joins any closure that lacks it. A plugin
     * without a code layer never forks and has none. A jar no repository serves, or that cannot be
     * asked for, fails, naming it: a list short of it would read as whole ({@link #covers}). Another
     * platform's jar that is not published has no line, and a build on that platform is refused
     * ({@link ClosureJar#forHost}).
     */
    static List<String> closureOf(
            PluginDeclaration d,
            @Nullable PluginDescriptor manifest,
            List<Platform> platforms,
            RepoGroup repos,
            Consumer<String> note)
            throws IOException, InterruptedException {
        if (!forks(d, manifest)) return List.of();
        Cas cas = JkStores.storeCas();
        List<String> out = new ArrayList<>();
        Set<String> modules = new HashSet<>();
        if (!d.isPathPin()) {
            Coordinate root = Coordinate.of(d.group(), d.name(), d.version());
            Platform host = Platform.host();
            for (ClosureJar jar : PluginSdkFloor.closure(repos, root, platforms)) {
                RepoGroup.RepoFetched hit = fetched(d, jar.jar(), repos);
                if (hit == null) {
                    if (!jar.on(host)) continue;
                    throw new IOException("plugin " + d.alias() + " (" + d.coordinateWithVersion() + ") runs on "
                            + jar.jar() + ", which no repository the member reads serves");
                }
                out.add(Lockfile.PluginEntry.closureLine(
                        jar, cas.putFile(hit.fetched().cachePath()).sha256()));
                modules.add(jar.jar().module());
            }
        }
        String version = PluginSdkFloor.version(manifest);
        if (manifest == null || manifest.sdk() == null) {
            note.accept("note: " + d.coordinate() + " declares no SDK version; using this JumpKick's, " + version);
        }
        for (Coordinate jar : PluginSdkFloor.floor(version)) {
            if (modules.contains(jar.module())) continue;
            RepoGroup.RepoFetched hit = fetched(d, jar, repos);
            if (hit == null) {
                throw new IOException("plugin " + d.alias() + ": " + PluginSdkFloor.missing(d.coordinate(), jar));
            }
            out.add(Lockfile.PluginEntry.closureLine(
                    ClosureJar.everywhere(jar),
                    cas.putFile(hit.fetched().cachePath()).sha256()));
        }
        return List.copyOf(out);
    }

    /** {@code jar} of {@code d}'s closure, null when no repository serves it; a failure names {@code d}. */
    private static RepoGroup.@Nullable RepoFetched fetched(PluginDeclaration d, Coordinate jar, RepoGroup repos)
            throws IOException, InterruptedException {
        try {
            return repos.tryFetchArtifact(jar).orElse(null);
        } catch (IOException e) {
            throw new IOException("plugin " + d.alias() + " runs on " + jar.toGav() + ": " + e.getMessage(), e);
        }
    }

    /**
     * The jars besides its own {@code d} forks with: its lock row's closure, each file from jk's
     * store at the digest the row pins, fetched by coordinate at that digest when the store lacks
     * it. A lock that does not pin {@code d} (no row, another jar, no closure), and a file no
     * repository serves at its pinned bytes, are refused naming the pin and the remedy.
     */
    static List<Path> closure(PluginDeclaration d, @Nullable PluginDescriptor manifest, Lockfile lock, RepoGroup repos)
            throws IOException, InterruptedException {
        Lockfile.PluginEntry row = row(lock, d);
        if (row == null || !d.sha256().equals(row.sha256Hex())) {
            throw new IOException("plugin " + d.alias() + ": jk-lock.toml does not pin it: "
                    + Objects.requireNonNull(covers(row, d, Path.of("."))) + "; run `jk lock`");
        }
        Cas cas = JkStores.storeCas();
        List<Path> out = new ArrayList<>();
        Map<ClosureJar, String> files = row.closureFiles();
        for (ClosureJar jar : ClosureJar.forHost("plugin " + d.alias(), List.copyOf(files.keySet()), Platform.host())) {
            out.add(load(d, jar.jar(), Objects.requireNonNull(files.get(jar)), repos, cas));
        }
        if (out.isEmpty() && forks(d, manifest)) {
            throw new IOException("plugin " + d.alias() + ": "
                    + PluginSdkFloor.missing(
                            d.coordinate(),
                            PluginSdkFloor.floor(PluginSdkFloor.version(manifest))
                                    .getFirst()));
        }
        return out;
    }

    /**
     * {@code coord} of {@code d}'s closure as jk's store holds it at {@code sha}, its bytes checked
     * again once the file's stamp moved; fetched at those bytes when the store lacks them. Other
     * bytes, in the store or from a repository, are refused, naming the pin.
     */
    static Path load(PluginDeclaration d, Coordinate coord, String sha, RepoGroup repos, Cas cas)
            throws IOException, InterruptedException {
        Path blob = cas.pathFor(sha);
        if (stored(blob, sha, cas)) return blob;
        Optional<RepoGroup.RepoFetched> fetched;
        try {
            fetched = repos.tryFetchArtifact(coord, sha);
        } catch (MavenRepo.ChecksumMismatchException other) {
            throw new IOException(republished(d, coord, sha), other);
        }
        if (fetched.isEmpty()) {
            throw new IOException("plugin " + d.alias() + ": " + coord.toGav() + " of its closure (sha256 " + sha
                    + " in jk-lock.toml) is in no repository the member reads; nothing of it ran");
        }
        Cas.Stored copy = cas.putFile(fetched.get().fetched().cachePath());
        if (!copy.sha256().equals(sha)) throw new IOException(republished(d, coord, sha));
        return copy.path();
    }

    /** The refusal for a closure jar a repository serves with other bytes than the lock pins. */
    static String republished(PluginDeclaration d, Coordinate coord, String sha) {
        return "plugin " + d.alias() + ": jk-lock.toml pins " + coord.toGav() + " of its closure at sha256 " + sha
                + ", but the repositories serve other bytes under that version; nothing of the plugin ran."
                + " Restore the pinned jar, or run `jk update " + d.coordinate()
                + "` then `jk lock` to pin what they serve now";
    }

    /** The digest of a declared plugin's code: its jar and its closure, by content. */
    static String codeDigest(Path jar, List<Path> floor) {
        Cas cas = JkStores.storeCas();
        StringBuilder sb = new StringBuilder();
        // Store paths are named by their sha256: the names are the bytes.
        sb.append("jar=").append(cas.hashFromPath(jar).orElse(jar.toString())).append('\n');
        for (Path p : floor)
            sb.append("floor=").append(cas.hashFromPath(p).orElse(p.toString())).append('\n');
        return Hashing.sha256Hex(sb.toString().getBytes(StandardCharsets.UTF_8));
    }
}
