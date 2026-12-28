// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.JkBuildParser.*;
import static cc.jumpkick.config.TomlTableReader.optionalString;
import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.JavadocMode;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.Layout;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ProjectInherit;
import cc.jumpkick.model.SourcesMode;
import cc.jumpkick.model.ToolchainSpec;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.VersionFloors;
import java.util.EnumSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Pattern;
import org.jspecify.annotations.NullMarked;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlTable;

/**
 * Top-level project identity keys on {@code jk.toml} for {@link JkBuildParser}: name, inheritance,
 * JDK/language versions. Keys live at the root (not under a {@code [project]} table).
 */
@NullMarked
public final class ManifestProject {

    private ManifestProject() {}

    /**
     * Key position is load-bearing in TOML: an identity key typed below a table header is a member
     * of that table, not of the project. When a required key is missing from {@code owner} but sits
     * directly under one of its tables, the error says where it went; the bare "missing" message sent
     * people hunting for a typo in a key that was right there.
     */
    private static String strandedHint(TomlTable owner, String prefix, String key) {
        for (String table : owner.keySet()) {
            if (!(owner.get(List.of(table)) instanceof TomlTable t)) continue;
            boolean pack = prefix.isEmpty() && table.equals(JavaTable.NAME);
            // [java] version is the Java level.
            boolean own = pack && key.equals(JavaTable.VERSION);
            if (!own && t.contains(key) && !(t.get(key) instanceof TomlTable)) {
                return strandedSuffix(key, prefix + table);
            }
            String nested = pack ? strandedHint(t, JavaTable.key(""), key) : "";
            if (!nested.isEmpty()) return nested;
        }
        return "";
    }

    /** The three keys that make a project itself; a dependency cannot be called any of them. */
    static final Set<String> IDENTITY_KEYS = Set.of("name", "group", "version");

    private static String strandedSuffix(String key, String table) {
        return "; found it under [" + table + "], move it "
                + (key.equals("group") ? "to [" + JavaTable.NAME + "]" : "above the first table");
    }

    /** The whole error for an identity key found as a member of {@code table}. */
    static String strandedIdentity(String key, String table) {
        return missing(key) + strandedSuffix(key, table);
    }

    private static String missing(String key) {
        return "jk.toml is missing required key `" + path(key) + "`";
    }

    /** {@code key}, one of the project's, as a path from the manifest's root. */
    private static String path(String key) {
        return key.equals("group") ? JavaTable.key(key) : key;
    }

    /**
     * @param workspaceRoot when true, omitted optional fields keep local defaults (no inherit);
     *     group/name/version stay required and concrete. When false (module or standalone), omitted
     *     fields other than {@code name} and {@code description} mark workspace inheritance —
     *     members resolve them from the root; standalones drop optional inherits and still require
     *     concrete group+version (or fail if those were omitted).
     */
    static Project parseProject(TomlTable root, boolean workspaceRoot) {
        // name is the module identity — never workspace-inherited (Cargo package.name rule).
        if (root.isTable("name")) {
            throw new JkBuildParseException("name cannot use workspace = true; each module needs its own name");
        }
        if (!root.contains("name")) {
            throw new JkBuildParseException(missing("name") + strandedHint(root, "", "name"));
        }
        return parseProject(root, requireString(root, "name", "name"), workspaceRoot);
    }

    /**
     * What a workspace root's manifest sets for its members: a root that is no project itself may
     * have no name, and leaves pending whatever it does not write.
     */
    static Project parseShared(TomlTable root) {
        return parseProject(root, "workspace-root", false);
    }

    private static Project parseProject(TomlTable root, String name, boolean workspaceRoot) {
        TomlTable java = JavaTable.of(root);
        EnumSet<ProjectInherit> inherits = EnumSet.noneOf(ProjectInherit.class);

        String group = parseInheritableString(java, "group", ProjectInherit.GROUP, inherits, workspaceRoot);

        String version = parseInheritableString(root, "version", ProjectInherit.VERSION, inherits, workspaceRoot);

        ToolchainSpec jdkSpec;
        boolean declaresJdk = java.contains("jdk");
        if (inherits(java, "jdk") || (!workspaceRoot && !declaresJdk)) {
            inherits.add(ProjectInherit.JDK);
            jdkSpec = ToolchainSpec.NONE;
        } else {
            jdkSpec = parseJdkToolchain(java);
        }

        ToolchainSpec nodeSpec = parseNodeToolchain(java);
        if (nodeSpec == null) {
            nodeSpec = ToolchainSpec.NONE;
            if (!workspaceRoot) inherits.add(ProjectInherit.NODE);
        }

        int level;
        if (inherits(java, JavaTable.VERSION) || (!workspaceRoot && !java.contains(JavaTable.VERSION))) {
            inherits.add(ProjectInherit.JAVA);
            level = 0;
        } else {
            level = parseJavaRelease(java);
            requireCompilableRelease(level);
        }
        checkJdk(java, level);

        VersionSelector kotlin;
        if (inherits(java, "kotlin") || (!workspaceRoot && !java.contains("kotlin"))) {
            inherits.add(ProjectInherit.KOTLIN);
            kotlin = null;
        } else {
            kotlin = parseKotlinVersion(java);
        }

        VersionSelector groovy;
        if (inherits(java, "groovy") || (!workspaceRoot && !java.contains("groovy"))) {
            inherits.add(ProjectInherit.GROOVY);
            groovy = null;
        } else {
            groovy = parseGroovyVersion(java);
        }

        VersionSelector scala;
        if (inherits(java, "scala") || (!workspaceRoot && !java.contains("scala"))) {
            inherits.add(ProjectInherit.SCALA);
            scala = null;
        } else {
            scala = parseScalaVersion(java);
        }

        // sources = true → PUBLISH; sources = "always" → ALWAYS; absent/false → DISABLED
        // description is special: omit stays null (no auto-inherit). Explicit description.workspace = true ok.
        SourcesMode sourcesMode;
        if (inherits(java, "sources") || (!workspaceRoot && !java.contains("sources"))) {
            inherits.add(ProjectInherit.SOURCES);
            sourcesMode = SourcesMode.DISABLED;
        } else {
            Object sourcesRaw = java.get("sources");
            if ("always".equalsIgnoreCase(sourcesRaw instanceof String s ? s : "")) {
                sourcesMode = SourcesMode.ALWAYS;
            } else if (Boolean.TRUE.equals(sourcesRaw)) {
                sourcesMode = SourcesMode.PUBLISH;
            } else {
                sourcesMode = SourcesMode.DISABLED;
            }
        }

        // javadoc = false → DISABLED; "strict" → STRICT; true → LENIENT; absent → PUBLISH
        JavadocMode javadocMode;
        if (inherits(java, "javadoc") || (!workspaceRoot && !java.contains("javadoc"))) {
            inherits.add(ProjectInherit.JAVADOC);
            javadocMode = JavadocMode.PUBLISH;
        } else {
            javadocMode = parseJavadocMode(java.get("javadoc"));
        }

        String description;
        if (isWorkspaceInherit(root, "description", "description")) {
            inherits.add(ProjectInherit.DESCRIPTION);
            description = null;
        } else {
            // Omitted description stays unset — never auto-inherits from the workspace root.
            description = optionalString(root, "description", "description");
        }

        boolean m2integration = parseM2Integration(java, workspaceRoot, inherits);
        InstallDestination installDestination = parseInstallDestination(java, workspaceRoot, inherits);

        Layout layout;
        if (inherits(java, "layout") || (!workspaceRoot && !java.contains("layout"))) {
            inherits.add(ProjectInherit.LAYOUT);
            layout = Layout.AUTO;
        } else if (java.contains("layout")) {
            String layoutRaw = optionalString(java, "layout", "java.layout");
            try {
                layout = Layout.parse(layoutRaw);
            } catch (IllegalArgumentException e) {
                throw new JkBuildParseException(e.getMessage());
            }
        } else {
            layout = Layout.AUTO;
        }

        String jdk = jdkSpec.resolverSpec(level);
        if (jdk.isEmpty()) jdk = null;
        return new Project(
                group,
                name,
                version,
                jdk,
                level,
                kotlin,
                groovy,
                scala,
                sourcesMode,
                javadocMode,
                description,
                m2integration,
                installDestination,
                layout,
                inherits,
                jdkSpec,
                nodeSpec);
    }

    /** A jdk of a lower major than the Java level cannot build it; a higher one builds that level on it. */
    static void checkJdk(TomlTable java, int level) {
        if (level > 0 && java.isTable("jdk") && !inherits(java, "jdk")) parseJdkToolchain(java, level);
    }

    /**
     * {@code javadoc}: {@code false} → never, {@code "strict"} → every build with doclint on, {@code
     * true} → every build, absent → only when published or asked for.
     */
    static JavadocMode parseJavadocMode(@Nullable Object raw) {
        if (raw == null) return JavadocMode.PUBLISH;
        if (raw instanceof Boolean b) return b ? JavadocMode.LENIENT : JavadocMode.DISABLED;
        if (raw instanceof String str) {
            if ("strict".equalsIgnoreCase(str.trim())) return JavadocMode.STRICT;
            if (EnvValues.parseBool(str).orElse(true) == Boolean.FALSE) return JavadocMode.DISABLED;
        }
        return JavadocMode.LENIENT;
    }

    /**
     * {@code [java.m2] integration} (default true). A module may inherit the whole table ({@code [java.m2]
     * workspace = true}) or the key.
     */
    private static boolean parseM2Integration(TomlTable java, boolean workspaceRoot, EnumSet<ProjectInherit> inherits) {
        if (java.contains("m2") && !java.isTable("m2")) {
            throw new JkBuildParseException("`java.m2` must be a table — use [java.m2] with an integration key");
        }
        TomlTable m2 = java.isTable("m2") ? java.getTable("m2") : null;
        if (m2 != null) {
            for (String k : m2.keySet()) {
                if (!"integration".equals(k) && !"workspace".equals(k)) {
                    throw new JkBuildParseException("[java.m2] unknown key `" + k + "` — expected integration");
                }
            }
        }
        if (m2 != null && m2.contains("workspace") && inherits(java, "m2")) {
            if (m2.contains("integration")) {
                throw new JkBuildParseException("[java.m2] sets both workspace = true and integration; drop one");
            }
            inherits.add(ProjectInherit.M2INTEGRATION);
            return true;
        }
        boolean present = m2 != null && m2.contains("integration");
        if ((m2 != null && isWorkspaceInherit(m2, "integration", "java.m2.integration"))
                || (!workspaceRoot && !present)) {
            inherits.add(ProjectInherit.M2INTEGRATION);
            return true;
        }
        if (m2 == null || !present) return true;
        Boolean value = m2.get(List.of("integration")) instanceof Boolean b ? b : null;
        if (value == null) {
            throw new JkBuildParseException("[java.m2].integration must be true or false");
        }
        return value;
    }

    /**
     * {@code [java.install] destination}: {@code "m2"} or {@code "jk"}. Null when unset, which defers to the
     * machine's choice: {@code JK_INSTALL_DESTINATION}, then {@code
     * config.toml}, then {@code "m2"} under {@code [m2] integration = "share"}, else {@code "jk"}. A
     * member that names none inherits its workspace root's.
     */
    private static @Nullable InstallDestination parseInstallDestination(
            TomlTable java, boolean workspaceRoot, EnumSet<ProjectInherit> inherits) {
        if (java.contains("install") && !java.isTable("install")) {
            throw new JkBuildParseException(
                    "`java.install` must be a table; use [java.install] with a " + InstallDestination.KEY + " key");
        }
        TomlTable install = java.getTable("install");
        if (install != null) rejectUnknownKeys(install, List.of(InstallDestination.KEY), "[java.install]");
        boolean present = install != null && install.contains(InstallDestination.KEY);
        if ((install != null
                        && isWorkspaceInherit(
                                install, InstallDestination.KEY, "java.install." + InstallDestination.KEY))
                || (!workspaceRoot && !present)) {
            inherits.add(ProjectInherit.INSTALL_DESTINATION);
            return null;
        }
        if (install == null || !present) return null;
        String word = String.valueOf(install.get(List.of(InstallDestination.KEY)));
        return InstallDestination.parse(word)
                .orElseThrow(() -> new JkBuildParseException(
                        "[java.install] " + InstallDestination.KEY + " must be \"m2\" or \"jk\", not `" + word + "`"));
    }

    /**
     * String project field that may be concrete, {@code field.workspace = true}, or omitted (member
     * → inherit; root → error if required).
     */
    static String parseInheritableString(
            TomlTable owner,
            String key,
            ProjectInherit inherit,
            EnumSet<ProjectInherit> inherits,
            boolean workspaceRoot) {
        String path = path(key);
        if (isWorkspaceInherit(owner, key, path)) {
            if (workspaceRoot) {
                throw new JkBuildParseException(
                        "workspace root cannot use " + path + ".workspace = true; set " + path + " directly");
            }
            inherits.add(inherit);
            return Project.VERSION_FROM_WORKSPACE;
        }
        if (!owner.contains(key)) {
            // Members: omit -> inherit. Roots: omit of group/version -> error.
            if (!workspaceRoot) {
                inherits.add(inherit);
                return Project.VERSION_FROM_WORKSPACE;
            }
            throw new JkBuildParseException(
                    missing(key) + strandedHint(owner, key.equals("group") ? JavaTable.NAME + "." : "", key));
        }
        String value = owner.get(List.of(key)) instanceof String s ? s : null;
        if (value == null) {
            throw new JkBuildParseException(path + " must be a string (e.g. \"1.0.0\") or `{ workspace = true }`");
        }
        if (value.isBlank()) {
            throw new JkBuildParseException(path + " must not be blank");
        }
        return value;
    }

    /**
     * Cargo-style {@code field.workspace = true} / {@code field = { workspace = true }}, {@code
     * path} being the field's path from the manifest's root. Only the boolean {@code true} is legal;
     * extra keys are rejected.
     */
    private static boolean isWorkspaceInherit(TomlTable owner, String key, String path) {
        if (!owner.contains(key) || !owner.isTable(key)) return false;
        TomlTable t = owner.getTable(key);
        // A table without workspace is the key's own table form (jdk = { vendor = … }), read by its parser.
        if (t != null && !t.contains("workspace")) return false;
        Boolean ws = t != null && t.get(List.of("workspace")) instanceof Boolean b ? b : null;
        if (t == null || !Boolean.TRUE.equals(ws)) {
            throw new JkBuildParseException(path + ".workspace can only be `true`; or set " + path + " directly");
        }
        for (String k : t.keySet()) {
            if (!"workspace".equals(k)) {
                throw new JkBuildParseException(path + " = { workspace = true } takes no other keys, not `" + k + "`");
            }
        }
        return true;
    }

    /** {@link #isWorkspaceInherit} for {@code key} of {@code [java]}. */
    private static boolean inherits(TomlTable java, String key) {
        return isWorkspaceInherit(java, key, JavaTable.key(key));
    }

    /**
     * The {@code jdk} table, the one spelling of a project's JDK vendor and version: {@code jdk = {
     * vendor = "corretto", version = "21", required = true }}. {@code vendor} and {@code version} are
     * each optional; {@code version} is a major ({@code "21"}), an exact build ({@code "25.0.4.1"})
     * or a floor within one major ({@code ">=25.0.5"}); {@code required} (default false) makes the
     * table binding for which JDK builds the project and which cached results serve it, where by
     * default it is a suggestion; any other value is refused, naming the table to write. Absent →
     * {@link ToolchainSpec#NONE}.
     * {@code javaLevel} is the module's {@code java}, which a {@code jdk} of a lower major contradicts.
     */
    static ToolchainSpec parseJdkToolchain(TomlTable java) {
        return parseJdkToolchain(java, 0);
    }

    static ToolchainSpec parseJdkToolchain(TomlTable java, int javaLevel) {
        return parseJdkTable(java, "jdk", "java.jdk", "corretto", javaLevel);
    }

    /** The table at {@code key} of {@code parent}, named {@code label} in errors: vendor, version, required. */
    private static ToolchainSpec parseJdkTable(
            TomlTable parent, String key, String label, String vendorExample, int javaLevel) {
        if (!parent.contains(key)) return ToolchainSpec.NONE;
        if (!parent.isTable(key)) {
            throw JkBuildParseException.at(
                    parent, key, label + " must be a table: " + key + " = { vendor = \"…\", version = \"…\" }");
        }
        TomlTable table = parent.getTable(key);
        if (table == null) return ToolchainSpec.NONE;
        for (String k : table.keySet()) {
            if (!Set.of("vendor", "version", "required").contains(k)) {
                throw new JkBuildParseException(label + " takes vendor, version and required, not `" + k + "`");
            }
        }
        String vendor = table.contains("vendor")
                ? scalarSpec(table, "vendor", label + ".vendor", '"' + vendorExample + '"')
                : null;
        String version = table.contains("version") ? scalarSpec(table, "version", label + ".version", "\"21\"") : null;
        Object req = table.get("required");
        if (req != null && !(req instanceof Boolean))
            throw new JkBuildParseException(label + ".required must be true or false");
        boolean required = Boolean.TRUE.equals(req);
        ToolchainSpec spec;
        try {
            spec = JdkTable.spec(label, vendor, version, required);
        } catch (IllegalArgumentException e) {
            throw new JkBuildParseException(e.getMessage());
        }
        int major = version == null ? 0 : JdkTable.major(version);
        if (major > 0) requireSupportedMajor(label, major);
        if (javaLevel > 0 && major > 0 && major < javaLevel) {
            throw new JkBuildParseException(label + ".version = \"" + version + "\" is JDK " + major
                    + ", below [java] version = " + javaLevel
                    + ": a JDK cannot build a level above its own; raise the jdk version or lower the Java level");
        }
        return spec;
    }

    /**
     * The Node.js version: {@code node = 24} at the root, or {@code version} inside a {@code [java.node]}
     * table (TOML allows one or the other). A major is a floor, a point release a suggestion, a
     * leading {@code =} an exact pin, {@code lts} the newest Active LTS; Node has no vendor axis.
     * {@code null} when this manifest declares none, or marks it {@code workspace = true}.
     */
    static @Nullable ToolchainSpec parseNodeToolchain(TomlTable java) {
        String raw;
        if (java.isTable("node")) {
            TomlTable node = java.getTable("node");
            if (node == null) return null;
            boolean inherit = node.contains("workspace");
            if (inherit && !Boolean.TRUE.equals(node.get("workspace"))) {
                throw new JkBuildParseException("[java.node] workspace must be `true` (the only legal value)");
            }
            raw = scalarSpec(node, "version", "[java.node] version", "24 or \"=24.21.0\"");
            if (inherit && raw != null) {
                throw new JkBuildParseException("[java.node] sets both version and workspace = true — keep one");
            }
        } else {
            raw = scalarSpec(java, "node", "java.node", "24 or \"=24.21.0\"");
        }
        if (raw == null) return null;
        if (raw.startsWith("=") && raw.indexOf('.') < 0) {
            throw new JkBuildParseException(
                    "node = \"" + raw + "\": an exact pin needs a full version, e.g. \"=24.21.0\"");
        }
        ToolchainSpec spec;
        try {
            spec = ToolchainSpec.parse("node", raw);
        } catch (IllegalArgumentException e) {
            throw new JkBuildParseException(e.getMessage());
        }
        if (!spec.vendor().isEmpty()) {
            throw new JkBuildParseException("node takes a version, not a vendor: node = \"" + raw
                    + "\" — write node = 24, \"24.21.0\", \"=24.21.0\" or \"lts\"");
        }
        String v = spec.version();
        boolean lts = "lts".equalsIgnoreCase(v);
        if (!v.isEmpty() && !lts && (ToolchainSpec.isKeyword(v) || Project.majorOf(v) <= 0)) {
            throw new JkBuildParseException(
                    "node must be a version or lts, e.g. 24, \"=24.21.0\" or \"lts\", got \"" + raw + "\"");
        }
        return spec;
    }

    /**
     * {@code [java.native]}'s {@code graal} table: the GraalVM the image is linked with, in the
     * {@code jdk} table's three keys. Absent → {@link ToolchainSpec#NONE}.
     */
    static ToolchainSpec parseGraalToolchain(TomlTable native_) {
        return parseJdkTable(native_, "graal", "java.native.graal", "graalvm-ce", 0);
    }

    /**
     * {@code [java] version}, the Java level, is either an unquoted TOML integer or a quoted numeric string
     * (coerced). Absent → {@code 0} ({@code javaRelease} falls back to the {@code jdk} major).
     */
    static int parseJavaRelease(TomlTable java) {
        if (!java.contains(JavaTable.VERSION)) return 0;
        Object raw = java.get(JavaTable.VERSION);
        long value;
        if (raw instanceof Long l) {
            value = l;
        } else if (raw instanceof String s) {
            try {
                value = Long.parseLong(s.trim());
            } catch (NumberFormatException e) {
                throw JkBuildParseException.at(
                        java, JavaTable.VERSION, "[java] version must be an integer, got: \"" + s + "\"");
            }
        } else if (raw instanceof TomlTable) {
            throw JkBuildParseException.at(
                    java,
                    JavaTable.VERSION,
                    "[java] version is the language level, a plain integer (version = 25);"
                            + " a JDK vendor or version goes on jdk = { vendor = \"corretto\", version = \"21\" }");
        } else {
            throw JkBuildParseException.at(java, JavaTable.VERSION, "[java] version must be an integer");
        }
        if (value < 0 || value > Integer.MAX_VALUE) {
            throw JkBuildParseException.at(java, JavaTable.VERSION, "[java] version out of range: " + value);
        }
        return (int) value;
    }

    /** One toolchain key as text: unquoted int or string. Null when absent/blank. */
    private static @Nullable String scalarSpec(TomlTable table, String key, String pathLabel, String exampleHint) {
        if (!table.contains(key)) return null;
        Object raw = table.get(key);
        String spec;
        if (raw instanceof Long l) {
            spec = Long.toString(l);
        } else if (raw instanceof String s) {
            spec = s.trim();
        } else {
            throw new JkBuildParseException(pathLabel + " must be a string, e.g. " + exampleHint);
        }
        return spec.isEmpty() ? null : spec;
    }

    /**
     * {@code kotlin} is a Kotlin compiler version selector (string) in the dependency version
     * grammar: bare {@code 2.5.0} pins, {@code ^2.4} floats within the line. Absent → {@code null}
     * (a Java project).
     */
    static @Nullable VersionSelector parseKotlinVersion(TomlTable java) {
        if (!java.contains("kotlin")) return null;
        String raw = java.get(List.of("kotlin")) instanceof String s ? s : null;
        if (raw == null) {
            throw new JkBuildParseException("java.kotlin must be a version string, e.g. \"2.5.0\"");
        }
        if (raw.isBlank()) return null;
        return atLeastFloor(
                ManifestSelectors.checked(VersionSelector.parse(raw), java, "kotlin", "java.kotlin"),
                java,
                LanguageCompiler.KOTLIN);
    }

    /**
     * {@code groovy} is a Groovy compiler version selector (string) in the dependency version
     * grammar: bare {@code 6.0.2} pins, {@code ^6} floats within the line. Absent → {@code null}
     * (not a Groovy project).
     */
    static @Nullable VersionSelector parseGroovyVersion(TomlTable java) {
        if (!java.contains("groovy")) return null;
        String raw = java.get(List.of("groovy")) instanceof String s ? s : null;
        if (raw == null) {
            throw new JkBuildParseException("java.groovy must be a version string, e.g. \"6.0.2\"");
        }
        if (raw.isBlank()) return null;
        return atLeastFloor(
                ManifestSelectors.checked(VersionSelector.parse(raw), java, "groovy", "java.groovy"),
                java,
                LanguageCompiler.GROOVY);
    }

    /**
     * {@code scala} is a Scala compiler version selector (string) in the dependency version
     * grammar: bare {@code 3.10.1} pins, {@code ^3} floats within the line. Absent → {@code null}
     * (not a Scala project).
     */
    static @Nullable VersionSelector parseScalaVersion(TomlTable java) {
        if (!java.contains("scala")) return null;
        String raw = java.get(List.of("scala")) instanceof String s ? s : null;
        if (raw == null) {
            throw new JkBuildParseException("java.scala must be a version string, e.g. \"3.10.1\"");
        }
        if (raw.isBlank()) return null;
        return atLeastFloor(
                ManifestSelectors.checked(VersionSelector.parse(raw), java, "scala", "java.scala"),
                java,
                LanguageCompiler.SCALA);
    }

    /** The first numbers of a version, which name a line of releases and none of them. */
    private static final Pattern LINE = Pattern.compile("\\d+(\\.\\d+)?");

    /**
     * {@code selector}, refused at its key when it is no version, when it names a line where a release
     * belongs ({@code groovy = "5"}: a bare version is that very one), or when every release it admits
     * is older than jk's compile path drives.
     */
    private static VersionSelector atLeastFloor(VersionSelector selector, TomlTable java, LanguageCompiler compiler) {
        String version = switch (selector) {
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Caret c -> c.version();
            case VersionSelector.Tilde t -> t.version();
            default -> null;
        };
        String wrong = null;
        if (version != null && (version.isEmpty() || !Character.isDigit(version.charAt(0)))) {
            wrong = " is not a version; write one such as " + compiler.key() + " = \"" + compiler.standard() + "\"";
        } else if (selector instanceof VersionSelector.Exact exact
                && LINE.matcher(exact.version()).matches()) {
            String line = (exact.version().indexOf('.') < 0 ? "^" : "~") + exact.version();
            wrong = VersionFloors.below(VersionSelector.parse(line), compiler.floor())
                    ? compiler.tooOld()
                    : " names no release; for the newest " + exact.version() + ".x write " + compiler.key() + " = \""
                            + line + "\"";
        } else if (VersionFloors.below(selector, compiler.floor())) {
            wrong = compiler.tooOld();
        }
        if (wrong == null) return selector;
        throw JkBuildParseException.at(
                java,
                compiler.key(),
                "[" + JavaTable.NAME + "]." + compiler.key() + " = \"" + selector.raw() + "\"" + wrong);
    }

    /**
     * jk runs on JDK 17 and above (LTS + latest). Reject an older {@code jdk} at parse time so users
     * learn the constraint up front instead of in the middle of a resolve.
     */
    static void requireSupportedMajor(String path, int value) {
        if (value == 0) return;
        if (value < JavaRelease.FLOOR) {
            throw new JkBuildParseException(
                    path + " = " + value + " is not supported; JumpKick needs JDK " + JavaRelease.FLOOR + " or later");
        }
    }

    /**
     * {@code java} is a {@code --release} the toolchain JDK cross-compiles for: a level below jk's
     * floor parses, and the build says once what it is doing with it; a level no current javac has a
     * release for is refused.
     */
    static void requireCompilableRelease(int value) {
        if (value == 0) return;
        if (value < JavaRelease.OLDEST) {
            throw new JkBuildParseException(
                    "[java] version = " + value + " is too old for javac; the oldest is " + JavaRelease.OLDEST);
        }
    }
}
