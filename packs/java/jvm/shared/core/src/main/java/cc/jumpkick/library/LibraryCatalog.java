// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.library;

import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.lock.ManifestPaths;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlTable;

/**
 * Short-name → {@code group:artifact} catalog, with a {@code [packages]} table naming the library a
 * package prefix belongs to for the libraries whose group prefixes none of their packages (guava,
 * Jackson, SLF4J). Layers (high → low):
 *
 * <ol>
 *   <li>{@code jk-libs.toml} at the workspace root (or standalone project root) — optional
 *   <li>bundled classpath resource — the catalog that ships with this jk, always present
 *   <li>system global ({@link JkDirs#libraryRegistry()}), the downloaded registry — names the
 *       bundled catalog lacks
 * </ol>
 *
 * <p>Per-name shadowing. The registry is fetched on demand, when a manifest names a library the
 * catalog here does not know, so it only adds names: a name the bundled catalog knows resolves
 * the same whether or not a registry was fetched (for this project or another), and a manifest
 * that names only those reads the same before and after one appears. There is no host-local
 * catalog file.
 */
public final class LibraryCatalog {

    private static final String BUNDLED_RESOURCE = "/cc/jumpkick/library/libraries.toml";

    private static volatile @Nullable LibraryCatalog bundled;

    private final List<Layer> layers;

    private LibraryCatalog(List<Layer> layers) {
        this.layers = List.copyOf(Objects.requireNonNull(layers, "layers"));
    }

    /** Downloaded registry mirror: {@link JkDirs#libraryRegistry()}. */
    public static Path downloadedFile() {
        return JkDirs.libraryRegistry();
    }

    /** ETag sidecar next to {@code cacheFile} for conditional-GET revalidation. */
    public static Path etagFileFor(Path cacheFile) {
        return cacheFile.resolveSibling("." + cacheFile.getFileName() + ".etag");
    }

    /** The validating {@code ETag} sidecar for {@link #downloadedFile()}. */
    public static Path etagFile() {
        return etagFileFor(downloadedFile());
    }

    /** Path of the project/workspace catalog file under {@code root}. */
    public static Path projectFile(Path root) {
        return root.resolve(ManifestPaths.LIBRARIES);
    }

    /** Bundled-only catalog (lazy singleton); ignores system/project layers. */
    public static LibraryCatalog bundled() {
        LibraryCatalog local = bundled;
        if (local != null) return local;
        synchronized (LibraryCatalog.class) {
            if (bundled != null) return bundled;
            bundled = new LibraryCatalog(List.of(loadBundledLayer()));
            return bundled;
        }
    }

    /** System catalog only: bundled → global (no project layer). */
    public static LibraryCatalog layered() {
        return layered(w -> {});
    }

    /** As {@link #layered()}, reporting skipped-malformed-layer warnings to {@code warn}. */
    public static LibraryCatalog layered(Consumer<String> warn) {
        List<Layer> chain = new ArrayList<>();
        chain.add(loadBundledLayer());
        loadFileLayer(downloadedFile(), "global", warn).ifPresent(chain::add);
        return new LibraryCatalog(chain);
    }

    /**
     * System catalog plus optional {@code jk-libs.toml} for the project/workspace that owns {@code
     * dir}. {@code dir} is typically a module directory or standalone project root.
     *
     * <p>If {@code dir} is a workspace <em>module</em> and contains its own {@code jk-libs.toml},
     * that is an error — the file is only legal at the workspace root.
     */
    public static LibraryCatalog forProject(Path dir) {
        return forProject(dir, w -> {});
    }

    /** As {@link #forProject(Path)}, reporting skipped-malformed-layer warnings to {@code warn}. */
    public static LibraryCatalog forProject(Path dir, Consumer<String> warn) {
        Objects.requireNonNull(dir, "dir");
        Objects.requireNonNull(warn, "warn");
        Sources sources = sources(dir);
        if (!sources.module().equals(sources.root()) && Files.isRegularFile(sources.module())) {
            throw new IllegalStateException(ManifestPaths.LIBRARIES + " is only allowed at the workspace root ("
                    + sources.root() + "); found " + sources.module());
        }
        LibraryCatalog base = layered(warn);
        return loadFileLayer(sources.root(), "project", warn)
                .map(layer -> base.withProjectOverrides(layer.libraries))
                .orElse(base);
    }

    /**
     * Staleness stamp of {@link #forProject(Path)}: every catalog file it would read or refuse for
     * {@code dir}, in order, each with its {@link FileStamp} or {@code null} when absent. Two
     * stamps are equal exactly when the catalog resolution of {@code dir} would read the same files
     * in the same state, so a memo of a parse that resolved short names through it can compare them
     * and miss when one of them changes, appears, or goes.
     */
    public static Map<Path, @Nullable FileStamp> stamp(Path dir) {
        Sources sources = sources(dir);
        Map<Path, @Nullable FileStamp> stamp = new LinkedHashMap<>();
        stamp.put(sources.module(), FileStamp.of(sources.module()));
        stamp.put(sources.root(), FileStamp.of(sources.root()));
        stamp.put(sources.global(), FileStamp.of(sources.global()));
        return Collections.unmodifiableMap(stamp);
    }

    /**
     * The catalog files {@link #forProject(Path)} consults for {@code dir}: the module's own
     * {@code jk-libs.toml} (refused unless it is the root's), the catalog root's, and the global
     * layer. The bundled resource is not a file and never changes within a process.
     */
    private record Sources(Path module, Path root, Path global) {}

    private static Sources sources(Path dir) {
        Path moduleLibs = dir.toAbsolutePath().normalize().resolve(ManifestPaths.LIBRARIES);
        return new Sources(moduleLibs, projectFile(catalogRoot(dir)), downloadedFile());
    }

    /**
     * Catalog root for {@code dir}: nearest ancestor workspace root (has {@code jk.toml} with
     * {@code [workspace] modules}) when {@code dir} <em>is</em> that root or a declared module;
     * else the nearest ancestor that has {@code jk.toml} (standalone), else {@code dir} itself.
     *
     * <p>A nested {@code jk.toml} that is not a declared workspace module is its own catalog root
     * (JUnit temps under {@code shared/core/build/tmp}, accidental inner projects).
     */
    public static Path catalogRoot(Path dir) {
        Path normalized = dir.toAbsolutePath().normalize();
        Path candidate = normalized;
        Path nearestJkTomlDir = null;
        for (int depth = 0; depth < 8192 && candidate != null; depth++) {
            Path jkToml = candidate.resolve(ManifestPaths.MANIFEST);
            if (Files.isRegularFile(jkToml)) {
                if (nearestJkTomlDir == null) nearestJkTomlDir = candidate;
                if (declaresWorkspaceModules(jkToml)) {
                    if (isWorkspaceOrDeclaredModule(candidate, nearestJkTomlDir, jkToml)) {
                        return candidate;
                    }
                    return nearestJkTomlDir;
                }
            }
            candidate = candidate.getParent();
        }
        return nearestJkTomlDir != null ? nearestJkTomlDir : normalized;
    }

    /**
     * True when {@code projectDir} is the workspace root or a module its {@code [workspace] modules}
     * lists — literally or through a glob entry such as {@code libs/*}. Membership is {@link
     * WorkspaceModules#lists(Path, List, String)} so a glob-selected member sees the same catalog root
     * as a literal one, and a directory the glob matches but the build never loads does not.
     */
    static boolean isWorkspaceOrDeclaredModule(Path workspaceRoot, Path projectDir, Path workspaceJkToml) {
        if (workspaceRoot.equals(projectDir)) return true;
        Path rel = workspaceRoot.relativize(projectDir);
        if (rel.getNameCount() == 0 || rel.startsWith("..")) return false;
        String relPath = rel.toString().replace('\\', '/');
        return WorkspaceModules.lists(workspaceRoot, workspaceModulePaths(workspaceJkToml), relPath);
    }

    /**
     * Does {@code jkToml} declare a non-empty {@code [workspace] modules} array? Scanned rather
     * than parsed, because catalog loading runs <em>inside</em> a full parse and re-entering it
     * would recurse. {@link cc.jumpkick.config.WorkspaceScan} owns that scan and covers both the
     * table form and the dotted {@code workspace.modules = [...]} form.
     */
    static boolean declaresWorkspaceModules(Path jkToml) {
        return !workspaceModulePaths(jkToml).isEmpty();
    }

    /** Entries of {@code [workspace] modules} in {@code jkToml}, as written. Empty on unreadable. */
    static List<String> workspaceModulePaths(Path jkToml) {
        return WorkspaceScan.modulesListed(jkToml);
    }

    /** Test seam: build a catalog from a single in-memory map. */
    public static LibraryCatalog of(Map<String, Module> libraries) {
        return new LibraryCatalog(List.of(new Layer("test", Map.copyOf(libraries), Map.of())));
    }

    /** Test seam: parse a single layer from a TOML string. */
    public static LibraryCatalog parse(String toml) {
        return new LibraryCatalog(List.of(parseTable(toml, "inline").layer("inline")));
    }

    /** View with project {@code jk-libs.toml} entries as the top layer. */
    public LibraryCatalog withProjectOverrides(@Nullable Map<String, Module> projectLibraries) {
        if (projectLibraries == null || projectLibraries.isEmpty()) return this;
        List<Layer> chain = new ArrayList<>(layers.size() + 1);
        chain.add(new Layer("project", Map.copyOf(projectLibraries), Map.of()));
        chain.addAll(layers);
        return new LibraryCatalog(chain);
    }

    /**
     * Look up a short name. Walks layers in order; the first hit wins. Returns empty when no layer
     * carries the name.
     */
    public Optional<Module> lookup(@Nullable String name) {
        if (name == null) return Optional.empty();
        for (Layer layer : layers) {
            Module hit = layer.libraries.get(name);
            if (hit != null) return Optional.of(hit);
        }
        return Optional.empty();
    }

    /**
     * The library a package belongs to, by the {@code [packages]} tables: the longest package
     * prefix ({@code com.google.common} covers {@code com.google.common.collect}, not
     * {@code com.google.commonest}) in the highest layer that has one, its name resolved through
     * {@link #lookup}. Empty when no table names a prefix of the package.
     */
    public Optional<Module> moduleForPackage(@Nullable String pkg) {
        if (pkg == null || pkg.isBlank()) return Optional.empty();
        for (Layer layer : layers) {
            String best = null;
            for (String prefix : layer.packages.keySet()) {
                if (!(pkg.equals(prefix) || pkg.startsWith(prefix + "."))) continue;
                if (best == null || prefix.length() > best.length()) best = prefix;
            }
            if (best != null) return lookup(layer.packages.get(best));
        }
        return Optional.empty();
    }

    /** Every {@code [packages]} row across the layers, package prefix → short name, a higher layer's row winning. */
    public Map<String, String> packages() {
        Map<String, String> out = new TreeMap<>();
        for (int i = layers.size() - 1; i >= 0; i--) out.putAll(layers.get(i).packages);
        return Collections.unmodifiableMap(out);
    }

    /**
     * Reverse lookup: first short name whose module key equals {@code moduleKey} (layers in lookup
     * order). Empty when blank or unmapped.
     */
    public Optional<String> nameForModule(@Nullable String moduleKey) {
        if (moduleKey == null || moduleKey.isBlank()) return Optional.empty();
        for (Layer layer : layers) {
            for (var e : layer.libraries.entrySet()) {
                if (moduleKey.equals(e.getValue().moduleKey())) return Optional.of(e.getKey());
            }
        }
        return Optional.empty();
    }

    /** All names across every layer, sorted lexicographically. */
    public Set<String> names() {
        Set<String> all = new TreeSet<>();
        for (Layer layer : layers) all.addAll(layer.libraries.keySet());
        return all;
    }

    /**
     * For diagnostics: report which layer a name resolves through. Empty when no layer carries it.
     */
    public Optional<Source> source(String name) {
        if (name == null) return Optional.empty();
        for (Layer layer : layers) {
            Module hit = layer.libraries.get(name);
            if (hit != null) return Optional.of(new Source(layer.name, hit));
        }
        return Optional.empty();
    }

    /** All layers, in lookup order (highest precedence first). */
    public List<String> layerNames() {
        List<String> out = new ArrayList<>(layers.size());
        for (Layer layer : layers) out.add(layer.name);
        return List.copyOf(out);
    }

    public int size() {
        return names().size();
    }

    /**
     * Best-effort name suggestions for an unknown library. Splits the candidate on {@code -} and
     * returns up to {@code maxResults} catalog names that contain every non-empty part as a substring
     * (case-insensitive). Useful for "did you mean" diagnostics — typing {@code jackson-databind}
     * surfaces {@code jackson2-databind} and {@code jackson3-databind} since both contain "jackson"
     * and "databind".
     *
     * <p>Walks the layered chain in lookup-priority order, so a project-level override shadows a
     * same-named bundled entry in the suggestion list too.
     */
    public List<String> suggestionsFor(@Nullable String unknownName, int maxResults) {
        if (unknownName == null || unknownName.isBlank() || maxResults <= 0) {
            return List.of();
        }
        String lowerInput = unknownName.toLowerCase(Locale.ROOT);
        List<String> parts = new ArrayList<>();
        for (String p : lowerInput.split("-")) {
            if (!p.isEmpty()) parts.add(p);
        }
        if (parts.isEmpty()) return List.of();
        List<String> hits = new ArrayList<>();
        for (String name : names()) {
            if (name.equalsIgnoreCase(unknownName)) continue; // not a "suggestion"
            String lower = name.toLowerCase(Locale.ROOT);
            boolean allMatch = true;
            for (String p : parts) {
                if (!lower.contains(p)) {
                    allMatch = false;
                    break;
                }
            }
            if (allMatch) {
                hits.add(name);
                if (hits.size() >= maxResults) break;
            }
        }
        return List.copyOf(hits);
    }

    /** The non-version half of a Maven coordinate. */
    public record Module(String group, String artifact) {
        public Module {
            Objects.requireNonNull(group, "group");
            Objects.requireNonNull(artifact, "artifact");
            if (group.isBlank()) throw new IllegalArgumentException("group must not be blank");
            if (artifact.isBlank()) throw new IllegalArgumentException("artifact must not be blank");
        }

        public String moduleKey() {
            return group + ":" + artifact;
        }
    }

    /** Where a lookup resolved — used by {@code jk library list}. */
    public record Source(String layer, Module module) {}

    /** One catalog layer: its libraries and its {@code [packages]} rows (package prefix → short name). */
    private record Layer(String name, Map<String, Module> libraries, Map<String, String> packages) {}

    /** A parsed catalog file's two tables. */
    record Parsed(Map<String, Module> libraries, Map<String, String> packages) {
        Layer layer(String name) {
            return new Layer(name, libraries, packages);
        }
    }

    /**
     * The bundled layer, parsed once per process: it is a classpath resource and never changes.
     * Every manifest parse resolves short names through the catalog, so a fresh engine's first
     * request reparsed it once per workspace member — the larger part of 0.6 s on Helidon.
     */
    private static volatile @Nullable Layer bundledLayer;

    private static Layer loadBundledLayer() {
        Layer known = bundledLayer;
        if (known != null) return known;
        Layer parsed = parseBundledLayer();
        bundledLayer = parsed;
        return parsed;
    }

    /** A file layer as parsed for a file stamp; an absent file is a stamp of null and no layer. */
    /** A layer file and the layer name it is read as. */
    private record LayerKey(Path file, String layerName) {}

    /** File layers by path and layer name, kept while the file's settled stamp holds. */
    private static final StampedMemo<LayerKey, FileStamp, Optional<Layer>> FILE_LAYERS =
            StampedMemo.<LayerKey, FileStamp, Optional<Layer>>bounded(256).keeping(Optional::isPresent);

    private static Layer parseBundledLayer() {
        try (InputStream in = LibraryCatalog.class.getResourceAsStream(BUNDLED_RESOURCE)) {
            if (in == null) {
                throw new IOException("missing classpath resource: " + BUNDLED_RESOURCE);
            }
            String text = new String(in.readAllBytes(), StandardCharsets.UTF_8);
            return parseTable(text, BUNDLED_RESOURCE).layer("bundled");
        } catch (IOException e) {
            throw new UncheckedIOException("failed to load bundled library catalog from " + BUNDLED_RESOURCE, e);
        }
    }

    /**
     * {@code file}'s layer, parsed once per change of the file. A layer that fails to parse is not
     * kept, so its warning reaches every caller rather than only the first.
     */
    private static Optional<Layer> loadFileLayer(Path file, String layerName, Consumer<String> warn) {
        FileStamp stamp = FileStamp.of(file);
        if (stamp == null) return Optional.empty();
        LayerKey key = new LayerKey(file.toAbsolutePath().normalize(), layerName);
        return FILE_LAYERS.get(key, stamp, () -> parseFileLayer(file, layerName, warn));
    }

    private static Optional<Layer> parseFileLayer(Path file, String layerName, Consumer<String> warn) {
        if (!Files.isRegularFile(file)) return Optional.empty();
        try {
            String text = Files.readString(file, StandardCharsets.UTF_8);
            return Optional.of(parseTable(text, file.toString()).layer(layerName));
        } catch (IOException | IllegalStateException e) {
            // Fail soft: a malformed downloaded/project layer should warn, not break every jk
            // invocation. Hand the message to the caller's sink and skip the layer.
            warn.accept("warning: ignoring library catalog layer at " + file + " — " + e.getMessage());
            return Optional.empty();
        }
    }

    /**
     * Parse the {@code [libraries]} table, and the optional {@code [packages]} table, from catalog
     * TOML source. A line scanner, not tomlj: the catalog files (bundled resource, system global,
     * {@code jk-libs.toml}) are a jk-owned flat format — {@code name = "group:artifact"} and
     * {@code "package.prefix" = "name"} — and this parse runs client-side (list/search/
     * suggestions, tool targets, scaffold), where the thin client ships no TOML parser. Validation
     * is per-entry and strict: a malformed entry throws with a path-qualified message.
     */
    static Parsed parseTable(String toml, String displayPath) {
        Map<String, Module> out = new LinkedHashMap<>();
        Map<String, String> packages = new LinkedHashMap<>();
        boolean seenTable = false;
        String table = "";
        for (String raw : toml.split("\n", -1)) {
            String line = raw.strip();
            if (line.isEmpty() || line.startsWith("#")) continue;
            if (line.startsWith("[")) {
                int close = line.indexOf(']');
                table = close > 1
                        ? line.substring(line.startsWith("[[") ? 2 : 1, close)
                                .replace("]", "")
                                .strip()
                        : "";
                seenTable |= table.equals("libraries");
                continue;
            }
            boolean libraries = table.equals("libraries");
            if (!libraries && !table.equals("packages")) continue;
            int eq = line.indexOf('=');
            if (eq <= 0) {
                throw new IllegalStateException(displayPath + " has invalid TOML: unexpected line `" + line + "`");
            }
            String name = unquoteKey(line.substring(0, eq).strip());
            String rest = line.substring(eq + 1).strip();
            if (rest.length() < 2 || rest.charAt(0) != '"') {
                throw new IllegalStateException(displayPath + "." + table + "." + name
                        + " must be a string of the form " + (libraries ? "\"group:artifact\"" : "\"<library name>\""));
            }
            int end = rest.indexOf('"', 1);
            if (end < 0) {
                throw new IllegalStateException(displayPath + " has invalid TOML: unterminated string for " + name);
            }
            String coord = rest.substring(1, end);
            if (!libraries) {
                packages.put(name, coord);
                continue;
            }
            int sep = coord.indexOf(':');
            if (sep <= 0 || sep == coord.length() - 1) {
                throw new IllegalStateException(
                        displayPath + ".libraries." + name + " must be \"group:artifact\" — got: " + coord);
            }
            if (coord.indexOf(':', sep + 1) >= 0) {
                throw new IllegalStateException(displayPath
                        + ".libraries."
                        + name
                        + " carries a version — strip it; the catalog is name→coord only: "
                        + coord);
            }
            rejectReservedSeparator(displayPath, name, coord);
            out.put(name, new Module(coord.substring(0, sep), coord.substring(sep + 1)));
        }
        if (!seenTable) {
            throw new IllegalStateException(displayPath + " is missing the required [libraries] table");
        }
        for (Map.Entry<String, String> row : packages.entrySet()) {
            if (!out.containsKey(row.getValue())) {
                throw new IllegalStateException(displayPath + ".packages.\"" + row.getKey() + "\" names `"
                        + row.getValue() + "`, which is not in [libraries]");
            }
        }
        return new Parsed(Collections.unmodifiableMap(out), Collections.unmodifiableMap(packages));
    }

    /**
     * {@code |} is the {@code CatalogReadAck} packed-field separator; a name or coordinate
     * carrying it would silently shift every subsequent column on decode, so it is
     * rejected at parse time in both parsers.
     */
    private static void rejectReservedSeparator(String displayPath, String name, String coord) {
        if (name.indexOf('|') >= 0 || coord.indexOf('|') >= 0) {
            throw new IllegalStateException(
                    displayPath + ".libraries." + name + " must not contain `|` (reserved separator)");
        }
    }

    /** Strip optional quotes from a TOML key ({@code "a.b" = …}). */
    private static String unquoteKey(String key) {
        if (key.length() >= 2 && (key.charAt(0) == '"' || key.charAt(0) == '\'')) {
            char q = key.charAt(0);
            if (key.charAt(key.length() - 1) == q) return key.substring(1, key.length() - 1);
        }
        return key;
    }

    /**
     * Parse an already-located {@code [libraries]} sub-table. Used when a caller already navigated
     * to the table (tests / importers).
     */
    public static Map<String, Module> parseLibrariesTable(TomlTable table, String displayPath) {
        Map<String, Module> out = new LinkedHashMap<>();
        for (String name : table.keySet()) {
            Object raw = table.get(name);
            if (!(raw instanceof String coord)) {
                throw new IllegalStateException(
                        displayPath + ".libraries." + name + " must be a string of the form \"group:artifact\"");
            }
            int sep = coord.indexOf(':');
            if (sep <= 0 || sep == coord.length() - 1) {
                throw new IllegalStateException(
                        displayPath + ".libraries." + name + " must be \"group:artifact\" — got: " + coord);
            }
            if (coord.indexOf(':', sep + 1) >= 0) {
                throw new IllegalStateException(displayPath
                        + ".libraries."
                        + name
                        + " carries a version — strip it; the catalog is name→coord only: "
                        + coord);
            }
            rejectReservedSeparator(displayPath, name, coord);
            out.put(name, new Module(coord.substring(0, sep), coord.substring(sep + 1)));
        }
        return out;
    }
}
