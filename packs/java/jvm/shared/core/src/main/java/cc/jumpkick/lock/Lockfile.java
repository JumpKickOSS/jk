// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * In-memory {@code jk-lock.toml} (schema {@code version = 1}). Optional fields ({@code [jdk]},
 * {@code [graal]}, {@code [node]}, {@code kotlin}, {@code scala}, plugins, SDK, modules, {@code manifests-sha256})
 * may be null/empty for older lockfiles. Additive only — schema stays at 1 until 1.0.
 */
public record Lockfile(
        int version,
        String generatedBy,
        String resolutionAlgorithm,
        @Nullable JdkPin jdk,
        @Nullable GraalPin graal,
        @Nullable String kotlin,
        @Nullable String scala,
        List<Artifact> artifacts,
        List<PluginEntry> plugins,
        List<SdkEntry> sdk,
        List<ModuleEntry> modules,
        /** Minimum jk able to run this lock — a floor, never an artifact pin; null when the lock names none. */
        @Nullable String jkMin,
        /** SHA-256 of every {@code jk.toml} that fed this lock; null when the lock carries no digest. */
        @Nullable String manifestsSha256,
        /** Durable auto project identity; null until minted. */
        @Nullable String projectId,
        /** Resolved {@code [native] metadata-repository} pin; null when no module declares one. */
        @Nullable NativeMetadata nativeMetadata,
        /** The code archive that wrote this lock; null when the writer ran from none, or the lock predates the stamp. */
        @Nullable WriterBuild writerBuild,
        /** The {@code [node]} pin; null when no module declares a Node.js version. */
        @Nullable NodePin node,
        /** The {@code [[tool]]} rows: plugin step tools pinned by digest, per platform where they follow the host. */
        List<ToolEntry> tools,
        /** The {@code [[schema]]} rows: registry schemas pinned by digest ({@link SchemaEntry}). */
        List<SchemaEntry> schemas,
        /** The build JDK the Gradle variants were chosen for; null when a module declares {@code java} or none depended on it. */
        @Nullable VariantJdk variants) {

    /**
     * The {@code [variants]} table: the feature version of the JDK the build ran on when the lock
     * chose its Gradle variants for it, no module declaring {@code java}, and the JDKs from {@code
     * lowest} to {@code highest} (both inclusive) that choose the same ones. {@code 0} below and
     * {@link Integer#MAX_VALUE} above stand for no bound.
     */
    public record VariantJdk(int jdk, int lowest, int highest) {
        /** True when the variants chosen for {@link #jdk} are the ones a build on {@code level} chooses. */
        public boolean holdsFor(int level) {
            return level >= lowest && level <= highest;
        }
    }

    /**
     * The GraalVM reachability-metadata repository release a native build reads, resolved from
     * {@code [native] metadata-repository} at lock time.
     *
     * <p>Not an {@code [[artifact]]} row: it is on no classpath and in no scope, and the graph the
     * artifact table describes is the one the solver produced. It is an input to {@code
     * native-image} all the same — the repository decides which third-party reflection config the
     * image keeps — so leaving it unpinned made two machines on the same lock produce different
     * binaries. Version plus the zip's digest is everything {@code jk sync} needs to materialize it
     * offline.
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

    /**
     * The lockfile schema version. Frozen at 1 until JumpKick 1.0: the shape changes in place
     * (additive fields; a removed field is simply refused), never by minting a new number.
     */
    public static final int CURRENT_VERSION = 1;

    public static final String RESOLUTION_ALGORITHM = "pubgrub-v1";

    public Lockfile {
        Objects.requireNonNull(generatedBy, "generatedBy");
        Objects.requireNonNull(resolutionAlgorithm, "resolutionAlgorithm");
        Objects.requireNonNull(artifacts, "artifacts");
        artifacts = List.copyOf(artifacts);
        plugins = plugins == null ? List.of() : List.copyOf(plugins);
        sdk = sdk == null ? List.of() : List.copyOf(sdk);
        modules = modules == null ? List.of() : List.copyOf(modules);
        tools = tools == null ? List.of() : List.copyOf(tools);
        schemas = schemas == null ? List.of() : List.copyOf(schemas);
    }

    /** Constructor without the jk floor. */
    public Lockfile(
            int version,
            String generatedBy,
            String resolutionAlgorithm,
            @Nullable JdkPin jdk,
            @Nullable String kotlin,
            List<Artifact> artifacts,
            List<PluginEntry> plugins,
            List<SdkEntry> sdk) {
        this(
                version,
                generatedBy,
                resolutionAlgorithm,
                jdk,
                null,
                kotlin,
                null,
                artifacts,
                plugins,
                sdk,
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null,
                List.of(),
                List.of(),
                null);
    }

    /** This lock with the jk floor set. */
    public Lockfile withJkMin(@Nullable String floor) {
        return edit(e -> e.jkMin = floor);
    }

    /** This lock as written by another jk: {@code generated-by} names the writer, nothing else moves. */
    public Lockfile withGeneratedBy(String writer) {
        return edit(e -> e.generatedBy = writer);
    }

    /** This lock as written by the build {@code build} names; null when the writer ran from no archive. */
    public Lockfile withWriterBuild(@Nullable WriterBuild build) {
        return edit(e -> e.writerBuild = build);
    }

    /** This lock with a content digest of the manifests used to produce it. */
    public Lockfile withManifestsSha256(String digest) {
        return edit(e -> e.manifestsSha256 = digest);
    }

    /** This lock with a durable project identity. */
    public Lockfile withProjectId(String id) {
        return edit(e -> e.projectId = id);
    }

    /**
     * This lock with {@code newArtifacts} in place of its rows. Two callers rebuilt the record by
     * hand to do it — a git-provenance stamp and a sources backfill — and every field added since
     * has had to be threaded through both.
     */
    public Lockfile withArtifacts(List<Artifact> newArtifacts) {
        return edit(e -> e.artifacts = newArtifacts);
    }

    /** This lock with the resolved reachability-metadata repository pin. */
    public Lockfile withNativeMetadata(NativeMetadata pin) {
        return edit(e -> e.nativeMetadata = pin);
    }

    /** This lock with a resolved JDK pin. */
    public Lockfile withJdk(JdkPin pin) {
        return edit(e -> e.jdk = pin);
    }

    /** This lock with a resolved Node.js pin (null clears it). */
    public Lockfile withNode(@Nullable NodePin pin) {
        return edit(e -> e.node = pin);
    }

    /** This lock with the build JDK its Gradle variants were chosen for (null clears it). */
    public Lockfile withVariants(@Nullable VariantJdk chosenFor) {
        return edit(e -> e.variants = chosenFor);
    }

    /** This lock with a resolved GraalVM pin (null clears it). */
    public Lockfile withGraal(GraalPin pin) {
        return edit(e -> e.graal = pin);
    }

    /** Constructor without SDK entries. */
    public Lockfile(
            int version,
            String generatedBy,
            String resolutionAlgorithm,
            @Nullable JdkPin jdk,
            @Nullable String kotlin,
            List<Artifact> artifacts,
            List<PluginEntry> plugins) {
        this(version, generatedBy, resolutionAlgorithm, jdk, kotlin, artifacts, plugins, List.of());
    }

    /** Constructor that stamps a JDK but no Kotlin version. */
    public Lockfile(
            int version,
            String generatedBy,
            String resolutionAlgorithm,
            @Nullable JdkPin jdk,
            List<Artifact> artifacts) {
        this(version, generatedBy, resolutionAlgorithm, jdk, null, artifacts, List.of());
    }

    /** Constructor that does not stamp a JDK. */
    public Lockfile(int version, String generatedBy, String resolutionAlgorithm, List<Artifact> artifacts) {
        this(version, generatedBy, resolutionAlgorithm, null, null, artifacts, List.of());
    }

    /** Return a copy with the resolved Kotlin compiler version stamped in. */
    public Lockfile withKotlin(String kotlinVersion) {
        return edit(e -> e.kotlin = kotlinVersion);
    }

    /** Return a copy with the resolved Scala 3 compiler version stamped in. */
    public Lockfile withScala(String scalaVersion) {
        return edit(e -> e.scala = scalaVersion);
    }

    /** Return a copy with the given plugin entries (replaces any existing). */
    public Lockfile withPlugins(List<PluginEntry> newPlugins) {
        return edit(e -> e.plugins = newPlugins);
    }

    /** Return a copy with the given provisioned-SDK component pins (replaces any existing). */
    public Lockfile withSdk(List<SdkEntry> newSdk) {
        return edit(e -> e.sdk = newSdk);
    }

    /** Return a copy with the given {@code [[tool]]} rows (replaces any existing). */
    public Lockfile withTools(List<ToolEntry> newTools) {
        return edit(e -> e.tools = newTools);
    }

    /** Return a copy with the given {@code [[schema]]} rows (replaces any existing). */
    public Lockfile withSchemas(List<SchemaEntry> newSchemas) {
        return edit(e -> e.schemas = newSchemas);
    }

    /** A copy of this lock with {@code change} applied to its components. */
    private Lockfile edit(Consumer<Edit> change) {
        Edit e = new Edit(this);
        change.accept(e);
        return e.build();
    }

    /** The components of a lock being copied, each assignable once before {@link #build}. */
    private static final class Edit {
        int version;
        String generatedBy;
        String resolutionAlgorithm;

        @Nullable
        JdkPin jdk;

        @Nullable
        GraalPin graal;

        @Nullable
        String kotlin;

        @Nullable
        String scala;

        List<Artifact> artifacts;
        List<PluginEntry> plugins;
        List<SdkEntry> sdk;
        List<ModuleEntry> modules;

        @Nullable
        String jkMin;

        @Nullable
        String manifestsSha256;

        @Nullable
        String projectId;

        @Nullable
        NativeMetadata nativeMetadata;

        @Nullable
        WriterBuild writerBuild;

        @Nullable
        NodePin node;

        List<ToolEntry> tools;
        List<SchemaEntry> schemas;

        @Nullable
        VariantJdk variants;

        Edit(Lockfile l) {
            version = l.version;
            generatedBy = l.generatedBy;
            resolutionAlgorithm = l.resolutionAlgorithm;
            jdk = l.jdk;
            graal = l.graal;
            kotlin = l.kotlin;
            scala = l.scala;
            artifacts = l.artifacts;
            plugins = l.plugins;
            sdk = l.sdk;
            modules = l.modules;
            jkMin = l.jkMin;
            manifestsSha256 = l.manifestsSha256;
            projectId = l.projectId;
            nativeMetadata = l.nativeMetadata;
            writerBuild = l.writerBuild;
            node = l.node;
            tools = l.tools;
            schemas = l.schemas;
            variants = l.variants;
        }

        Lockfile build() {
            return new Lockfile(
                    version,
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
                    manifestsSha256,
                    projectId,
                    nativeMetadata,
                    writerBuild,
                    node,
                    tools,
                    schemas,
                    variants);
        }
    }

    /** The {@code [[tool]]} row that pins {@code coord}'s bytes, or null when none does. */
    public @Nullable ToolEntry toolRow(Coordinate coord) {
        for (ToolEntry row : tools) {
            if (row.pins(coord)) return row;
        }
        return null;
    }

    /**
     * This lock as the module at {@code memberPath} (a {@link ModuleEntry#path}) reads it: for every
     * coordinate a partition row lists the member on, that row alone; for every other coordinate,
     * the workspace's plain row alone. The row set a module's classpath, package and run are made
     * of; the lock on disk is unchanged. See {@link MemberRows}.
     */
    public Lockfile forMember(String memberPath) {
        return withArtifacts(MemberRows.narrow(artifacts, memberPath));
    }

    /** Return a copy with resolved first-party module identity pins (replaces any existing). */
    public Lockfile withModules(List<ModuleEntry> newModules) {
        return edit(e -> e.modules = newModules);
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
     * Every {@code group:artifact} this lock resolves, beside each row's full package key: what a
     * {@code classpath-has} condition and the processor-dependency check read. Rows are keyed by
     * package id ({@code g:a:type:classifier}), and those readers speak plain {@code group:artifact}.
     */
    public Set<String> classpathModules() {
        Set<String> out = new HashSet<>();
        for (Artifact a : artifacts) {
            out.add(a.name());
            out.add(a.moduleGroup() + ":" + a.moduleArtifact());
        }
        return out;
    }

    public static Lockfile empty(String jkVersion) {
        return empty(jkVersion, null);
    }

    /** Empty artifact set with a resolved JDK pinned for the project. */
    public static Lockfile empty(String jkVersion, @Nullable JdkPin jdk) {
        return new Lockfile(
                CURRENT_VERSION,
                "jk " + jkVersion,
                RESOLUTION_ALGORITHM,
                jdk,
                null,
                null,
                null,
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null,
                List.of(),
                List.of(),
                null);
    }

    /** Provisioned SDK component pin (sdkmanager path + revision). */
    public record SdkEntry(String component, String revision) {
        public SdkEntry {
            Objects.requireNonNull(component, "component");
            Objects.requireNonNull(revision, "revision");
        }
    }

    /**
     * One {@code [[plugin]]} row: Maven {@code group:name}, version, and at most one of a jar
     * {@link #checksum} ({@code sha256:<hex>}, the bytes a fetched plugin or rule pack must have) or
     * a workspace {@link #path} (the module directory, relative to the lock, that builds the plugin
     * — its identity is its source, so no jar digest is recorded). A row with neither is a
     * first-party plugin at a pre-release version, pinned by version alone ({@link #versionOnly}).
     * {@link #source} names where a fetched row's bytes came from, in the {@code <name>+<url>} form
     * an {@code [[artifact]]} row's source takes (a bare {@code jk-local} for the first-party shelf);
     * a row jk does not fetch (a built-in plugin, a workspace module, a path pin) has none.
     *
     * <p>A third-party plugin's row also carries its {@link #closure}: every other jar its fork runs
     * on (its POM's runtime closure for a coordinate pin, the plugin SDK it compiled against for a
     * path pin), one {@code group:artifact:version[:classifier][!type] sha256:<hex>} line each, in
     * classpath order. The fork's classpath is the plugin's jar and these files, each fetched and
     * loaded only at the bytes the line pins; none of them is a row of the module's own graph.
     */
    public record PluginEntry(
            String coordinate,
            String version,
            @Nullable String checksum,
            @Nullable String path,
            @Nullable String source,
            List<String> closure) {
        public PluginEntry {
            Objects.requireNonNull(coordinate, "coordinate");
            Objects.requireNonNull(version, "version");
            if (checksum != null && path != null) {
                throw new IllegalArgumentException(
                        "[[plugin]] " + coordinate + " sets both `checksum` and `path`; keep one");
            }
            closure = List.copyOf(closure);
            for (String file : closure) closureFile(coordinate, file);
        }

        /** A row with no closure. */
        public PluginEntry(
                String coordinate,
                String version,
                @Nullable String checksum,
                @Nullable String path,
                @Nullable String source) {
            this(coordinate, version, checksum, path, source, List.of());
        }

        /** The closure line for {@code file} at {@code sha256Hex}. */
        public static String closureLine(Coordinate file, String sha256Hex) {
            return file + " sha256:" + sha256Hex;
        }

        /** The {@link #closure} as coordinates, each to the hex digest it pins, in classpath order. */
        public Map<Coordinate, String> closureFiles() {
            Map<Coordinate, String> out = new LinkedHashMap<>();
            for (String file : closure) {
                Map.Entry<Coordinate, String> e = closureFile(coordinate, file);
                out.put(e.getKey(), e.getValue());
            }
            return out;
        }

        /**
         * One closure line read: its coordinate and digest. Anything else is refused where the lock
         * is read: a digest names a file in the store, so it is never a path or a partial digest.
         */
        private static Map.Entry<Coordinate, String> closureFile(String plugin, String line) {
            int at = line.indexOf(" sha256:");
            String hex = at < 0 ? "" : line.substring(at + " sha256:".length());
            if (at <= 0
                    || hex.length() != 64
                    || !hex.chars().allMatch(c -> (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
                throw new IllegalArgumentException("[[plugin]] " + plugin + " closure line `" + line
                        + "` is not `group:artifact:version sha256:<64 hex>`");
            }
            Coordinate coord;
            try {
                coord = Coordinate.parse(line.substring(0, at));
            } catch (RuntimeException e) {
                throw new IllegalArgumentException(
                        "[[plugin]] " + plugin + " closure line `" + line + "`: " + e.getMessage(), e);
            }
            return Map.entry(coord, hex);
        }

        /** A row with no recorded source: a built-in plugin's, a workspace module's, a path pin's. */
        public PluginEntry(String coordinate, String version, @Nullable String checksum, @Nullable String path) {
            this(coordinate, version, checksum, path, null);
        }

        /** A plugin pinned to its bytes, with no recorded source. */
        public PluginEntry(String coordinate, String version, String checksum) {
            this(coordinate, version, checksum, null, null);
        }

        /** A jar fetched from the repository {@code source} names, pinned to its bytes. */
        public static PluginEntry fetched(String coordinate, String version, String checksum, String source) {
            return new PluginEntry(coordinate, version, checksum, null, source);
        }

        /** A plugin built from the workspace module at {@code path}. */
        public static PluginEntry workspace(String coordinate, String version, String path) {
            return new PluginEntry(coordinate, version, null, path);
        }

        /**
         * A first-party plugin pinned by version alone: the jar ships inside the jk install of that
         * version, and while the version is a pre-release its published bytes still move, so a
         * digest would pin a moment rather than a release. The row gains its digest once the
         * version is a stable release.
         */
        public static PluginEntry versionOnly(String coordinate, String version) {
            return new PluginEntry(coordinate, version, null, null);
        }

        /** True when the plugin is a workspace module: verified by being built, not by a digest. */
        public boolean isWorkspace() {
            return path != null;
        }

        /** True when the row carries neither digest nor module path: the version is the whole pin. */
        public boolean isVersionOnly() {
            return checksum == null && path == null;
        }

        /** Raw hex SHA-256 (strips a {@code "sha256:"} prefix); {@code null} for a workspace plugin. */
        public @Nullable String sha256Hex() {
            if (checksum == null) return null;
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
             * or — for a row that pins no checksum because no jar exists for it — the POM or Gradle
             * module file the row stands for ({@code a-1.0.pom}, {@code a-1.0.module}). See {@link
             * #pomOnly}.
             */
            @Nullable String path,
            List<Scope> scopes,
            List<String> deps,
            @Nullable String pinnedBy,
            @Nullable GitInfo git,
            /** SHA-256 of the {@code -sources.jar}, or {@code null} when not published. */
            @Nullable String sourcesChecksum,
            /**
             * The edges an exclusion pruned from this row's POM, one {@code group:artifact <- origin}
             * line each ({@code jk.toml:<handle>} for a manifest exclusion, {@code g:a@version} for a
             * POM's); the coordinate may still sit in the lock through another path.
             */
            List<String> excludedBy,
            /**
             * The workspace members whose classpath reads this row instead of the coordinate's plain
             * row, by {@link ModuleEntry#path}; empty for the workspace's own row. See {@link
             * Lockfile#forMember}.
             */
            List<String> members,
            /**
             * The licences the artifact's POM declares (its parent's when it declares none), as SPDX
             * ids where the name or URL maps to one and as written otherwise; empty when the POM
             * declares none, {@code null} when not recorded (a row with no POM, or a lock written
             * before licences were recorded).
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

        /** As the canonical constructor, taken by every platform. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy,
                @Nullable GitInfo git,
                @Nullable String sourcesChecksum,
                List<String> excludedBy,
                List<String> members,
                @Nullable List<String> licenses,
                List<String> addedBy) {
            this(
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
                    addedBy,
                    List.of());
        }

        /** As the canonical constructor, with no licences recorded and brought in by no conditional dependency. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy,
                @Nullable GitInfo git,
                @Nullable String sourcesChecksum,
                List<String> excludedBy,
                List<String> members) {
            this(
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
                    null,
                    List.of());
        }

        /** This row with the fields a {@code with…} method changes; name, version, source, file, deps and exclusions kept. */
        private Artifact copy(
                List<Scope> scopes,
                @Nullable String pinnedBy,
                @Nullable GitInfo git,
                @Nullable String sourcesChecksum,
                List<String> members,
                @Nullable List<String> licenses,
                List<String> addedBy) {
            return new Artifact(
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
                    addedBy,
                    platforms);
        }

        /** This row with the licences its POM declares; every other field kept. */
        public Artifact withLicenses(@Nullable List<String> licenses) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** The workspace's own row: no member partition. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy,
                @Nullable GitInfo git,
                @Nullable String sourcesChecksum,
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
                    git,
                    sourcesChecksum,
                    excludedBy,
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
                @Nullable String pinnedBy,
                @Nullable GitInfo git,
                @Nullable String sourcesChecksum) {
            this(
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
                    List.of(),
                    List.of());
        }

        /** This row with {@code git} as its provenance; every other field kept. */
        public Artifact withGit(GitInfo git) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** This row with the {@code -sources.jar} digest; every other field kept. */
        public Artifact withSourcesChecksum(@Nullable String sourcesChecksum) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** This row with {@code pinnedBy} as what decided its version; every other field kept. */
        public Artifact withPinnedBy(@Nullable String pinnedBy) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** This row as the partition the listed members read; every other field kept. */
        public Artifact withMembers(List<String> members) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** This row with {@code addedBy} as the conditional dependencies that brought it in; every other field kept. */
        public Artifact withAddedBy(List<String> addedBy) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** This row as one only {@code platforms} take (empty: every platform); every other field kept. */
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
                    git,
                    sourcesChecksum,
                    excludedBy,
                    members,
                    licenses,
                    addedBy,
                    platforms);
        }

        /** This row with {@code deps} as its edges; every other field kept. */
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
                    git,
                    sourcesChecksum,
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

        /** This row with {@code scopes}; every other field kept. */
        public Artifact withScopes(List<Scope> scopes) {
            return copy(scopes, pinnedBy, git, sourcesChecksum, members, licenses, addedBy);
        }

        /** True when this row is one member partition of its coordinate rather than the workspace's row. */
        public boolean isPartition() {
            return !members.isEmpty();
        }

        /** Without sources checksum (the common case). */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy,
                @Nullable GitInfo git) {
            this(name, version, source, checksum, path, scopes, deps, pinnedBy, git, null);
        }

        /** Without git provenance — the common Maven-coordinate case. */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<Scope> scopes,
                List<String> deps,
                @Nullable String pinnedBy) {
            this(name, version, source, checksum, path, scopes, deps, pinnedBy, null, null);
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
            this(name, version, source, checksum, path, scopes, deps, null, null, null);
        }

        /** Convenience constructor for callers that don't care about scopes (defaults to MAIN). */
        public Artifact(
                String name,
                String version,
                String source,
                @Nullable String checksum,
                @Nullable String path,
                List<String> deps) {
            this(name, version, source, checksum, path, List.of(Scope.MAIN), deps, null, null, null);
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

        /**
         * True when {@code moduleOrKey} refers to this row — exact name/key match, or the same
         * {@code group:artifact} as a full package key ({@code g:a:jar:}). Used by {@code jk why},
         * tests, and lookups that still speak GA after package identity gained type/classifier.
         */
        public boolean matchesModule(String moduleOrKey) {
            if (moduleOrKey == null || moduleOrKey.isBlank()) return false;
            if (name.equals(moduleOrKey) || packageKey().equals(moduleOrKey)) return true;
            String thisGa = gaOf(name);
            String thatGa = gaOf(moduleOrKey);
            return thisGa != null && thisGa.equals(thatGa);
        }

        private static String gaOf(String nameOrKey) {
            if (!PackageId.isMavenPackageKey(nameOrKey)) return nameOrKey;
            try {
                return PackageId.parse(nameOrKey).ga();
            } catch (RuntimeException e) {
                return nameOrKey;
            }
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
            return PackageId.parse(name).withVersion(version);
        }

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
            return stripSha256(checksum);
        }

        /** Raw hex SHA-256 of the {@code -sources.jar} (strips the prefix), or {@code null}. */
        public @Nullable String sourcesChecksumHex() {
            return stripSha256(sourcesChecksum);
        }

        private static @Nullable String stripSha256(@Nullable String c) {
            if (c == null) return null;
            return c.startsWith("sha256:") ? c.substring(7) : c;
        }

        /**
         * Provenance for a git-source artifact: the canonical repo URL, the resolved commit SHA, and
         * the original ref token (e.g. {@code tag:v1}). Present only for git-built artifacts; null for
         * Maven coordinates.
         */
        public record GitInfo(
                String url, String rev, @Nullable String ref) {
            public GitInfo {
                Objects.requireNonNull(url, "url");
                Objects.requireNonNull(rev, "rev");
            }
        }
    }
}
