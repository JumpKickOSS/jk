// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.host.Platform;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * What {@code jk-lock.toml} pins for one module: the rows of its graph, its plugins and tools, and
 * the versions of its compilers. The file holds every member's ({@link LockSection}).
 */
public record Lockfile(
        /** The resolved Kotlin compiler version; null when the module compiles no Kotlin. */
        @Nullable String kotlin,
        /** The resolved Scala 3 compiler version; null when the module compiles no Scala. */
        @Nullable String scala,
        List<Artifact> artifacts,
        List<PluginEntry> plugins,
        /** The tools plugins and compilers load, pinned by digest ({@link ToolEntry}). */
        List<ToolEntry> tools,
        /** Resolved {@code [native] metadata-repository} pin; null when the module builds no native image. */
        @Nullable NativeMetadata nativeMetadata,
        /** The build JDK the Gradle variants were chosen for; null when the module declares {@code java} or none depended on it. */
        @Nullable VariantJdk variants,
        /** The platforms ({@code darwin-arm64}) the rows were resolved for, sorted. */
        List<String> platforms,
        /** What a build on some of {@link #platforms} needs and no repository published. */
        List<Unpublished> unpublished) {

    /** A lock that pins nothing. */
    public static final Lockfile EMPTY = new Lockfile(List.of());

    /**
     * The feature version of the JDK the build ran on when the lock chose its Gradle variants for
     * it, the module declaring no {@code java}, and the JDKs from {@code lowest} to {@code highest}
     * (both inclusive) that choose the same ones. {@code 0} below and {@link Integer#MAX_VALUE}
     * above stand for no bound.
     */
    public record VariantJdk(int jdk, int lowest, int highest) {}

    /**
     * An artifact no repository published when the lock was made, which has no row: a build on one
     * of {@code platforms} lacks it. {@code name} is spelled as a row's; where the classifier has no
     * value on those platforms it ends in the expression the POM writes ({@code ${javafx.platform}}).
     *
     * @param neededBy the rows' names whose dependency it is there
     */
    public record Unpublished(String name, String version, List<String> platforms, List<String> neededBy) {
        public Unpublished {
            Objects.requireNonNull(name, "name");
            Objects.requireNonNull(version, "version");
            platforms = platforms.stream().sorted().distinct().toList();
            neededBy = neededBy.stream().sorted().distinct().toList();
        }
    }

    /**
     * The GraalVM reachability-metadata repository release a native build reads, resolved from
     * {@code [native] metadata-repository} at lock time.
     *
     * <p>Not an artifact row: it is on no classpath and in no scope, and the graph the rows describe
     * is the one the solver produced. It is an input to {@code native-image} all the same — the
     * repository decides which third-party reflection config the image keeps — so leaving it unpinned
     * made two machines on the same lock produce different binaries. Version plus the zip's digest
     * is everything needed to materialize it offline.
     */
    public record NativeMetadata(String version, @Nullable String checksum) {
        public NativeMetadata {
            Objects.requireNonNull(version, "version");
        }

        /** Raw hex SHA-256 of the repository zip (strips a {@code "sha256:"} prefix), or null. */
        public @Nullable String checksumHex() {
            if (checksum == null) return null;
            return checksum.startsWith("sha256:") ? checksum.substring(7) : checksum;
        }
    }

    public Lockfile {
        artifacts = List.copyOf(artifacts);
        plugins = List.copyOf(plugins);
        tools = List.copyOf(tools);
        platforms = platforms.stream().sorted().distinct().toList();
        unpublished = List.copyOf(unpublished);
    }

    /** A lock of artifact rows alone, made for no platform. */
    public Lockfile(List<Artifact> artifacts) {
        this(null, null, artifacts, List.of(), List.of(), null, null, List.of(), List.of());
    }

    /** This lock with {@code artifacts} in place of its rows. */
    public Lockfile withArtifacts(List<Artifact> artifacts) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** This lock with the resolved reachability-metadata repository pin. */
    public Lockfile withNativeMetadata(@Nullable NativeMetadata nativeMetadata) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** This lock with the build JDK its Gradle variants were chosen for (null clears it). */
    public Lockfile withVariants(@Nullable VariantJdk variants) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** This lock with the resolved Kotlin compiler version. */
    public Lockfile withKotlin(@Nullable String kotlin) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** This lock with the resolved Scala 3 compiler version. */
    public Lockfile withScala(@Nullable String scala) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** This lock with {@code plugins} in place of its plugin rows. */
    public Lockfile withPlugins(List<PluginEntry> plugins) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** This lock with {@code tools} in place of its tool rows. */
    public Lockfile withTools(List<ToolEntry> tools) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** {@link #platforms} as platforms; every one there is for a lock that names none. */
    public List<Platform> lockPlatforms() {
        return platforms.isEmpty()
                ? Platform.ALL
                : platforms.stream().map(Platform::parse).toList();
    }

    /**
     * Whether {@code closure}, kept from this lock, is whole in one made for {@code platforms}: it
     * holds no jar of its own per platform, or this lock was made for them too.
     */
    public boolean closureServes(Collection<ClosureJar> closure, List<Platform> platforms) {
        return closure.stream().allMatch(jar -> jar.platforms().isEmpty())
                || lockPlatforms().containsAll(platforms);
    }

    /** This lock made for {@code platforms}, those in {@code unpublished} lacking what it names. */
    public Lockfile withPlatforms(List<String> platforms, List<Unpublished> unpublished) {
        return new Lockfile(kotlin, scala, artifacts, plugins, tools, nativeMetadata, variants, platforms, unpublished);
    }

    /** The {@code tool} row that pins {@code coord}'s bytes, or null when none does. */
    public @Nullable ToolEntry toolRow(Coordinate coord) {
        for (ToolEntry row : tools) {
            if (row.pins(coord)) return row;
        }
        return null;
    }

    /**
     * This lock, one held for a whole workspace, as the member at {@code memberPath} reads it: for
     * every coordinate a partition row lists the member on, that row alone; for every other
     * coordinate, the workspace's plain row alone. See {@link MemberRows}. Its rows are the member's
     * own and name no member.
     */
    public Lockfile forMember(String memberPath) {
        if (artifacts.stream().noneMatch(Artifact::isPartition)) return this;
        return withArtifacts(MemberRows.narrow(artifacts, memberPath).stream()
                .map(row -> row.isPartition() ? row.withMembers(List.of()) : row)
                .toList());
    }

    /** This lock with the rows a build for {@code platform} takes ({@link Artifact#takenOn}). */
    public Lockfile takenOn(@Nullable String platform) {
        return artifacts.stream().allMatch(row -> row.takenOn(platform))
                ? this
                : withArtifacts(
                        artifacts.stream().filter(row -> row.takenOn(platform)).toList());
    }

    /**
     * The rows of one class path, a package to a row: the only way to look a package up by its name,
     * since the lock may hold it at one version for main, another for the tests and another for the
     * annotation processors ({@link LockView}). A lock that still holds several members' rows is
     * narrowed to one of them first.
     *
     * @param classPath the scopes whose rows are on it: {@link LockView#MAIN}, {@link LockView#TEST},
     *     {@link LockView#PROCESSOR}, or a narrower set
     * @throws IllegalStateException when rows are a member's own and no member was named
     */
    public LockView on(Set<Scope> classPath) {
        for (Artifact row : artifacts) {
            if (row.isPartition()) {
                throw new IllegalStateException("the lock row of " + row.displayCoord() + " is of "
                        + String.join(", ", row.members()) + ": name the member (Lockfile.forMember)");
            }
        }
        return new LockView(artifacts, classPath);
    }

    /**
     * The platform BOMs this lock resolved: {@code group:artifact} → the version that pinned a
     * managed artifact, read off the {@code pinned-by} rows. A BOM that manages nothing here is
     * absent, and so is a row a {@code [managed-dependencies]} entry pinned ({@code jk.toml:<handle>}),
     * which names no BOM.
     */
    public Map<String, String> platformPins() {
        Map<String, String> out = new LinkedHashMap<>();
        for (Artifact a : artifacts) {
            String by = a.pinnedBy();
            if (by == null) continue;
            int colon = by.lastIndexOf(':');
            if (colon <= 0 || colon == by.length() - 1 || by.indexOf(':') == colon) continue;
            out.putIfAbsent(by.substring(0, colon), by.substring(colon + 1));
        }
        return out;
    }

    /**
     * What a plugin's tools are versioned by: every {@code group:artifact} on {@code classPath}, and
     * this lock's {@link #platformPins}, each with its version.
     */
    public Map<String, String> versionPins(Set<Scope> classPath) {
        Map<String, String> out = platformPins();
        for (Artifact a : on(classPath).rows()) {
            out.putIfAbsent(a.moduleGroup() + ":" + a.moduleArtifact(), a.version());
        }
        return out;
    }

    /**
     * One {@code plugin} row: Maven {@code group:name}, version, and {@link #checksum}
     * ({@code sha256:<hex>}, the bytes the plugin or rule pack must have). {@link #source} names
     * where a fetched row's bytes came from, in the {@code <name>+<url>} form an {@code artifact}
     * row's source takes; a jar a manifest names by its path has none.
     *
     * <p>A third-party plugin's row also carries its {@link #closure}: every other jar its fork runs
     * on (its POM's runtime closure for a coordinate pin, the plugin SDK it compiled against for a
     * path pin), one {@code <jar> sha256:<hex>} line each ({@link ClosureJar}), in classpath order. The fork's classpath is the plugin's jar and these files, each fetched and
     * loaded only at the bytes the line pins; none of them is a row of the module's own graph.
     */
    public record PluginEntry(
            String coordinate,
            String version,
            String checksum,
            @Nullable String source,
            List<String> closure) {
        public PluginEntry {
            Objects.requireNonNull(coordinate, "coordinate");
            Objects.requireNonNull(version, "version");
            Objects.requireNonNull(checksum, "checksum");
            closure = List.copyOf(closure);
            for (String file : closure) closureFile(coordinate, file);
        }

        /** The closure line for {@code file} at {@code sha256Hex}. */
        public static String closureLine(ClosureJar file, String sha256Hex) {
            return file + " sha256:" + sha256Hex;
        }

        /** The {@link #closure} as jars, each to the hex digest it pins, in classpath order. */
        public Map<ClosureJar, String> closureFiles() {
            Map<ClosureJar, String> out = new LinkedHashMap<>();
            for (String file : closure) {
                Map.Entry<ClosureJar, String> e = closureFile(coordinate, file);
                out.put(e.getKey(), e.getValue());
            }
            return out;
        }

        /**
         * One closure line read: its jar and digest. Anything else is refused where the lock
         * is read: a digest names a file in the store, so it is never a path or a partial digest.
         */
        private static Map.Entry<ClosureJar, String> closureFile(String plugin, String line) {
            int at = line.indexOf(" sha256:");
            String hex = at < 0 ? "" : line.substring(at + " sha256:".length());
            if (at <= 0
                    || hex.length() != 64
                    || !hex.chars().allMatch(c -> (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
                throw new IllegalArgumentException("plugin " + plugin + " closure line `" + line
                        + "` is not `group:artifact:version sha256:<64 hex>`");
            }
            ClosureJar jar;
            try {
                jar = ClosureJar.parse(line.substring(0, at));
            } catch (RuntimeException e) {
                throw new IllegalArgumentException(
                        "plugin " + plugin + " closure line `" + line + "`: " + e.getMessage(), e);
            }
            return Map.entry(jar, hex);
        }

        /** A jar fetched from the repository {@code source} names, pinned to its bytes. */
        public static PluginEntry fetched(String coordinate, String version, String checksum, String source) {
            return new PluginEntry(coordinate, version, checksum, source, List.of());
        }

        /** Raw hex SHA-256 (strips a {@code "sha256:"} prefix). */
        public String sha256Hex() {
            return checksum.startsWith("sha256:") ? checksum.substring(7) : checksum;
        }
    }

    /**
     * Separates the pruned coordinate from the exclusion that pruned it inside an {@code
     * excluded-by} line: {@code "g:a <- jk.toml:widgets"}.
     */
    public static final String EXCLUSION_ORIGIN_SEPARATOR = " <- ";

    public record Artifact(
            String name,
            String version,
            String source,
            @Nullable String checksum,
            /**
             * The row's real file name when it is not the default jar: an AAR's ({@code a-1.0.aar}),
             * the jar its Gradle module file names in place of it ({@code a-1.0-plain.jar}),
             * or — for a row that pins no checksum because no jar exists for it — the POM or Gradle
             * module file the row stands for ({@code a-1.0.pom}, {@code a-1.0.module}). See {@link
             * #pomOnly}.
             */
            @Nullable String path,
            List<Scope> scopes,
            List<String> deps,
            @Nullable String pinnedBy,
            /**
             * The edges an exclusion pruned from this row's POM, one {@code group:artifact <- origin}
             * line each ({@code jk.toml:<handle>} for a manifest exclusion, {@code g:a@version} for a
             * POM's); the coordinate may still sit in the lock through another path.
             */
            List<String> excludedBy,
            /**
             * The workspace members whose classpath reads this row instead of the coordinate's plain
             * row, by member path; empty for the workspace's own row, and always in a member's own
             * lock. See {@link Lockfile#forMember}.
             */
            List<String> members,
            /**
             * The licences the artifact's POM declares (its parent's when it declares none), as SPDX
             * ids where the name or URL maps to one and as written otherwise; empty when the POM
             * declares none, {@code null} when not recorded (a row with no POM).
             */
            @Nullable List<String> licenses,
            /**
             * Why a row no POM edge asks for is in the lock: one line per conditional dependency that
             * brought it in, {@code group:artifact} of the artifact declaring it, then {@code when}
             * and the artifacts whose presence the dependency's own descriptor requires ({@code
             * io.quarkus:quarkus-rest when io.quarkus:quarkus-kotlin}). The declaring row lists it
             * under {@code deps}.
             */
            List<String> addedBy,
            /**
             * The platforms ({@code darwin-arm64}) whose build takes this row, sorted, for a row only
             * edges whose classifier names the platform reach (OpenJFX's {@code mac-aarch64} jar);
             * empty for a row every platform takes. A classpath walk on another platform passes over
             * it.
             */
            List<String> platforms) {

        public Artifact {
            Objects.requireNonNull(name, "name");
            Objects.requireNonNull(version, "version");
            Objects.requireNonNull(source, "source");
            Objects.requireNonNull(deps, "deps");
            Objects.requireNonNull(scopes, "scopes");
            // Canonicalize scope order for stable lockfile output.
            EnumSet<Scope> set = EnumSet.noneOf(Scope.class);
            set.addAll(scopes);
            scopes = new ArrayList<>(set);
            deps = List.copyOf(deps);
            excludedBy = excludedBy == null || excludedBy.isEmpty() ? List.of() : List.copyOf(excludedBy);
            members = members == null || members.isEmpty()
                    ? List.of()
                    : members.stream().sorted().distinct().toList();
            licenses = licenses == null ? null : List.copyOf(licenses);
            addedBy = addedBy == null || addedBy.isEmpty() ? List.of() : List.copyOf(addedBy);
            platforms = platforms == null || platforms.isEmpty()
                    ? List.of()
                    : platforms.stream().sorted().distinct().toList();
        }

        /** The workspace's own row, no licences recorded, brought in by no conditional dependency, for every platform. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy,
                List<String> excludedBy) {
            this(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    List.of(),
                    null,
                    List.of(),
                    List.of());
        }

        /** Every edge kept: nothing pruned. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy) {
            this(name, version, source, checksum, path, scopes, deps, pinnedBy, List.of());
        }

        /** Without {@code pinnedBy}. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps) {
            this(name, version, source, checksum, path, scopes, deps, null);
        }

        /** In the main scope. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<String> deps) {
            this(name, version, source, checksum, path, List.of(Scope.MAIN), deps);
        }

        /** This row with the licences its POM declares. */
        public Artifact withLicenses(@Nullable List<String> licenses) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row with {@code pinnedBy} as what decided its version. */
        public Artifact withPinnedBy(@Nullable String pinnedBy) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row as the partition the listed members read. */
        public Artifact withMembers(List<String> members) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row with {@code addedBy} as the conditional dependencies that brought it in. */
        public Artifact withAddedBy(List<String> addedBy) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row as one only {@code platforms} take (empty: every platform). */
        public Artifact withPlatforms(List<String> platforms) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row with {@code deps} as its edges. */
        public Artifact withDeps(List<String> deps) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row in {@code scopes}. */
        public Artifact withScopes(List<Scope> scopes) {
            return new Artifact(
                    name,
                    version,
                    source,
                    checksum,
                    path,
                    scopes,
                    deps,
                    pinnedBy,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** Whether a build for {@code platform} ({@code linux-amd64}; null, a host no lock covers) takes this row. */
        public boolean takenOn(@Nullable String platform) {
            return platforms.isEmpty() || (platform != null && platforms.contains(platform));
        }

        /** True when this row is one member partition of its coordinate rather than the workspace's row. */
        public boolean isPartition() {
            return !members.isEmpty();
        }

        public boolean inAnyScope(Set<Scope> include) {
            for (Scope s : scopes) if (include.contains(s)) return true;
            return false;
        }

        /** The {@code group} segment of {@link #name}. */
        public String moduleGroup() {
            if (!PackageId.isMavenPackageKey(name)) {
                int c = name.indexOf(':');
                return c < 0 ? name : name.substring(0, c);
            }
            return PackageId.parse(name).group();
        }

        /** The {@code artifact} segment of {@link #name} (not type/classifier). */
        public String moduleArtifact() {
            if (!PackageId.isMavenPackageKey(name)) {
                int c = name.indexOf(':');
                return c < 0 ? "" : name.substring(c + 1);
            }
            return PackageId.parse(name).artifact();
        }

        /**
         * Human-facing package identity without version: {@code g:a} for a default jar, or
         * {@link PackageId#display()} when a classifier / non-jar type is present ({@code g:a!aar}).
         * Progress labels prefer {@link #displayCoord()}; this is the version-less half for themed
         * formatters.
         */
        public String displayIdentity() {
            if (!PackageId.isMavenPackageKey(name)) return name;
            try {
                return PackageId.parse(name).display();
            } catch (RuntimeException e) {
                return name;
            }
        }

        /**
         * Human-facing coordinate for fetch progress and short diagnostics — same shape as
         * {@link Coordinate#toString()}: {@code g:a:v} for a default jar; classifier and {@code !type}
         * only when non-default ({@code g:a:v:linux-x86_64}, {@code g:a:v!aar}).
         */
        public String displayCoord() {
            return coordinate().toString();
        }

        /**
         * Canonical package key for this row. Bare {@code g:a} names normalize to
         * {@code g:a:jar:}.
         */
        public String packageKey() {
            if (!PackageId.isMavenPackageKey(name)) return name;
            return PackageId.parse(name).key();
        }

        /** This artifact as a {@link Coordinate} at its {@link #version}. */
        public Coordinate coordinate() {
            // The optional `path` field carries the artifact's real file name when the packaging
            // is not a plain jar (an androidx AAR) — the coordinate's type follows it, so every
            // fetch/locate path (sync, repo store, IDE fetch) asks for the right extension.
            if (isAar()) {
                return new Coordinate(moduleGroup(), moduleArtifact(), version, null, "aar");
            }
            if (!PackageId.isMavenPackageKey(name)) {
                return Coordinate.of(moduleGroup(), moduleArtifact(), version);
            }
            Coordinate named = PackageId.parse(name).withVersion(version);
            String classifier = classifierOfFile();
            return classifier == null
                    ? named
                    : new Coordinate(named.group(), named.artifact(), version, classifier, named.type());
        }

        /**
         * The classifier that {@link #path} has and the row's name has not: of the jar a module file
         * names where a module has no default one. Null for every other row.
         */
        public @Nullable String classifierOfFile() {
            if (path == null || !path.endsWith(".jar") || !PackageId.isMavenPackageKey(name)) return null;
            String named = PackageId.parse(name).classifier();
            if (named != null && !named.isEmpty()) return null;
            String file = path.substring(0, path.length() - ".jar".length());
            String head = moduleArtifact() + "-" + version;
            if (!file.startsWith(head)) {
                // A snapshot's build, under the time it was deployed at.
                Matcher build = SNAPSHOT_BUILD.matcher(file);
                if (!build.find()) return null;
                head = file.substring(0, build.end());
            }
            return file.startsWith(head + "-") ? file.substring(head.length() + 1) : null;
        }

        private static final Pattern SNAPSHOT_BUILD = Pattern.compile("-\\d{8}\\.\\d{6}-\\d+(?=-|$)");

        /**
         * True when this row has no file by design and is never a classpath entry: a coordinate of
         * type {@code pom} (a BOM), or a jar-typed row whose {@link #path} names the POM or Gradle
         * module file it stands for — an aggregator or a {@code packaging=pom} module with no jar
         * beside it, a relocation stub, a Kotlin multiplatform root whose {@code -jvm} variant holds
         * the bytes. A row with no checksum and none of these marks pins a jar nobody fetched.
         */
        public boolean pomOnly() {
            if (path != null && (path.endsWith(".pom") || path.endsWith(".module"))) return true;
            return PackageId.isMavenPackageKey(name)
                    && "pom".equals(PackageId.parse(name).type());
        }

        /** True when the locked artifact is an Android AAR (path or package type). */
        public boolean isAar() {
            if (path != null && path.endsWith(".aar")) return true;
            return PackageId.isMavenPackageKey(name)
                    && "aar".equals(PackageId.parse(name).type());
        }

        /** Raw hex SHA-256 of the jar (strips a {@code "sha256:"} prefix), or {@code null}. */
        public @Nullable String checksumHex() {
            if (checksum == null) return null;
            return checksum.startsWith("sha256:") ? checksum.substring(7) : checksum;
        }
    }
}
