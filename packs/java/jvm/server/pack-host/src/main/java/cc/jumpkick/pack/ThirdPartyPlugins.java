// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptorStore;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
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
import java.nio.file.attribute.BasicFileAttributes;
import java.nio.file.attribute.FileTime;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * Third-party build plugins: the jars a member declares under {@code [java.plugins]}, pinned by
 * their sha256, which run through the same bridge as jk's own plugins ({@link Plugins}) once this
 * machine's user has trusted them, never before.
 *
 * <ul>
 *   <li>Declared: a path pin ({@code hello = { path = "…/hello-plugin-0.1.0.jar", sha256 = "…" }})
 *       is hashed as a copy in jk's store, and only a copy whose bytes match the pin is used: its
 *       {@code jk-plugin.toml} (data, read without loading a class) is what the member's table
 *       validates against, and the store copy is what forks, so a jar swapped after the check never
 *       runs. A coordinate pin is refused for now, by name.
 *   <li>Locked: {@link #pin} writes the {@code [[plugin]]} row and the SDK floor the plugin compiled
 *       against ({@code jk-plugin-sdk} and {@code jk-host} at its manifest's {@code sdk}, as {@code
 *       plugin}-scoped rows), as jk's lock does.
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
     * The verdicts of jar files already hashed, by path and stamp: a no-op plan hashes nothing. The
     * stamp is Git's: size, modification and change time and the file's identity, so a rebuilt jar
     * of the same size with its modification time put back (cp -p, an unpacked archive) is hashed
     * again; and a jar written too close to when it was hashed is not remembered at all.
     */
    private static final Map<Path, Stamped> HASHED = new ConcurrentHashMap<>();

    private record Stamped(
            long size,
            long modified,
            long changed,
            @Nullable Object key,
            String sha256) {}

    /** How long after a jar's last write its stamp cannot vouch for its bytes (the coarsest clocks' 2 s). */
    private static final long RACY_MS = 2_000;

    /** The file a path pin names, against the member's directory. */
    static Path declaredPath(Path moduleDir, PluginDeclaration d) {
        Path p = Path.of(Objects.requireNonNull(d.path(), "path"));
        return (p.isAbsolute() ? p : moduleDir.resolve(p)).toAbsolutePath().normalize();
    }

    /**
     * {@code d} checked against its pin, its jar put in jk's store and its manifest extracted for
     * the parser when the bytes match. Nothing of the jar is loaded or run.
     */
    static Checked check(Path moduleDir, PluginDeclaration d) {
        if (!d.isPathPin()) {
            return new Checked(
                    d,
                    null,
                    "plugin " + d.alias() + " (" + d.coordinateWithVersion()
                            + "): a plugin pinned by Maven coordinate is not run by the Java pack yet; pin its jar"
                            + " by path and sha256",
                    null);
        }
        Path file = declaredPath(moduleDir, d);
        if (!Files.isRegularFile(file)) {
            return new Checked(
                    d,
                    null,
                    "plugin " + d.alias() + ": [java.plugins] " + d.alias() + " path `" + d.path()
                            + "` is not a readable file (" + file + ")",
                    file);
        }
        Cas cas = JkStores.storeCas();
        try {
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
            Path blob = cas.pathFor(sha);
            Path manifest = PluginDescriptorStore.fileFor(moduleDir, sha);
            if (!Files.isRegularFile(manifest)) {
                try {
                    PluginDescriptorOps.materialize(moduleDir, sha, blob, d.coordinate());
                } catch (IOException notAPlugin) {
                    return new Checked(d, null, "plugin " + d.alias() + ": " + notAPlugin.getMessage(), file);
                }
            }
            return new Checked(d, blob, null, file);
        } catch (IOException | RuntimeException e) {
            return new Checked(d, null, "plugin " + d.alias() + ": " + e.getMessage(), file);
        }
    }

    /** {@code file}'s sha256, as the store holds a copy of it (copied first, then hashed). */
    private static String hashed(Path file, Cas cas) throws IOException {
        long now = Clock.SYSTEM.millis();
        Stamped stamp = stamp(file, "");
        Stamped known = HASHED.get(file);
        if (known != null
                && stamp.equals(new Stamped(known.size(), known.modified(), known.changed(), known.key(), ""))
                && Files.isRegularFile(cas.pathFor(known.sha256()))) {
            return known.sha256();
        }
        String sha = cas.putFile(file).sha256();
        if (HASHED.size() > 1024) HASHED.clear();
        if (now - Math.max(stamp.modified(), stamp.changed()) > RACY_MS) {
            HASHED.put(file, new Stamped(stamp.size(), stamp.modified(), stamp.changed(), stamp.key(), sha));
        } else {
            HASHED.remove(file);
        }
        return sha;
    }

    /** {@code file}'s stamp, its digest {@code sha256}: the change time where the platform gives one, else 0. */
    private static Stamped stamp(Path file, String sha256) throws IOException {
        BasicFileAttributes a = Files.readAttributes(file, BasicFileAttributes.class);
        long changed = 0;
        try {
            if (Files.getAttribute(file, "unix:ctime") instanceof FileTime t) changed = t.toMillis();
        } catch (UnsupportedOperationException | IllegalArgumentException noUnixView) {
            // Windows: size, modification time and identity
        }
        return new Stamped(a.size(), a.lastModifiedTime().toMillis(), changed, a.fileKey(), sha256);
    }

    /**
     * Every declaration of {@code b} checked ({@link #check}); true when a manifest was newly
     * extracted. A declaration that takes a name of jk's own plugins ({@link #claimsOfBuiltIns})
     * throws, with why.
     */
    static boolean materialize(Path moduleDir, JkBuild b) {
        boolean wrote = false;
        for (PluginDeclaration d : b.plugins()) {
            boolean had = d.isPathPin() && Files.isRegularFile(PluginDescriptorStore.fileFor(moduleDir, d.sha256()));
            Checked c = check(moduleDir, d);
            if (!had && c.jar() != null) wrote = true;
        }
        // A declared plugin that takes a name of jk's own is refused here, before anything runs.
        List<String> claims = claimsOfBuiltIns(moduleDir, b);
        if (!claims.isEmpty()) throw new IllegalStateException(String.join("\n", claims));
        return wrote;
    }

    /** The trust list's key for {@code d}: a path pin by its bytes, a coordinate pin by group:artifact. */
    static String trustKey(PluginDeclaration d) {
        return d.isPathPin() ? "sha256:" + d.sha256() : d.coordinate();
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
            PluginDescriptor manifest = d.isPathPin()
                    ? PluginDescriptorStore.manifestFor(moduleDir, d).orElse(null)
                    : null;
            if (manifest != null && builtIns.contains(lower(manifest.id())))
                claims.add("the id `" + manifest.id() + "`");
            if (manifest != null
                    && builtIns.contains(lower(manifest.table()))
                    && !lower(manifest.table()).equals(lower(manifest.id())))
                claims.add("the table [" + manifest.table() + "]");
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
    static Gate gate(Members.Member m) {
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
            Checked c = check(m.dir(), d);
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
                            + manifest.table() + "], which jk's own " + manifest.id()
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
            errors.add("[" + a.manifest().table() + "] packages the main artifact, which " + NOT_YET);
        }
        if (!a.manifest().contributions().providedClasspath().isEmpty()) {
            errors.add(
                    "[" + a.manifest().table() + "] provides jars to the compiles and the test JVMs, which " + NOT_YET);
        }
        if (!decls.commands().isEmpty()) {
            problems.add("[" + a.manifest().table() + "] commands ("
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
     * {@code lock} with {@code b}'s declared plugins pinned as jk's lock pins them: a {@code
     * [[plugin]]} row per declaration ({@code path:<alias>}, {@code local}, its sha256) and the
     * SDK floor each one forks with, resolved from the member's repositories. A declaration that
     * does not check out is left out (the plan refuses it with the reason).
     */
    static Lockfile pin(Lockfile lock, Path moduleDir, JkBuild b, RepoGroup repos, Consumer<String> note)
            throws IOException, InterruptedException {
        if (b.plugins().isEmpty()) return lock;
        List<Lockfile.PluginEntry> entries = new ArrayList<>();
        for (Lockfile.PluginEntry e : lock.plugins()) {
            boolean declared = b.plugins().stream()
                    .anyMatch(d ->
                            d.coordinate().equals(e.coordinate()) && d.version().equals(e.version()));
            if (!declared) entries.add(e);
        }
        List<Lockfile.Artifact> sdkRows = new ArrayList<>();
        for (PluginDeclaration d : b.plugins()) {
            Checked c = check(moduleDir, d);
            if (c.jar() == null) continue;
            entries.add(new Lockfile.PluginEntry(d.coordinate(), d.version(), "sha256:" + d.sha256()));
            PluginDescriptor manifest =
                    PluginDescriptorStore.manifestFor(moduleDir, d).orElse(null);
            if (manifest == null || manifest.code() == null || !PluginSdkFloor.needsFloor(d)) continue;
            sdkRows.addAll(PluginSdkFloor.rows(repos, d, manifest, note));
        }
        return PluginSdkFloor.withRows(lock.withPlugins(entries), sdkRows);
    }

    /**
     * The SDK floor {@code d} forks with: the lock's {@code plugin}-scoped rows it pinned, each
     * file from jk's store at its digest, fetched by coordinate and digest when the store lacks it.
     * Empty with a refusal when the lock carries none.
     */
    static List<Path> floor(PluginDeclaration d, @Nullable PluginDescriptor manifest, Lockfile lock, RepoGroup repos)
            throws IOException, InterruptedException {
        Cas cas = JkStores.storeCas();
        List<Path> out = new ArrayList<>();
        String pinnedBy = "plugin:" + d.coordinate();
        for (Lockfile.Artifact row : lock.artifacts()) {
            if (!row.scopes().contains(Scope.PLUGIN) || !pinnedBy.equals(row.pinnedBy())) continue;
            String sha = PluginDeclaration.normalizeSha256(row.checksum());
            if (sha.isEmpty()) continue;
            Path blob = cas.pathFor(sha);
            if (!Files.isRegularFile(blob)) {
                Coordinate coord = Coordinate.of(row.moduleGroup(), row.moduleArtifact(), row.version());
                var fetched = repos.tryFetchArtifact(coord, sha);
                if (fetched.isEmpty())
                    throw new IOException("plugin " + d.alias() + ": " + coord + " could not be fetched");
                Path got = fetched.get().fetched().cachePath();
                if (!sha.equals(cas.putFile(got).sha256())) {
                    throw new IOException("plugin " + d.alias() + ": " + coord + " does not hash to the lock's " + sha);
                }
            }
            out.add(blob);
        }
        if (out.isEmpty()) {
            throw new IOException("plugin " + d.alias() + ": "
                    + PluginSdkFloor.missing(d.coordinate(), PluginSdkFloor.version(manifest)));
        }
        return out;
    }

    /** The digest of a declared plugin's code: its jar and its SDK floor, by content. */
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
