// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.function.Consumer;
import java.util.regex.Pattern;
import java.util.regex.PatternSyntaxException;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;
import org.jspecify.annotations.Nullable;

/**
 * The GraalVM reachability-metadata repository for {@code jk native}: extract the locked release,
 * then match each locked {@code g:a:v} against its index as GraalVM's own build tools do ({@code
 * tested-versions}, then {@code default-for}, then {@code latest}). Failures yield an empty list — a missing repository degrades the image, it does
 * not fail the build.
 *
 * <h2>Store, not cache</h2>
 *
 * The extracted tree lives under the <strong>artifact store</strong> ({@code JK_STORE_DIR}), beside
 * {@code repos/} and the artifact CAS: a downloaded, version-addressed Maven artifact, not a
 * rebuildable action output. Nothing under the cache root may be something a nuke makes you
 * re-download.
 *
 * <h2>Version, not constant</h2>
 *
 * Which release is extracted comes from {@code jk-lock.toml}'s {@code [native]} pin, resolved from
 * {@code [java.native] metadata-repository} by {@code jk lock} — an input to {@code native-image} the
 * lock records and the user can choose.
 */
public final class ReachabilityMetadata {

    private static final String GROUP = "org.graalvm.buildtools";
    private static final String ARTIFACT = "graalvm-reachability-metadata";

    /** Store entry holding the extracted repositories, one subtree per locked release. */
    private static final String STORE_ENTRY = "native";

    private static final String REPOSITORY_DIR = "metadata-repository";

    private ReachabilityMetadata() {}

    /**
     * The configuration the repository holds for one module of the class path. {@code override}: it
     * stands in place of what the module's jar carries under {@code META-INF/native-image/}, so
     * native-image must be told to leave the jar's out ({@code --exclude-config}). Read together the
     * two disagree: Netty's HTTP/2 jar initializes all of {@code io.netty} at build time. {@code dir}
     * is null for an entry that only overrides and holds no files, as Netty's codecs have.
     */
    public record Config(
            String group, String artifact, @Nullable Path dir, boolean override) {}

    /** The directories of {@code configs} that hold files: {@code -H:ConfigurationFileDirectories}. */
    public static List<Path> dirs(List<Config> configs) {
        return configs.stream().map(Config::dir).filter(Objects::nonNull).toList();
    }

    /** The Maven coordinate of one repository release: the {@code repository} classifier zip. */
    public static Coordinate coordinate(String version) {
        return new Coordinate(GROUP, ARTIFACT, version, "repository", "zip");
    }

    /**
     * Where the release {@code pin} names unpacks: {@code
     * <store>/native/metadata-repository/<version>-<sha256>}. The digest is in the path, so a tree
     * unpacked from other bytes of the same version (another repository's) never answers for this
     * pin. A pin without a digest names no tree here: its zip is asked for each time.
     */
    public static Path repositoryRoot(Path storeRoot, Lockfile.NativeMetadata pin) {
        return repositoryRoot(storeRoot, pin.version(), pin.checksumHex());
    }

    private static Path repositoryRoot(Path storeRoot, String version, @Nullable String digest) {
        String name = digest == null ? version : version + "-" + digest.toLowerCase(Locale.ROOT);
        return storeRoot.resolve(STORE_ENTRY).resolve(REPOSITORY_DIR).resolve(name);
    }

    /**
     * Matched configurations for {@code artifacts} (the RUNTIME lock entries), extracting the
     * locked repository release on first use. Logs matches through {@code log}; returns an empty
     * list when {@code pin} is null (no module declares {@code [java.native]}, or the lock has no pin),
     * when the repository is unavailable (offline), or when nothing matches.
     */
    public static List<Config> configs(
            Path storeRoot,
            RepoGroup repos,
            Lockfile.@Nullable NativeMetadata pin,
            List<Lockfile.Artifact> artifacts,
            Consumer<String> log) {
        if (pin == null) {
            log.accept("building without reachability metadata: jk-lock.toml has no [native] metadata-repository;"
                    + " run jk lock");
            return List.of();
        }
        Path repoRoot;
        try {
            repoRoot = ensureExtracted(storeRoot, repos, pin);
        } catch (IOException e) {
            log.accept("building without reachability metadata: " + e.getMessage());
            return List.of();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return List.of();
        }

        return matched(repoRoot, artifacts, log);
    }

    /**
     * What {@link #configs} hands native-image, read without fetching or logging: empty
     * when {@code pin} is null, and absent when the pinned release is not extracted yet, where the
     * build would fetch it and match against content no read-only caller can see.
     */
    public static Optional<List<Config>> extractedConfigs(
            Path storeRoot, Lockfile.@Nullable NativeMetadata pin, List<Lockfile.Artifact> artifacts) {
        if (pin == null) return Optional.of(List.of());
        Path repoRoot = repositoryRoot(storeRoot, pin);
        if (pin.checksumHex() == null || !Files.isRegularFile(repoRoot.resolve(".complete"))) return Optional.empty();
        return Optional.of(matched(repoRoot, artifacts, msg -> {}));
    }

    private static List<Config> matched(Path repoRoot, List<Lockfile.Artifact> artifacts, Consumer<String> log) {
        List<Config> configs = new ArrayList<>();
        for (Lockfile.Artifact artifact : artifacts) {
            Config config = match(repoRoot, artifact.moduleGroup(), artifact.moduleArtifact(), artifact.version(), log);
            if (config != null) configs.add(config);
        }
        return List.copyOf(configs);
    }

    /**
     * The configuration for one coordinate, or null. An entry that lists the version as tested
     * wins, then the one whose {@code default-for} pattern the version matches; the {@code latest}
     * entry is the best-effort fallback.
     */
    private static @Nullable Config match(
            Path repoRoot, String group, String artifact, String version, Consumer<String> log) {
        Path artifactDir = repoRoot.resolve(group).resolve(artifact);
        Path index = artifactDir.resolve("index.json");
        if (!Files.isRegularFile(index)) return null;
        List<?> entries;
        try {
            Object parsed = MiniJson.parseRelaxed(Files.readString(index, StandardCharsets.UTF_8));
            if (!(parsed instanceof List<?> list)) return null;
            entries = list;
        } catch (IOException | RuntimeException e) {
            log.accept("reachability index unreadable for " + group + ":" + artifact + " — skipped");
            return null;
        }

        Map<?, ?> tested = null;
        Map<?, ?> defaultFor = null;
        Map<?, ?> latest = null;
        for (Object o : entries) {
            if (!(o instanceof Map<?, ?> entry) || !(entry.get("metadata-version") instanceof String)) continue;
            if (entry.get("tested-versions") instanceof List<?> versions && versions.contains(version)) {
                tested = entry;
                break;
            }
            if (defaultFor == null && entry.get("default-for") instanceof String p && matches(p, version)) {
                defaultFor = entry;
            }
            if (latest == null && Boolean.TRUE.equals(entry.get("latest"))) latest = entry;
        }
        Map<?, ?> entry = tested != null ? tested : defaultFor != null ? defaultFor : latest;
        if (entry == null) return null;
        String chosen = String.valueOf(entry.get("metadata-version"));
        boolean override = Boolean.TRUE.equals(entry.get("override"));
        Path dir = artifactDir.resolve(chosen);
        boolean files = Files.isDirectory(dir);
        if (!files && !override) return null;
        log.accept("reachability metadata: " + group + ":" + artifact + "@" + version + " → " + chosen
                + (tested == null && defaultFor == null ? " (latest, untested for this version)" : ""));
        return new Config(group, artifact, files ? dir : null, override);
    }

    /** Whether {@code version} matches the index's {@code default-for} pattern; one that does not parse matches nothing. */
    private static boolean matches(String pattern, String version) {
        try {
            return Pattern.matches(pattern, version);
        } catch (PatternSyntaxException e) {
            return false;
        }
    }

    public static Path ensureExtracted(Path storeRoot, RepoGroup repos, Lockfile.NativeMetadata pin)
            throws IOException, InterruptedException {
        String version = pin.version();
        String expected = pin.checksumHex();
        if (expected != null) {
            Path pinned = repositoryRoot(storeRoot, pin);
            if (Files.isRegularFile(pinned.resolve(".complete"))) return pinned;
        }

        Coordinate coord = coordinate(version);
        // The pinned fetch, so a stale local mirror is evicted rather than returned — the digest
        // check below would otherwise fail forever on a copy nothing ever replaces.
        Path zip = repos.tryFetchArtifact(coord, expected)
                .orElseThrow(() -> new IOException("cannot fetch " + coord))
                .fetched()
                .cachePath();
        // Verified here and not off the fetch's own sha: a repository that serves different
        // bytes than the lock pins passes its own sidecar check on the way in.
        String actual = Hashing.sha256Hex(zip);
        if (expected != null && !expected.equalsIgnoreCase(actual)) {
            throw new IOException("checksum mismatch for " + coord + ": jk-lock.toml pins sha256:" + expected
                    + " but the fetched zip is sha256:" + actual);
        }
        Path root = repositoryRoot(storeRoot, version, actual);
        Path marker = root.resolve(".complete");
        if (Files.isRegularFile(marker)) return root;

        Path tmp = Files.createTempDirectory(Files.createDirectories(root.getParent()), version + ".extract-");
        try {
            unpack(zip, tmp);
            Files.writeString(tmp.resolve(".complete"), version);
            AtomicWrites.publish(tmp, root);
        } catch (IOException e) {
            // Another build won the race (publish handles a non-atomic FS itself): fine if the
            // winner completed.
            if (!Files.isRegularFile(marker)) throw e;
        } finally {
            // Moved away when it was published; what a failure left is nobody's.
            PathUtil.deleteRecursively(tmp);
        }
        return root;
    }

    private static void unpack(Path zip, Path into) throws IOException {
        try (ZipInputStream in = new ZipInputStream(Files.newInputStream(zip))) {
            ZipEntry entry;
            while ((entry = in.getNextEntry()) != null) {
                Path target = into.resolve(entry.getName()).normalize();
                if (!target.startsWith(into)) continue; // zip-slip guard
                if (entry.isDirectory()) {
                    Files.createDirectories(target);
                } else {
                    Files.createDirectories(target.getParent());
                    // transferTo, NOT a try-with-resources copy — closing the entry stream
                    // would close the whole ZipInputStream after the first file.
                    try (var out = Files.newOutputStream(target)) {
                        in.transferTo(out);
                    }
                }
            }
        }
    }
}
