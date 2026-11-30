// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.config.ManifestOverlay;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.model.Scope;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.time.format.DateTimeParseException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.atomic.AtomicLong;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlInvalidTypeException;
import org.tomlj.TomlParseResult;

/**
 * Parses {@code jk-lock.toml} into a {@link Lockfile}. Strict: unknown top-level keys, missing required
 * keys, and unsupported schema versions are rejected.
 *
 * <p>The text is read through {@link LockRowParser} — the lock's own row grammar, one pass, one
 * object per value — and through tomlj only when some of it lies outside that grammar. Both
 * produce a {@link LockToml} the one reading below gives meaning to, so the answer is the same
 * whichever parsed it; the difference is that tomlj's parse tree costs hundreds of megabytes on
 * a megabyte lock and the row grammar's tables cost about the lock's own size.
 */
public final class LockfileReader {

    /** Every key the writer emits at the top level; anything else is a shape this jk does not read. */
    private static final Set<String> TOP_LEVEL_KEYS = Set.of(
            "artifact",
            "generated-by",
            "generated-by-build",
            "generated-by-build-time",
            "graal",
            "jdk",
            "jk-min",
            "kotlin",
            "manifests-sha256",
            "module",
            "native",
            "node",
            "plugin",
            "project-id",
            "resolution-algorithm",
            "scala",
            "schema",
            "sdk",
            "tool",
            "variants",
            "version");

    private LockfileReader() {}

    /**
     * Process-lifetime memo of {@link #read(Path)}: one entry per path, holding the size + mtime it
     * was parsed at (a rewrite re-parses and replaces).
     *
     * <p>Keyed by PATH, not (path, size, mtime): with the stamp in the key every {@code jk lock} /
     * {@code jk add} / {@code jk update} would strand the previous {@code Lockfile} — hundreds of
     * artifacts each — for the engine's lifetime.
     */
    private static final StampedMemo<Path, StampedMemo.FileStamp, Lockfile> READ_CACHE = StampedMemo.bounded(64);

    /** Test seam: drop the per-process read memo so freshly-written files re-parse. */
    public static void clearCache() {
        READ_CACHE.clear();
        PARSES.set(0);
    }

    /** Drop {@code file}'s parsed lock, so its next read parses what was just written; other locks keep theirs. */
    public static void forget(Path file) {
        READ_CACHE.forget(file.toAbsolutePath().normalize());
    }

    private static final AtomicLong PARSES = new AtomicLong();

    /** Test seam: lock texts parsed since the last {@link #clearCache()}. */
    public static long parses() {
        return PARSES.get();
    }

    /**
     * The lock at {@code file}: the text a bound {@link ManifestOverlay} holds for it (the jkd pack
     * host hands its guard the lock's facts in this format, the file on disk being jkd's), else the
     * file.
     */
    public static Lockfile read(Path file) throws IOException {
        Path key = file.toAbsolutePath().normalize();
        String overlaid = ManifestOverlay.text(key);
        if (overlaid != null) return overlaid(overlaid, key);
        StampedMemo.FileStamp stamp = StampedMemo.FileStamp.of(key);
        if (stamp == null) {
            // Absent or unreadable: let the read below produce the caller's IOException, as before.
            return parse(file);
        }
        try {
            return READ_CACHE.get(key, stamp, () -> {
                try {
                    return parse(file);
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            });
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    /** The last overlay text parsed and its lock: a guard reads one lock many times in a run. */
    private static volatile Map.@Nullable Entry<String, Lockfile> lastOverlaid;

    private static Lockfile overlaid(String text, Path file) {
        Map.@Nullable Entry<String, Lockfile> last = lastOverlaid;
        if (last != null && last.getKey().equals(text)) return last.getValue();
        Lockfile parsed = parse(text, file.toString());
        lastOverlaid = Map.entry(text, parsed);
        return parsed;
    }

    /**
     * Read the whole file, then parse: the handle is open only for the read, so a concurrent
     * {@code AtomicWrites.replace} on Windows is not blocked by {@code Toml.parse(Path)} holding the
     * target open.
     */
    private static Lockfile parse(Path file) throws IOException {
        return parse(Files.readString(file), file.toString());
    }

    public static Lockfile parse(String content) {
        return parse(content, "<string>");
    }

    /** The row grammar first; tomlj's grammar and diagnostics for whatever lies outside it. */
    private static Lockfile parse(String content, String origin) {
        PARSES.incrementAndGet();
        try {
            return readRows(content, origin);
        } catch (LockRowParser.Unrecognised outsideTheRowGrammar) {
            return readToml(content, origin);
        }
    }

    /** Test seam: the row-grammar reading alone; {@link LockRowParser.Unrecognised} when it does not apply. */
    static Lockfile readRows(String content, String origin) {
        return read(LockRowParser.parse(content), origin);
    }

    /** Test seam: the tomlj reading alone. */
    static Lockfile readToml(String content, String origin) {
        TomlParseResult result = Toml.parse(content);
        if (result.hasErrors()) {
            throw new IllegalArgumentException("jk-lock.toml parse error in " + origin + ": "
                    + result.errors().getFirst().getMessage());
        }
        try {
            return read(new TomljLockToml(result), origin);
        } catch (TomlInvalidTypeException e) {
            // A key holding the wrong TOML type is the same class of defect as a missing one.
            throw new IllegalArgumentException("jk-lock.toml in " + origin + ": " + e.getMessage(), e);
        }
    }

    private static Lockfile read(LockToml result, String origin) {
        Long lockVersionLong = result.getLong("version");
        if (lockVersionLong == null) {
            throw new IllegalArgumentException("jk-lock.toml is missing required key `version`");
        }
        int lockVersion = lockVersionLong.intValue();
        String writer = newerWriter(result);
        if (lockVersion != Lockfile.CURRENT_VERSION) {
            throw new IllegalArgumentException("jk-lock.toml schema version "
                    + lockVersion
                    + " is not supported (this JumpKick reads v"
                    + Lockfile.CURRENT_VERSION
                    + "); " + remedy(writer));
        }
        Set<String> unknown = new TreeSet<>(result.keySet());
        unknown.removeAll(TOP_LEVEL_KEYS);
        if (!unknown.isEmpty()) {
            throw new IllegalArgumentException(
                    "jk-lock.toml in " + origin + " has unknown top-level key(s) " + unknown + "; " + remedy(writer));
        }
        String generatedBy = requireString(result, "generated-by");
        String resolutionAlgorithm = requireString(result, "resolution-algorithm");
        // Toolchain pins live in [jdk] / [graal] tables (not the deleted top-level jdk = string).
        JdkPin jdk = toPin(tableOrFail(result, "jdk", origin), "jdk", JdkPin::new);
        GraalPin graal = toPin(tableOrFail(result, "graal", origin), "graal", GraalPin::new);
        // The jk floor: minimum jk able to run this lock. It never blocks a newer jk. Distinct from [jdk].
        String jkMin = result.getString("jk-min");
        if (jkMin != null && jkMin.isBlank()) jkMin = null;
        String kotlin = result.getString("kotlin"); // optional, resolved Kotlin compiler version
        String scala = result.getString("scala"); // optional, resolved Scala 3 compiler version

        List<Lockfile.Artifact> artifacts = new ArrayList<>();
        LockToml.Array artifactArray = result.getArray("artifact");
        if (artifactArray != null) {
            for (int i = 0; i < artifactArray.size(); i++) {
                artifacts.add(toArtifact(artifactArray.getTable(i)));
            }
        }

        List<Lockfile.PluginEntry> plugins = readPlugins(result);

        List<Lockfile.SdkEntry> sdk = new ArrayList<>();
        LockToml.Array sdkArray = result.getArray("sdk");
        if (sdkArray != null) {
            for (int i = 0; i < sdkArray.size(); i++) {
                LockToml t = sdkArray.getTable(i);
                String component = t.getString("component");
                String revision = t.getString("revision");
                if (component == null || revision == null) continue;
                sdk.add(new Lockfile.SdkEntry(component, revision));
            }
        }

        List<ModuleEntry> modules = new ArrayList<>();
        LockToml.Array moduleArray = result.getArray("module");
        if (moduleArray != null) {
            for (int i = 0; i < moduleArray.size(); i++) {
                LockToml t = moduleArray.getTable(i);
                String path = t.getString("path");
                String group = t.getString("group");
                String name = t.getString("name");
                String ver = t.getString("version");
                if (path == null || group == null || name == null || ver == null) continue;
                Integer java = null;
                if (t.contains("java")) {
                    Object raw = t.get("java");
                    if (raw instanceof Long l) java = l.intValue();
                    else if (raw instanceof Integer n) java = n;
                }
                LockToml m2Table = t.getTable("m2");
                Boolean m2 =
                        m2Table != null && m2Table.contains("integration") ? m2Table.getBoolean("integration") : null;
                LockToml installTable = t.getTable("install");
                InstallDestination installDestination = installTable == null
                        ? null
                        : InstallDestination.parse(installTable.getString(InstallDestination.KEY))
                                .orElse(null);
                modules.add(new ModuleEntry(
                        path,
                        group,
                        name,
                        ver,
                        java,
                        t.getString("kotlin"),
                        t.getString("groovy"),
                        t.getString("scala"),
                        t.getString("description"),
                        t.getString("sources"),
                        m2,
                        installDestination));
            }
        }
        String manifestsSha = result.getString("manifests-sha256"); // optional, additive v1
        if (manifestsSha != null && manifestsSha.isBlank()) manifestsSha = null;
        String projectId = result.getString("project-id"); // optional durable identity
        if (projectId != null && projectId.isBlank()) projectId = null;
        if (projectId != null && !ProjectIds.isValid(projectId)) {
            throw new IllegalArgumentException("jk-lock.toml in " + origin + ": `project-id` is not a valid id");
        }
        return new Lockfile(
                lockVersion,
                generatedBy,
                resolutionAlgorithm,
                jdk,
                graal,
                kotlin,
                scala,
                artifacts,
                plugins,
                sdk,
                modules,
                jkMin,
                manifestsSha,
                projectId,
                toNativeMetadata(tableOrFail(result, "native", origin)),
                toWriterBuild(result),
                toNodePin(tableOrFail(result, "node", origin)),
                readTools(result),
                SchemaEntry.read(result),
                toVariants(tableOrFail(result, "variants", origin)));
    }

    /** The keys a {@code [variants]} table holds; anything else is refused. */
    private static final Set<String> VARIANTS_KEYS = Set.of("jdk", "jdk-lowest", "jdk-highest");

    /**
     * The {@code [variants]} table, or null when the lock has none. An absent bound is no bound; a
     * table without its {@code jdk} is refused.
     */
    private static Lockfile.@Nullable VariantJdk toVariants(@Nullable LockToml table) {
        if (table == null) return null;
        Set<String> unknown = new TreeSet<>(table.keySet());
        unknown.removeAll(VARIANTS_KEYS);
        if (!unknown.isEmpty()) {
            throw new IllegalArgumentException(
                    "[variants] has unknown key(s) " + unknown + " — re-run `jk lock` to rewrite it");
        }
        Long jdk = table.getLong("jdk");
        if (jdk == null || jdk <= 0) throw new IllegalArgumentException("[variants] names no jdk — re-run `jk lock`");
        Long lowest = table.getLong("jdk-lowest");
        Long highest = table.getLong("jdk-highest");
        return new Lockfile.VariantJdk(
                jdk.intValue(),
                lowest == null ? 0 : lowest.intValue(),
                highest == null ? Integer.MAX_VALUE : highest.intValue());
    }

    /**
     * The writer's build from {@code generated-by-build} and {@code generated-by-build-time}, or
     * null when the lock carries none. A time that does not parse is dropped, not fatal: the id
     * still says which build wrote the lock, only the order between builds is lost.
     */
    static @Nullable WriterBuild toWriterBuild(LockToml result) {
        String id = result.getString("generated-by-build");
        if (id == null || id.isBlank()) return null;
        String time = result.getString("generated-by-build-time");
        Instant at = null;
        if (time != null && !time.isBlank()) {
            try {
                at = Instant.parse(time.trim());
            } catch (DateTimeParseException notAnInstant) {
                at = null;
            }
        }
        return new WriterBuild(id.trim(), at);
    }

    /**
     * The table at {@code key}, or null when absent. A present non-table value (e.g. a lock written
     * by the pre-{@code [jdk]} format's top-level {@code jdk = "<id>"} string) is the reader's
     * normal clean diagnostic — not an unchecked {@code TomlInvalidTypeException} escaping to
     * callers that only catch {@code IOException}.
     */
    private static @Nullable LockToml tableOrFail(LockToml result, String key, String origin) {
        if (result.isTable(key)) return result.getTable(key);
        if (result.contains(key)) {
            throw new IllegalArgumentException("jk-lock.toml in " + origin + ": `" + key + "` must be a [" + key
                    + "] table — re-run `jk lock` to rewrite this lockfile");
        }
        return null;
    }

    /** A {@code [jdk]}/{@code [graal]} pin, or null when absent. Both fields required when present. */
    /**
     * One {@code [jdk]} / {@code [graal]} table. The pre-{@code suggested-*} shape (a bare
     * {@code vendor} + {@code version} pair) said nothing about whether it bound a later build, so
     * it cannot be read either way without guessing — it is rejected, and {@code jk lock} restates
     * it honestly.
     */
    private static <T> @Nullable T toPin(@Nullable LockToml table, String section, Pins<T> factory) {
        if (table == null) return null;
        if (table.contains("vendor") || table.contains("version")) {
            throw new IllegalArgumentException("[" + section + "] uses an old format; re-run `jk lock`");
        }
        T pin = factory.of(
                ToolchainPin.blankToEmpty(table.getString("suggested-vendor")),
                ToolchainPin.blankToEmpty(table.getString("suggested-version")),
                ToolchainPin.blankToEmpty(table.getString("required-vendor")),
                ToolchainPin.blankToEmpty(table.getString("required-version")));
        if (((ToolchainPin) pin).isEmpty()) {
            throw new IllegalArgumentException("[" + section + "] names no vendor or version — omit the table instead");
        }
        return pin;
    }

    /** The four-argument constructor shared by {@link JdkPin} and {@link GraalPin}. */
    private interface Pins<T> {
        T of(String suggestedVendor, String suggestedVersion, String requiredVendor, String requiredVersion);
    }

    /**
     * The {@code [native]} pin, or null when the lock predates it or no module declares {@code
     * [native]}. A table with no {@code metadata-repository} is the same as no table: there is
     * nothing to extract without a version, and the checksum alone pins nothing.
     */
    private static Lockfile.@Nullable NativeMetadata toNativeMetadata(@Nullable LockToml table) {
        if (table == null) return null;
        String version = table.getString("metadata-repository");
        if (version == null || version.isBlank()) return null;
        String checksum = table.getString("checksum");
        return new Lockfile.NativeMetadata(version, checksum == null || checksum.isBlank() ? null : checksum);
    }

    /** The keys a {@code [node]} table holds; anything else is refused. */
    private static final Set<String> NODE_KEYS = Set.of("version", "npm", "package-manager", "sha256");

    /** The {@code [node]} pin, or null when the lock has none. */
    private static @Nullable NodePin toNodePin(@Nullable LockToml table) {
        if (table == null) return null;
        Set<String> unknown = new TreeSet<>(table.keySet());
        unknown.removeAll(NODE_KEYS);
        if (!unknown.isEmpty()) {
            throw new IllegalArgumentException(
                    "[node] has unknown key(s) " + unknown + " — re-run `jk lock` to rewrite it");
        }
        String version = table.getString("version");
        if (version == null || version.isBlank()) {
            throw new IllegalArgumentException("[node] names no version — re-run `jk lock`");
        }
        Map<String, String> shas = new TreeMap<>();
        LockToml sha256 = table.getTable("sha256");
        if (sha256 != null) {
            for (String platform : sha256.keySet()) {
                String hex = sha256.getString(platform);
                if (hex != null && !hex.isBlank()) shas.put(platform, hex.trim());
            }
        }
        return new NodePin(version.trim(), table.getString("npm"), table.getString("package-manager"), shas);
    }

    private static Lockfile.Artifact toArtifact(LockToml table) {
        String name = requireRowString(table, "artifact", "name");
        String version = requireRowString(table, "artifact", "version");
        String source = requireRowString(table, "artifact", "source");
        String checksum = table.getString("checksum");
        String path = table.getString("path");
        String pinnedBy = table.getString("pinned-by"); // optional

        List<Scope> scopes = new ArrayList<>();
        LockToml.Array scopesArray = table.getArray("scopes");
        if (scopesArray != null) {
            for (int i = 0; i < scopesArray.size(); i++) {
                // fromCanonical, not valueOf: hyphenated scopes ("test-dev") don't
                // uppercase into enum constant names.
                scopes.add(Scope.fromCanonical(scopesArray.getString(i)));
            }
        }
        if (scopes.isEmpty()) {
            // v4 compatibility: untagged packages default to MAIN.
            scopes.add(Scope.MAIN);
        }

        List<String> deps = new ArrayList<>();
        LockToml.Array depsArray = table.getArray("deps");
        if (depsArray != null) {
            for (int i = 0; i < depsArray.size(); i++) {
                String edge = depsArray.getString(i);
                if (edge.indexOf(' ') >= 0) {
                    throw new IllegalArgumentException("[[artifact]] " + name + " has a deps entry `" + edge
                            + "` that is not `module@version`; run `jk lock` to rewrite the lock");
                }
                deps.add(edge);
            }
        }

        Lockfile.Artifact.GitInfo git = null;
        String gitUrl = table.getString("git");
        if (gitUrl != null) {
            git = new Lockfile.Artifact.GitInfo(
                    gitUrl, requireRowString(table, "artifact", "rev"), table.getString("ref"));
        }
        String sourcesChecksum = table.getString("sources"); // optional
        List<String> excludedBy = new ArrayList<>();
        LockToml.Array excludedArray = table.getArray("excluded-by");
        if (excludedArray != null) {
            for (int i = 0; i < excludedArray.size(); i++) excludedBy.add(excludedArray.getString(i));
        }
        List<String> members = new ArrayList<>();
        LockToml.Array membersArray = table.getArray("members");
        if (membersArray != null) {
            for (int i = 0; i < membersArray.size(); i++) members.add(membersArray.getString(i));
        }
        List<String> licenses = null;
        LockToml.Array licensesArray = table.getArray("licenses");
        if (licensesArray != null) {
            licenses = new ArrayList<>();
            for (int i = 0; i < licensesArray.size(); i++) licenses.add(licensesArray.getString(i));
        }
        List<String> addedBy = new ArrayList<>();
        LockToml.Array addedArray = table.getArray("added-by");
        if (addedArray != null) {
            for (int i = 0; i < addedArray.size(); i++) addedBy.add(addedArray.getString(i));
        }
        return new Lockfile.Artifact(
                name,
                version,
                source,
                checksum,
                path,
                scopes,
                deps,
                pinnedBy,
                git,
                sourcesChecksum,
                excludedBy,
                members,
                licenses,
                addedBy);
    }

    /**
     * The version in {@code generated-by} when it is ahead of this jk, else null. A lock this jk
     * cannot read was written either by a newer jk — the format moved on — or by hand; the writer's
     * version tells the two apart, and the remedy differs.
     */
    static @Nullable String newerWriter(LockToml result) {
        String generatedBy = result.getString("generated-by");
        if (generatedBy == null) return null;
        String version = generatedBy.trim();
        if (version.startsWith("jk ")) version = version.substring(3).trim();
        if (version.isEmpty()) return null;
        try {
            return Versions.compare(version, JkVersion.VERSION) > 0 ? version : null;
        } catch (RuntimeException notAVersion) {
            return null;
        }
    }

    /**
     * What to do about a lock this jk cannot read. Written by a newer jk, the answer is a newer
     * reader: re-locking with this one would restate the lock in the old format and hand the
     * newer tree an older lock. Written by anything else, the lock is malformed and a re-lock
     * restates it.
     */
    static String remedy(@Nullable String newerWriter) {
        if (newerWriter == null) return "re-run `jk lock` to restate it";
        return "written by JumpKick " + newerWriter + " and this is JumpKick " + JkVersion.VERSION
                + "; upgrade JumpKick, do not re-lock";
    }

    private static String requireString(LockToml result, String key) {
        String value = result.getString(key);
        if (value == null) {
            throw new IllegalArgumentException("jk-lock.toml is missing required key `" + key + "`");
        }
        return value;
    }

    /**
     * The {@code [[plugin]]} rows: each pinned by a jar {@code checksum}, by a workspace module
     * {@code path}, or by version alone (a first-party plugin at a pre-release version); a fetched
     * row also names its {@code source}.
     */
    private static List<Lockfile.PluginEntry> readPlugins(LockToml result) {
        List<Lockfile.PluginEntry> plugins = new ArrayList<>();
        LockToml.Array pluginArray = result.getArray("plugin");
        if (pluginArray == null) return plugins;
        for (int i = 0; i < pluginArray.size(); i++) {
            LockToml t = pluginArray.getTable(i);
            String coord = requireRowString(t, "plugin", "coordinate");
            String ver = requireRowString(t, "plugin", "version");
            String chk = t.getString("checksum");
            String path = t.getString("path");
            if (chk != null && path != null) {
                throw new IllegalArgumentException(
                        "[[plugin]] " + coord + " sets both `checksum` and `path`; keep one");
            }
            plugins.add(new Lockfile.PluginEntry(coord, ver, chk, path, t.getString("source")));
        }
        return plugins;
    }

    /**
     * The {@code [[tool]]} rows: an artifact's one digest for every host, or one per platform under
     * {@code sha256}; a URL's digest; a closure, a tool's or one a plugin resolved.
     */
    private static List<ToolEntry> readTools(LockToml result) {
        List<ToolEntry> tools = new ArrayList<>();
        LockToml.Array array = result.getArray("tool");
        if (array == null) return tools;
        for (int i = 0; i < array.size(); i++) {
            LockToml t = array.getTable(i);
            String resolvedBy = t.getString("resolved-by");
            if (resolvedBy != null) {
                tools.add(new ToolEntry(
                        null,
                        null,
                        ToolEntry.RESOLVED,
                        null,
                        null,
                        Map.of(),
                        null,
                        List.of(),
                        null,
                        stringList(t, "files"),
                        resolvedBy,
                        requireRowString(t, "tool", "inputs"),
                        t.getString("module"),
                        requireRowString(t, "tool", "plugin")));
                continue;
            }
            String url = t.getString("url");
            if (url != null) {
                tools.add(new ToolEntry(
                        null,
                        null,
                        ToolEntry.FILE,
                        null,
                        requireRowString(t, "tool", "checksum"),
                        Map.of(),
                        url,
                        List.of(),
                        null,
                        List.of()));
                continue;
            }
            String coord = requireRowString(t, "tool", "coordinate");
            String ver = requireRowString(t, "tool", "version");
            String type = t.getString("type");
            Map<String, String> shas = new TreeMap<>();
            LockToml sha256 = t.getTable("sha256");
            if (sha256 != null) {
                for (String classifier : sha256.keySet()) {
                    String hex = sha256.getString(classifier);
                    if (hex != null && !hex.isBlank()) shas.put(classifier, hex.trim());
                }
            }
            tools.add(new ToolEntry(
                    coord,
                    ver,
                    type == null ? "jar" : type,
                    t.getString("classifier"),
                    t.getString("checksum"),
                    shas,
                    null,
                    stringList(t, "with"),
                    t.getString("managed-by"),
                    stringList(t, "closure")));
        }
        return tools;
    }

    /** The string array under {@code key}, or empty. */
    private static List<String> stringList(LockToml table, String key) {
        List<String> out = new ArrayList<>();
        LockToml.Array array = table.getArray(key);
        if (array == null) return out;
        for (int i = 0; i < array.size(); i++) out.add(array.getString(i));
        return out;
    }

    /** {@code key} of one row of the array table {@code array} ({@code artifact}, {@code plugin}, {@code tool}). */
    private static String requireRowString(LockToml table, String array, String key) {
        String value = table.getString(key);
        if (value == null) {
            throw new IllegalArgumentException("[[" + array + "]] is missing required key `" + key + "`");
        }
        return value;
    }
}
