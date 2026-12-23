// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.JkBuildParser.*;
import static cc.jumpkick.config.TomlTableReader.*;

import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.Profiles;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Variants;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.model.Workspace.WorkspaceDependency;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.release.ReleaseTable;
import cc.jumpkick.release.ReleaseTag;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.util.Suggest;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.regex.Pattern;
import java.util.regex.PatternSyntaxException;
import org.jspecify.annotations.NullMarked;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlPosition;
import org.tomlj.TomlTable;

/**
 * Secondary tables: variants, format, repos, profiles, features, workspace, application.
 */
@NullMarked
public final class ManifestTables {

    private ManifestTables() {}

    /**
     * The {@code [java.variants]} block: {@code [java.variants.<dim>.<value>]} declares one value of one
     * dimension, whose body is an overlay — {@code extra-src}, dependency-scope sub-tables
     * (parsed with the standard scope grammar, so shorthands / workspace refs / git deps all
     * work), and plugin sub-tables validated against the owning plugin's schema (partial: nothing
     * required, no defaults). {@code [java.variants.<dim>] default = "<value>"} makes the dimension
     * optional; without it a declared dimension must be selected ({@code --variant <dim>=<value>}).
     */
    static Variants parseVariants(
            TomlTable java, @Nullable Workspace workspace, LibraryCatalog catalog, List<PluginDescriptor> installed) {
        TomlTable table = optionalTable(java, "variants", "`java.variants`");
        if (table == null) return Variants.EMPTY;
        Map<String, PluginDescriptor> byTable = new LinkedHashMap<>();
        for (PluginDescriptor m : installed) byTable.put(m.table(), m);
        List<Variants.Dimension> dimensions = new ArrayList<>();
        for (String dim : table.keySet()) {
            TomlTable dimTable = tableAt(table, dim, "[java.variants." + dim + "] must be a table of named values");
            String defaultValue = null;
            Map<String, Variants.Value> values = new LinkedHashMap<>();
            for (String key : dimTable.keySet()) {
                if (key.equals("default")) {
                    defaultValue = optionalString(dimTable, "default", "[java.variants." + dim + "].default");
                    if (defaultValue == null || defaultValue.isBlank()) {
                        throw JkBuildParseException.at(
                                dimTable, "default", "[java.variants." + dim + "].default must be a value name");
                    }
                    continue;
                }
                TomlTable valueTable = tableAt(
                        dimTable,
                        key,
                        "[java.variants." + dim + "]." + key + " must be a table, or use `default = \"<value>\"`");
                values.put(
                        key,
                        parseVariantValue("java.variants." + dim + "." + key, valueTable, workspace, catalog, byTable));
            }
            try {
                dimensions.add(new Variants.Dimension(dim, defaultValue, values));
            } catch (IllegalArgumentException e) {
                // The one value a dimension's own check refuses is its default.
                throw JkBuildParseException.at(dimTable, "default", Objects.toString(e.getMessage()));
            }
        }
        return new Variants(dimensions);
    }

    static Variants.Value parseVariantValue(
            String where,
            TomlTable valueTable,
            @Nullable Workspace workspace,
            LibraryCatalog catalog,
            Map<String, PluginDescriptor> pluginsByTable) {
        List<String> extraSrc = List.of();
        EnumMap<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        Map<String, Map<String, Object>> pluginOverlays = new LinkedHashMap<>();
        for (String key : valueTable.keySet()) {
            if (key.equals("extra-src")) {
                extraSrc = requireStringList(valueTable, "extra-src", "[" + where + "].extra-src");
                continue;
            }
            Scope scope = scopeForSection(key);
            if (scope != null) {
                TomlTable scopeTable =
                        tableAt(valueTable, key, "[" + where + "." + key + "] must be a dependency table");
                List<Dependency> parsed = ManifestDeps.parseScopeTable(
                        scopeTable, new ArrayList<>(scopeTable.keySet()), scope, workspace, catalog);
                if (!parsed.isEmpty()) deps.put(scope, parsed);
                continue;
            }
            PluginDescriptor plugin = pluginsByTable.get(key);
            if (plugin != null) {
                TomlTable overlay = tableAt(
                        valueTable,
                        key,
                        "[" + where + "." + key + "] must be a table of [" + plugin.path() + "] key overlays");
                pluginOverlays.put(
                        plugin.table(), PluginTableRegistry.validateOverlay(plugin, where + "." + key, overlay));
                continue;
            }
            List<String> settable = new ArrayList<>();
            settable.add("extra-src");
            for (Scope s : Scope.values()) settable.add(s.tomlSection());
            settable.addAll(pluginsByTable.keySet());
            String hint = Suggest.closest(key, settable)
                    .map(name -> " did you mean " + name + "?")
                    .orElse(" use extra-src, a dependency table or one of " + pluginsByTable.keySet());
            throw JkBuildParseException.at(
                    valueTable, key, "[" + where + "]." + key + ": a variant cannot set this;" + hint);
        }
        return new Variants.Value(extraSrc, deps, pluginOverlays);
    }

    /** The table at {@code key}, which the caller read from {@code parent}'s keys; refused at the key otherwise. */
    private static TomlTable tableAt(TomlTable parent, String key, String refusal) {
        if (parent.get(List.of(key)) instanceof TomlTable t) return t;
        throw JkBuildParseException.at(parent, key, refusal);
    }

    static final List<String> FORMAT_KEYS = List.of("style", "enforce", "ratchet-from", "exclude");

    static final List<String> JAVA_FORMAT_KEYS =
            List.of("java", "kotlin", "optimize-imports", "import-order", "remove-unused-imports");

    /** {@code [format]} and {@code [java.format]}. */
    static JkBuild.FormatConfig parseFormat(TomlTable root) {
        TomlTable format = optionalTable(root, "format", "`format`");
        TomlTable java = optionalTable(JavaTable.of(root), "format", "`java.format`");
        if (format == null && java == null) return JkBuild.FormatConfig.EMPTY;
        if (format == null) format = JavaTable.EMPTY;
        if (java == null) java = JavaTable.EMPTY;
        rejectUnknownKeys(format, FORMAT_KEYS, "[format]", JAVA_FORMAT_KEYS, "[java.format]");
        rejectUnknownKeys(java, JAVA_FORMAT_KEYS, "[java.format]", FORMAT_KEYS, "[format]");
        return new JkBuild.FormatConfig(
                optionalString(format, "style", "format.style"),
                optionalString(java, "java", "java.format.java"),
                optionalString(java, "kotlin", "java.format.kotlin"),
                optionalBool(java, "optimize-imports", "java.format.optimize-imports"),
                optionalBool(java, "import-order", "java.format.import-order"),
                optionalBool(java, "remove-unused-imports", "java.format.remove-unused-imports"),
                Boolean.TRUE.equals(optionalBool(format, "enforce", "format.enforce")),
                optionalString(format, "ratchet-from", "format.ratchet-from"),
                format.contains("exclude") ? requireStringList(format, "exclude", "[format].exclude") : List.of());
    }

    static final List<String> DOKKA_KEYS = List.of("version", "format");

    /**
     * {@code [java.dokka]} — the Dokka release and output format a Kotlin or mixed module's javadoc jar
     * is built with; see {@link BuildBlock.Dokka}. Absent keys keep their defaults.
     */
    static Optional<BuildBlock.Dokka> parseDokka(TomlTable java) {
        if (java.contains("dokka") && !java.isTable("dokka")) {
            throw new JkBuildParseException("`java.dokka` must be a table; use [java.dokka] with version and format");
        }
        TomlTable table = java.getTable("dokka");
        if (table == null) return Optional.empty();
        rejectUnknownKeys(table, DOKKA_KEYS, "[java.dokka]");
        String version = optionalString(table, "version", "java.dokka.version");
        VersionSelector selector = BuildBlock.Dokka.DEFAULT.version();
        if (version != null) {
            try {
                selector = VersionSelector.parse(version);
            } catch (IllegalArgumentException e) {
                throw new JkBuildParseException("[java.dokka] version: " + e.getMessage());
            }
            selector = ManifestSelectors.checked(selector, table, "version", "[java.dokka] version");
        }
        String format = optionalString(table, "format", "java.dokka.format");
        BuildBlock.Dokka.Format shape = BuildBlock.Dokka.DEFAULT.format();
        if (format != null) {
            try {
                shape = BuildBlock.Dokka.Format.parse(format);
            } catch (IllegalArgumentException e) {
                throw new JkBuildParseException("[java.dokka] format: " + e.getMessage());
            }
        }
        return Optional.of(new BuildBlock.Dokka(selector, shape));
    }

    /** The top-level table naming the extra release source sets of a multi-release jar. */
    static final String MULTI_RELEASE = "multi-release";

    /**
     * {@code [java.multi-release]} — each key a Java release, each value the source root (or roots) compiled
     * at that release into {@code META-INF/versions/<N>/}; see {@link ReleaseSources}.
     */
    static List<ReleaseSources> parseMultiRelease(TomlTable java) {
        if (java.contains(MULTI_RELEASE) && !java.isTable(MULTI_RELEASE)) {
            throw new JkBuildParseException(
                    "`java.multi-release` must be a table: [java.multi-release] 21 = \"src/main/java21\"");
        }
        TomlTable table = java.getTable(MULTI_RELEASE);
        if (table == null) return List.of();
        List<ReleaseSources> out = new ArrayList<>();
        for (String key : table.keySet()) {
            int release;
            try {
                release = Integer.parseInt(key);
            } catch (NumberFormatException e) {
                throw new JkBuildParseException("[java.multi-release] key `" + key
                        + "` is not a Java release: key each source set by its release, 21 = \"src/main/java21\"");
            }
            if (release < ReleaseSources.FLOOR) {
                throw new JkBuildParseException(
                        "[java.multi-release] " + key + ": release must be " + ReleaseSources.FLOOR + " or later");
            }
            Object raw = table.get(List.of(key));
            String where = "[java.multi-release] " + key;
            String shape = where
                    + " must be a source root, an array of them, or { src = …, include = [\"module-info.java\"] }";
            List<String> include = List.of();
            if (raw instanceof TomlTable entry) {
                for (String k : entry.keySet()) {
                    if (!k.equals("src") && !k.equals("include"))
                        throw new JkBuildParseException(shape + ", not `" + k + "`");
                }
                raw = entry.get(List.of("src"));
                if (raw == null) throw new JkBuildParseException(where + " names no source root (src)");
                Object inc = entry.get(List.of("include"));
                if (inc != null) {
                    include = strings(inc, where + ".include must be an array of globs under the roots");
                    for (String g : include) {
                        if (g.isBlank() || g.startsWith("/") || g.contains("..")) {
                            throw new JkBuildParseException(
                                    where + ".include: `" + g + "` is not a glob under the roots");
                        }
                    }
                }
            }
            List<String> src = strings(raw, shape);
            for (String s : src) {
                if (s.isBlank()) throw new JkBuildParseException(where + " names an empty source root");
            }
            if (src.isEmpty()) throw new JkBuildParseException(where + " names no source root");
            out.add(new ReleaseSources(release, src, include));
        }
        return out;
    }

    /** A string, or an array of strings, as a list; {@code shape} is the error otherwise. */
    private static List<String> strings(@Nullable Object raw, String shape) {
        List<String> out = new ArrayList<>();
        if (raw instanceof String s) {
            out.add(s);
        } else if (raw instanceof TomlArray arr) {
            for (int i = 0; i < arr.size(); i++) {
                if (!(arr.get(i) instanceof String s)) throw new JkBuildParseException(shape);
                out.add(s);
            }
        } else {
            throw new JkBuildParseException(shape);
        }
        return out;
    }

    static final List<String> BUILD_INFO_KEYS = List.of("file", "time");

    /**
     * {@code [java.build-info]} — the git build-info resources the jar carries; see {@link
     * BuildBlock.BuildInfo}. An empty table is the whole battery at its defaults.
     */
    static Optional<BuildBlock.BuildInfo> parseBuildInfo(TomlTable java) {
        if (java.contains(TaskNames.BUILD_INFO) && !java.isTable(TaskNames.BUILD_INFO)) {
            throw new JkBuildParseException(
                    "`java.build-info` must be a table; use [java.build-info] with optional file and time");
        }
        TomlTable table = java.getTable(TaskNames.BUILD_INFO);
        if (table == null) return Optional.empty();
        rejectUnknownKeys(table, BUILD_INFO_KEYS, "[java.build-info]");
        String file = optionalString(table, "file", "java.build-info.file");
        if (file != null && (file.isBlank() || file.startsWith("/") || file.contains(".."))) {
            throw new JkBuildParseException(
                    "[java.build-info] file must be a relative path in the jar, e.g. git.properties");
        }
        String time = optionalString(table, "time", "java.build-info.time");
        boolean buildTime =
                switch (time == null ? "commit" : time.trim().toLowerCase(Locale.ROOT)) {
                    case "commit" -> false;
                    case "build" -> true;
                    default ->
                        throw new JkBuildParseException("[java.build-info] time must be \"commit\" or \"build\"");
                };
        return Optional.of(
                new BuildBlock.BuildInfo(file == null ? BuildBlock.BuildInfo.DEFAULT_FILE : file, buildTime));
    }

    /** The {@code [java.war]} table. */
    static final String WAR = "war";

    static final List<String> WAR_KEYS = List.of("name", "webapp");

    /** {@code [java.war]}: present (even empty) means the module packages a war. */
    static Optional<BuildBlock.War> parseWar(TomlTable java) {
        if (java.contains(WAR) && !java.isTable(WAR)) {
            throw new JkBuildParseException("`java.war` must be a table; use [java.war] with optional name and webapp");
        }
        TomlTable table = java.getTable(WAR);
        if (table == null) return Optional.empty();
        rejectUnknownKeys(table, WAR_KEYS, "[java.war]");
        String name = optionalString(table, "name", "java.war.name");
        if (name != null && (name.contains("/") || name.contains("\\") || name.endsWith(".war"))) {
            throw new JkBuildParseException("[java.war] name is the file name without .war, such as \"ROOT\"");
        }
        String webapp = optionalString(table, "webapp", "java.war.webapp");
        if (webapp != null && (webapp.startsWith("/") || webapp.contains(".."))) {
            throw new JkBuildParseException(
                    "[java.war] webapp must be a directory inside the module, e.g. src/main/webapp");
        }
        return Optional.of(new BuildBlock.War(name, webapp == null ? BuildBlock.War.DEFAULT_WEBAPP : webapp));
    }

    static final List<String> PUBLISH_KEYS = List.of("sign", "key-file", "sbom", "provenance", "skip");

    static final List<String> JAVA_PUBLISH_KEYS =
            List.of("name", "url", "licenses", "developers", "scm", "repository", "hold");

    /** Keys that would hold a secret: refused with where a secret does belong. */
    static final List<String> PUBLISH_SECRET_KEYS =
            List.of("password", "token", "passphrase", "key-passphrase", "user", "username");

    static final List<String> RELEASE_KEYS = List.of("tag", "files", "publish");
    static final List<String> RELEASE_FILE_KEYS = List.of("path", "pattern");

    /**
     * {@code [release]} — the tag template a release carries ({@code {version}} standing for the
     * released version; {@link ReleaseTag#DEFAULT_TEMPLATE} when absent) and the files that carry
     * the declared version besides {@code jk.toml}: {@code files = [{ path, pattern }]}, the
     * pattern's one group being the version. {@code publish} fixes who publishes a release.
     */
    static ReleaseTable parseRelease(TomlTable root) {
        if (root.contains("release") && !root.isTable("release")) {
            throw new JkBuildParseException("`release` must be a table; use [release] with tag");
        }
        TomlTable release = root.getTable("release");
        if (release == null) return ReleaseTable.DEFAULT;
        rejectUnknownKeys(release, RELEASE_KEYS, "[release]");
        String tag = optionalString(release, "tag", "release.tag");
        if (tag == null) {
            tag = ReleaseTag.DEFAULT_TEMPLATE;
        } else if (!tag.contains("{version}")) {
            throw new JkBuildParseException("[release] tag must contain {version}, such as \"v{version}\"");
        }
        Map<String, String> files = new LinkedHashMap<>();
        for (TomlTable t : tables(release, "files", "release.files")) {
            rejectUnknownKeys(t, RELEASE_FILE_KEYS, "[release] files");
            String path = optionalString(t, "path", "release.files.path");
            String pattern = optionalString(t, "pattern", "release.files.pattern");
            if (path == null || path.isBlank() || pattern == null) {
                throw new JkBuildParseException("[release] files: every entry needs a path and a pattern");
            }
            try {
                if (Pattern.compile(pattern).matcher("").groupCount() != 1) {
                    throw new JkBuildParseException(
                            "[release] files: the pattern for " + path + " must have exactly one group, the version");
                }
            } catch (PatternSyntaxException e) {
                throw new JkBuildParseException("[release] files: the pattern for " + path + " is not a regular"
                        + " expression: " + e.getDescription());
            }
            files.put(path, pattern);
        }
        String publish = optionalString(release, "publish", "release.publish");
        if (publish != null && !ReleaseTable.PUBLISH_MODES.contains(publish)) {
            throw new JkBuildParseException(
                    "[release] publish must be \"ci\", \"local\" or \"none\", got `" + publish + "`");
        }
        return new ReleaseTable(tag, files, publish == null ? "" : publish);
    }

    static final List<String> PUBLISH_LICENSE_KEYS = List.of("name", "url");
    static final List<String> PUBLISH_DEVELOPER_KEYS = List.of("id", "name", "email");
    static final List<String> PUBLISH_SCM_KEYS = List.of("url", "connection", "developer-connection");

    /**
     * {@code [publish]} and {@code [java.publish]} — how a release is signed and attested, and the POM
     * metadata it carries. Every key is optional here; what a repository requires is the repository's
     * rule, and a publish to Central names the missing ones before it signs anything.
     */
    static Optional<PomMetadata> parsePublish(TomlTable root) {
        TomlTable core = optionalTable(root, "publish", "`publish`");
        TomlTable publish = optionalTable(JavaTable.of(root), "publish", "`java.publish`");
        if (core == null && publish == null) return Optional.empty();
        if (core == null) core = JavaTable.EMPTY;
        if (publish == null) publish = JavaTable.EMPTY;
        rejectSecrets(core, "[publish] ");
        rejectSecrets(publish, "[java.publish] ");
        rejectUnknownKeys(core, PUBLISH_KEYS, "[publish]", JAVA_PUBLISH_KEYS, "[java.publish]");
        rejectUnknownKeys(publish, JAVA_PUBLISH_KEYS, "[java.publish]", PUBLISH_KEYS, "[publish]");
        boolean sign = !Boolean.FALSE.equals(optionalBool(core, "sign", "[publish] sign"));
        boolean sbom = !Boolean.FALSE.equals(optionalBool(core, "sbom", "[publish] sbom"));
        boolean provenance = !Boolean.FALSE.equals(optionalBool(core, "provenance", "[publish] provenance"));
        boolean hold = Boolean.TRUE.equals(optionalBool(publish, "hold", "[java.publish] hold"));
        boolean skip = Boolean.TRUE.equals(optionalBool(core, "skip", "[publish] skip"));
        List<PomMetadata.License> licenses = new ArrayList<>();
        for (TomlTable t : tables(publish, "licenses", "java.publish.licenses")) {
            rejectUnknownKeys(t, PUBLISH_LICENSE_KEYS, "[java.publish] licenses");
            String name = optionalString(t, "name", "java.publish.licenses.name");
            if (name == null || name.isBlank()) {
                throw new JkBuildParseException("[java.publish] licenses: each license needs a name, e.g. Apache-2.0");
            }
            licenses.add(new PomMetadata.License(name, optionalString(t, "url", "java.publish.licenses.url")));
        }
        List<PomMetadata.Developer> developers = new ArrayList<>();
        for (TomlTable t : tables(publish, "developers", "java.publish.developers")) {
            rejectUnknownKeys(t, PUBLISH_DEVELOPER_KEYS, "[java.publish] developers");
            String id = optionalString(t, "id", "java.publish.developers.id");
            if (id == null || id.isBlank()) {
                throw new JkBuildParseException("[java.publish] developers: every developer needs an id");
            }
            developers.add(new PomMetadata.Developer(
                    id,
                    optionalString(t, "name", "java.publish.developers.name"),
                    optionalString(t, "email", "java.publish.developers.email")));
        }
        PomMetadata.Scm scm = null;
        if (publish.contains("scm")) {
            if (!publish.isTable("scm")) {
                throw new JkBuildParseException(
                        "[java.publish] scm must be a table with url, connection, developer-connection");
            }
            TomlTable t = Objects.requireNonNull(publish.getTable("scm"));
            rejectUnknownKeys(t, PUBLISH_SCM_KEYS, "[java.publish] scm");
            scm = new PomMetadata.Scm(
                    optionalString(t, "url", "java.publish.scm.url"),
                    optionalString(t, "connection", "java.publish.scm.connection"),
                    optionalString(t, "developer-connection", "java.publish.scm.developer-connection"));
        }
        return Optional.of(new PomMetadata(
                optionalString(publish, "name", "java.publish.name"),
                null,
                optionalString(publish, "url", "java.publish.url"),
                licenses,
                developers,
                scm,
                optionalString(publish, "repository", "java.publish.repository"),
                sign,
                optionalString(core, "key-file", "publish.key-file"),
                skip,
                sbom,
                provenance,
                hold));
    }

    /** Refuses one of the {@code java} table's keys written directly in {@code table}. */
    private static void refuseMisplaced(TomlTable table, List<String> keys, String where, String java) {
        for (String key : keys) {
            if (table.contains(key)) {
                throw JkBuildParseException.at(
                        table, key, where + " unknown key `" + key + "`; write it under " + java);
            }
        }
    }

    private static void rejectSecrets(TomlTable publish, String where) {
        for (String secret : PUBLISH_SECRET_KEYS) {
            if (publish.contains(secret)) {
                throw new JkBuildParseException(where + secret + ": no secrets in jk.toml; "
                        + (secret.contains("passphrase")
                                ? "set JK_GPG_PASSPHRASE"
                                : "use jk repo login or JK_REPO_<ID>_*"));
            }
        }
    }

    private static List<TomlTable> tables(TomlTable parent, String key, String displayPath) {
        if (!parent.contains(key)) return List.of();
        if (!(parent.get(key) instanceof TomlArray arr)) {
            throw new JkBuildParseException("`" + displayPath + "` must be an array of tables");
        }
        List<TomlTable> out = new ArrayList<>(arr.size());
        for (int i = 0; i < arr.size(); i++) {
            if (!(arr.get(i) instanceof TomlTable t)) {
                throw new JkBuildParseException("`" + displayPath + "` must be an array of tables");
            }
            out.add(t);
        }
        return out;
    }

    /** A {@code [config]} table's keys are {@link JkConfigLoader#KEYS}. */
    static void checkConfig(TomlTable root) {
        if (root.contains("config") && !root.isTable("config")) {
            throw new JkBuildParseException("`config` must be a table — use [config]");
        }
        TomlTable table = root.getTable("config");
        if (table != null) rejectUnknownKeys(table, JkConfigLoader.KEYS, "[config]");
    }

    /**
     * Parse the optional {@code [java.manifest]} table — string-valued custom jar-manifest
     * attributes (e.g. {@code "Implementation-Title"}). {@code Main-Class} is intentionally
     * <em>not</em> read here; it derives from {@code main}.
     */
    static Map<String, String> parseManifest(TomlTable java) {
        TomlTable table = optionalTable(java, "manifest", "`java.manifest`");
        if (table == null) return Map.of();
        Map<String, String> attrs = new LinkedHashMap<>();
        for (String key : table.keySet()) {
            String value = Objects.requireNonNull(optionalString(table, key, "java.manifest." + key));
            if (key.equalsIgnoreCase("Main-Class")) {
                throw new JkBuildParseException(
                        "java.manifest.Main-Class is not allowed; set [java.application] main instead");
            }
            attrs.put(key, value);
        }
        return attrs;
    }

    /**
     * {@code [java.repositories]} — strict: a manifest that lies about a repository is a build error.
     * {@code ${VAR}} is left unexpanded on purpose, so a parsed manifest never carries a secret;
     * the credential resolver expands it. One reader with {@link RepositoryToml.OnBad#REJECT};
     * {@link GlobalConfig#repositories()} is the same reader with the other policy.
     */
    static List<RepositorySpec> parseRepositories(TomlTable java) {
        return RepositoryToml.repositories(
                optionalTable(java, "repositories", "`java.repositories`"),
                RepositoryToml.VarPolicy.DEFER,
                RepositoryToml.OnBad.REJECT);
    }

    /** The keys {@code [profiles.<name>.java]} may carry. */
    static final List<String> JAVA_PROFILE_KEYS = List.of("javac", "jvm-args");

    /** {@code [profiles.<name>]}, {@code inherits} and {@code env}, with {@code [profiles.<name>.java]}. */
    static Profiles parseProfiles(TomlTable root) {
        TomlTable profiles = optionalTable(root, "profiles", "`profiles`");
        if (profiles == null) return Profiles.empty();
        Map<String, Profile> byName = new LinkedHashMap<>();
        for (String name : profiles.keySet()) {
            TomlTable body = profiles.getTable(List.of(name));
            if (body == null) {
                throw new JkBuildParseException("profiles." + name + " must be a table");
            }
            String inherits = optionalString(body, "inherits", "profiles." + name + ".inherits");
            TomlTable java = JavaTable.ofProfile(body, name);
            String javaWhere = "profiles." + name + ".java";
            refuseMisplaced(body, JAVA_PROFILE_KEYS, "[profiles." + name + "]", "[" + javaWhere + "]");
            rejectUnknownKeys(java, JAVA_PROFILE_KEYS, "[" + javaWhere + "]");
            List<String> javacArgs = optionalStringList(java, "javac", javaWhere + ".javac");
            List<String> jvmArgs = jvmArgsList(java, javaWhere);
            Map<String, String> env = new LinkedHashMap<>();
            if (body.contains("env")) {
                if (!body.isTable("env")) {
                    throw new JkBuildParseException(
                            "profiles." + name + ".env must be a table: env = { NAME = \"value\" }");
                }
                TomlTable envTable = Objects.requireNonNull(body.getTable("env"));
                for (String key : envTable.keySet()) {
                    Object v = envTable.get(List.of(key));
                    if (!(v instanceof String) && !(v instanceof Boolean) && !(v instanceof Long)) {
                        throw new JkBuildParseException("profiles." + name + ".env." + key + " must be a string");
                    }
                    env.put(key, String.valueOf(v));
                }
            }
            byName.put(name, new Profile(name, inherits, javacArgs, jvmArgs, env));
        }
        return new Profiles(byName);
    }

    static Features parseFeatures(TomlTable java) {
        TomlTable features = optionalTable(java, "features", "`java.features`");
        if (features == null) return Features.empty();
        List<String> defaults = optionalStringList(features, "default", "java.features.default");
        Map<String, Feature> byName = new LinkedHashMap<>();
        for (String key : features.keySet()) {
            if (key.equals("default")) continue;
            TomlTable body = features.getTable(List.of(key));
            if (body == null) {
                throw new JkBuildParseException(
                        "java.features." + key + " must be a table with `deps` and/or `features`");
            }
            // `deps` and `features` are both lists of names (not coord strings).
            // Resolution against [java.dependencies.*] happens at activation time.
            List<String> deps = optionalStringList(body, "deps", "java.features." + key + ".deps");
            List<String> nested = optionalStringList(body, "features", "java.features." + key + ".features");
            byName.put(key, new Feature(key, deps, nested));
        }
        return new Features(byName, defaults);
    }

    /**
     * Every name a {@code [java.features]} {@code deps} list holds is a dependency handle this manifest
     * declares, workspace edges included. The lock leaves out a name it cannot find, because the
     * workspace merge drops sibling edges before the solve, so a typo is caught here or nowhere.
     */
    static void checkFeatureDeps(TomlTable java, Features features, JkBuild.Dependencies deps) {
        if (features.isEmpty()) return;
        Set<String> declared = new HashSet<>();
        for (List<Dependency> scoped : deps.byScope().values()) for (Dependency d : scoped) declared.add(d.library());
        for (Feature feature : features.byName().values()) {
            for (String name : feature.deps()) {
                if (declared.contains(name)) continue;
                TomlPosition at = java.inputPositionOf(List.of("features", feature.name(), "deps"));
                throw new JkBuildParseException((at == null ? "" : "line " + at.line() + ": ") + "java.features."
                        + feature.name() + ".deps: no dependency named `" + name + "`; declare it with"
                        + " `optional = true`");
            }
        }
    }

    static final List<String> WORKSPACE_KEYS = List.of("members", "exclude");

    /**
     * {@code [workspace]}: the member list, {@code exclude} (which jkd applies to it) and the version
     * catalog, {@code [workspace.java.dependencies]}.
     */
    static @Nullable Workspace parseWorkspace(TomlTable root, LibraryCatalog catalog) {
        TomlTable workspace = optionalTable(root, "workspace", "`workspace`");
        if (workspace == null) return null;
        refuseMisplaced(workspace, List.of("dependencies"), "[workspace]", "[workspace.java]");
        for (String key : workspace.keySet()) {
            // A table is a pack's own ([workspace.java]); the scalars and arrays are these two.
            if (!WORKSPACE_KEYS.contains(key) && !(workspace.get(List.of(key)) instanceof TomlTable)) {
                throw unknownKey(workspace, key, "[workspace]", WORKSPACE_KEYS);
            }
        }
        List<String> members = optionalStringList(workspace, "members", "workspace.members");
        Map<String, WorkspaceDependency> wsDeps = parseWorkspaceDependencies(JavaTable.ofWorkspace(root), catalog);
        return new Workspace(ProjectAlone.active() ? List.of() : members, wsDeps);
    }

    static Map<String, WorkspaceDependency> parseWorkspaceDependencies(TomlTable java, LibraryCatalog catalog) {
        TomlTable wsDeps = optionalTable(java, "dependencies", "workspace.java.dependencies");
        if (wsDeps == null) return Map.of();
        Map<String, WorkspaceDependency> out = new LinkedHashMap<>();
        for (String name : wsDeps.keySet()) {
            Object value = wsDeps.get(List.of(name));
            String displayPath = "workspace.java.dependencies." + name;
            if (value instanceof String shorthand) {
                out.put(name, parseWorkspaceShorthand(name, shorthand, displayPath, catalog, wsDeps));
            } else if (value instanceof TomlTable entry) {
                out.put(name, parseWorkspaceDepEntry(name, entry, catalog));
            } else {
                throw new JkBuildParseException(
                        displayPath + " must be a version such as \"1.2.3\" or an inline table");
            }
        }
        return out;
    }

    /**
     * String shorthand for a workspace dependency: {@code name = "1.2.3"} (or {@code "^1.0"}, {@code
     * "latest"}, …) or a {@code group:artifact:selector} coordinate. A bare version resolves the
     * short {@code name} to a {@code group:artifact} through the catalog, matching the {@code
     * [java.dependencies]} shorthand. Local-path and git-URL string forms are not accepted here: a shared
     * workspace dep must be a Maven coordinate (use the inline {@code git = "..."} table form for
     * git, or a {@code [workspace] members} entry for a sibling). A versionless {@code group:artifact}
     * is refused too, because a shared entry exists to carry the version members pin against.
     */
    static WorkspaceDependency parseWorkspaceShorthand(
            String name, String value, String displayPath, LibraryCatalog catalog, TomlTable table) {
        if (value.isBlank()) {
            throw new JkBuildParseException(displayPath + " has an empty value string");
        }
        if (ManifestDeps.isPathShorthand(value)) {
            throw new JkBuildParseException(displayPath + ": a local module belongs in `[workspace] members`");
        }
        if (ManifestDeps.isGitUrlShorthand(value)) {
            throw new JkBuildParseException(displayPath + ": write a git source as `{ git = \"...\" }`");
        }
        if (value.indexOf(':') >= 0) {
            Dependency gav = ManifestDeps.parseGavShorthand(name, value, displayPath, table);
            if (gav.isPlatformManaged()) {
                throw new JkBuildParseException(
                        displayPath + ": `" + value + "` has no version; write `group:artifact:1.2.3`");
            }
            return new WorkspaceDependency(gav.group(), gav.name(), gav.version(), null);
        }
        LibraryCatalog.Module mod = catalog.lookup(name)
                .orElseThrow(() ->
                        new JkBuildParseException(ManifestDeps.unknownLibraryMessage(displayPath, name, catalog)));
        return new WorkspaceDependency(
                mod.group(),
                mod.artifact(),
                ManifestSelectors.checked(VersionSelector.parse(value), table, name, displayPath),
                null);
    }

    static WorkspaceDependency parseWorkspaceDepEntry(String name, TomlTable entry, LibraryCatalog catalog) {
        String displayPath = "workspace.java.dependencies." + name;
        DependencyEntryKeys.requireKnown(entry, displayPath, DependencyEntryKeys.WORKSPACE);
        boolean hasVersion = entry.contains("version");
        boolean hasGit = entry.contains("git");
        if (entry.contains("path")) {
            throw new JkBuildParseException(displayPath + ": a local module belongs in `[workspace] members`,"
                    + " not [workspace.java.dependencies]");
        }
        int sourceCount = (hasVersion ? 1 : 0) + (hasGit ? 1 : 0);
        if (sourceCount == 0) {
            throw new JkBuildParseException(displayPath + " must set exactly one of `version` or `git`");
        }
        if (sourceCount > 1) {
            throw new JkBuildParseException(displayPath + " sets both `version` and `git`; pick one");
        }
        if (hasGit) {
            // Git workspace deps still carry an explicit coordinate: the shared coordinate is what
            // sibling modules pin against, and it must be known at parse time.
            String gitGroup = optionalString(entry, "group", displayPath + ".group");
            if (gitGroup == null || gitGroup.isBlank()) {
                throw new JkBuildParseException(displayPath + " with `git` must set a `group`");
            }
            String gitArtifact = optionalString(entry, "name", displayPath + ".name");
            if (gitArtifact == null) gitArtifact = name;
            if (gitArtifact.isBlank()) {
                throw new JkBuildParseException(displayPath + ".name must not be blank");
            }
            if (entry.contains(DependencyExclusions.KEY)) {
                throw new JkBuildParseException(displayPath + "." + DependencyExclusions.KEY
                        + " applies only to a Maven coordinate, not a git source");
            }
            GitSource source = ManifestDeps.parseGitSource(entry, displayPath);
            return new WorkspaceDependency(gitGroup, gitArtifact, null, source);
        }
        // Version dep: group/name may be explicit or resolved from the catalog by the short name,
        // exactly like a [java.dependencies] entry.
        String groupExplicit = optionalString(entry, "group", displayPath + ".group");
        String artifactExplicit = optionalString(entry, "name", displayPath + ".name");
        LibraryCatalog.Module catalogHit =
                (groupExplicit == null) ? catalog.lookup(name).orElse(null) : null;
        String group = groupExplicit != null ? groupExplicit : (catalogHit != null ? catalogHit.group() : null);
        String artifact =
                artifactExplicit != null ? artifactExplicit : (catalogHit != null ? catalogHit.artifact() : name);
        if (group == null || group.isBlank()) {
            throw new JkBuildParseException(displayPath + " needs a `group` or a catalog short name");
        }
        if (artifact.isBlank()) {
            throw new JkBuildParseException(displayPath + ".name must not be blank");
        }
        String versionRaw = optionalString(entry, "version", displayPath + ".version");
        if (versionRaw == null || versionRaw.isBlank()) {
            throw new JkBuildParseException(displayPath + ".version must not be blank");
        }
        return new WorkspaceDependency(
                group,
                artifact,
                ManifestSelectors.checked(
                        VersionSelector.parse(versionRaw), entry, "version", displayPath + ".version"),
                null,
                DependencyExclusions.parseList(entry, displayPath));
    }

    /**
     * The optional {@code [java.application]} table. Presence marks the project as an application
     * ({@link JkBuild#isApplication}). {@code main} is required. {@code Optional.empty} when the
     * table is absent. {@code libDirImplied}: a plugin's table gives the module the lib-dir layout
     * unless the table writes {@code lib-dir} itself ({@link ManifestLibDir#parse}).
     */
    static Optional<JkBuild.Application> parseApplication(TomlTable java, boolean libDirImplied) {
        TomlTable application = optionalTable(java, "application", "`java.application`");
        if (application == null) return Optional.empty();
        // Same stance as the [java.m2]/[java.install] guards: a typo inside the right table must not parse
        // clean and do nothing — `asembly = true` silently building a thin jar is the identical
        // symptom the misplacement guard below exists for.
        rejectUnknownKeys(application, APPLICATION_KEYS, "[java.application]");
        String main = optionalString(application, "main", "[java.application].main");
        boolean assembly = artifactFlag(application, "assembly");
        boolean minified = artifactFlag(application, "minified");
        boolean nativeImage = artifactFlag(application, "native");
        String config = optionalString(application, "config", "[java.application].config");
        if (main == null || main.isBlank()) {
            throw new JkBuildParseException("[java.application].main is required");
        }
        return Optional.of(new JkBuild.Application(
                main,
                assembly,
                minified,
                nativeImage,
                config,
                parseRelocate(application, "[java.application]"),
                jvmArgsList(application, "java.application"),
                ManifestLibDir.parse(application, libDirImplied)));
    }

    /**
     * {@code relocate}: a table of package prefix to shaded package prefix, declaration order kept.
     * Both sides are dotted package names; an empty side or a non-string value is a parse error
     * rather than a rule that silently moves nothing. {@code owner} names the table for the message.
     */
    private static Map<String, String> parseRelocate(TomlTable table0, String owner) {
        if (!table0.contains("relocate")) return Map.of();
        if (!table0.isTable("relocate")) {
            throw new JkBuildParseException(
                    owner + ".relocate must be a table of `\"from.package\" =" + " \"to.package\"` entries");
        }
        TomlTable table = Objects.requireNonNull(table0.getTable("relocate"));
        Map<String, String> relocate = new LinkedHashMap<>();
        for (String from : table.keySet()) {
            Object to = table.get(List.of(from));
            if (!(to instanceof String shaded) || shaded.isBlank() || from.isBlank()) {
                throw new JkBuildParseException(owner + ".relocate." + from
                        + " must name the shaded package as a string, e.g. \"com.example.shaded." + from + "\"");
            }
            relocate.put(from, shaded);
        }
        return relocate;
    }

    /**
     * Every key that belongs to {@code [java.application]}. Written down so a misplacement is caught as
     * a class rather than one key at a time.
     */
    static final List<String> APPLICATION_KEYS = List.of(
            "main",
            "assembly",
            "minified",
            "native",
            "config",
            "relocate",
            "jvm-args",
            ManifestLibDir.LIB_DIR,
            ManifestLibDir.LIB_VERSIONS,
            ManifestLibDir.LIB_EXCLUDE);

    /**
     * Reject an {@code [java.application]} key written in {@code [java]} itself.
     *
     * <p>Scalars only. {@code [java.native]} is a table of its own; it is the bare {@code key = value}
     * form that can only be a misplacement, and for {@code native} the error names both.
     */
    static void rejectFlattenedApplicationKeys(TomlTable java) {
        for (String key : APPLICATION_KEYS) {
            if (!java.contains(key) || java.isTable(key)) continue;
            String alsoATable = key.equals("native") ? ", or use the [java.native] table" : "";
            throw JkBuildParseException.at(
                    java, key, "`" + JavaTable.key(key) + "` belongs under [java.application]" + alsoATable);
        }
    }

    /**
     * One additive artifact switch. Artifacts stack — a thin jar always, {@code assembly} adds the
     * fat jar, {@code minified} adds the R8 jar and implies the fat one — so each key is a plain
     * boolean rather than a mode.
     */
    /** Whether {@code [java.application] native} asks for a native image (the table read as written). */
    static boolean nativeAsked(TomlTable java) {
        return java.get(List.of("application")) instanceof TomlTable application && artifactFlag(application, "native");
    }

    static boolean artifactFlag(TomlTable application, String key) {
        return artifactFlag(application, key, "[java.application]");
    }

    /** As {@link #artifactFlag(TomlTable, String)}; {@code owner} names the table a rejection quotes. */
    static boolean artifactFlag(TomlTable application, String key, String owner) {
        if (!application.contains(key)) return false;
        if (application.isBoolean(key)) return Boolean.TRUE.equals(application.getBoolean(key));
        String raw = application.isString(key) ? application.getString(key) : null;
        String value = raw == null ? "" : raw.trim().toLowerCase(Locale.ROOT);
        // "none" is this key's own extra spelling for off; everything else is the jk-wide truth set.
        if (value.equals("none")) return false;
        Optional<Boolean> flag = EnvValues.parseBool(value);
        if (flag.isPresent()) return flag.get();
        if (value.equals("shrink") || value.equals("shrunk") || value.equals("r8")) {
            throw new JkBuildParseException(
                    owner + "." + key + " is a boolean, not \"" + raw + "\"; set `minified = true` for an R8 jar");
        }
        throw new JkBuildParseException(
                owner + "." + key + " must be true or false (got \"" + (raw == null ? "" : raw) + "\")");
    }

    /** Schema-validate each installed plugin's owned table into a {@link PluginConfig}. */
    static Map<String, PluginConfig> parsePluginTables(TomlTable java, List<PluginDescriptor> installed) {
        Map<String, PluginConfig> out = new LinkedHashMap<>();
        for (PluginDescriptor manifest : installed) {
            TomlTable table = java.getTable(manifest.table());
            if (table == null) continue;
            out.put(
                    manifest.id(),
                    PluginTableRegistry.validate(
                            manifest, table, JkBuildParseException.positionOf(java, manifest.table())));
        }
        return out;
    }

    /**
     * When {@code [java.application] minified = true} and no {@code [java.minified]} table is present, inject
     * minified plugin defaults so the packager is available.
     */
    /**
     * {@code minified = true} pulls in the minified plugin's config so the packager is active. The
     * reverse is not implied: a {@code [java.minified]} table configures the minified artifact, it does
     * not ask for one. Saying so is better than building the table's rules into nothing.
     */
    static Map<String, PluginConfig> ensureMinifiedPluginConfigured(
            JkBuild.@Nullable Application application,
            Map<String, PluginConfig> pluginConfigs,
            List<PluginDescriptor> installed) {
        boolean minified = application != null && application.minified();
        if (!minified) {
            if (pluginConfigs.containsKey("minified")) {
                throw new JkBuildParseException("[java.minified] needs `minified = true` under [java.application]");
            }
            return pluginConfigs;
        }
        return ensureMinifiedPluginConfig(pluginConfigs, installed);
    }

    /**
     * Apply a CLI packaging override over a parsed build for this invocation only. Minified pulls
     * in the minified plugin config when the project has none; anything else drops it, so a prior
     * {@code minified = true} or a bare {@code [java.minified]} table cannot still produce an R8 jar for
     * this run.
     */
    public static JkBuild withArtifactOverride(JkBuild build, JkBuildParser.ArtifactOverride override) {
        Objects.requireNonNull(build, "build");
        if (override == null) return build;
        JkBuild next = build.withArtifacts(override.assembly(), override.minified());
        if (!override.minified()) return next.withoutPluginConfig("minified");
        if (next.pluginConfig("minified").isPresent()) return next;
        Map<String, PluginConfig> configs = ensureMinifiedPluginConfig(
                next.pluginConfigs(), PluginTableRegistry.manifestsFor(null, next.plugins()));
        PluginConfig minified = configs.get("minified");
        return minified == null ? next : next.withPluginConfig(minified);
    }

    static Map<String, PluginConfig> ensureMinifiedPluginConfig(
            Map<String, PluginConfig> pluginConfigs, List<PluginDescriptor> installed) {
        if (pluginConfigs.containsKey("minified")) return pluginConfigs;
        PluginDescriptor minified = null;
        for (PluginDescriptor m : installed) {
            if ("minified".equals(m.id()) || "minified".equals(m.table())) {
                minified = m;
                break;
            }
        }
        if (minified == null) {
            minified = PluginTableRegistry.byTable("minified").orElse(null);
        }
        if (minified == null) {
            throw new JkBuildParseException("minified = true: the minified plugin is not installed");
        }
        TomlTable empty = Objects.requireNonNull(Toml.parse("[minified]\n").getTable("minified"));
        Map<String, PluginConfig> out = new LinkedHashMap<>(pluginConfigs);
        out.put(minified.id(), PluginTableRegistry.validate(minified, empty));
        return out;
    }

    /** Parse CLI / wire override: empty → null (no override), {@code fat} / {@code minified}. */
    public static JkBuildParser.@Nullable ArtifactOverride parseArtifactOverride(String raw) {
        if (raw == null || raw.isBlank()) return null;
        return switch (raw.trim().toLowerCase(Locale.ROOT)) {
            case "fat", "true", "assembly" -> new JkBuildParser.ArtifactOverride(true, false);
            case "minified", "min" -> new JkBuildParser.ArtifactOverride(true, true);
            case "off", "false", "none", "thin" -> new JkBuildParser.ArtifactOverride(false, false);
            default -> throw new IllegalArgumentException("unknown artifact override: " + raw + " (want fat|minified)");
        };
    }
}
