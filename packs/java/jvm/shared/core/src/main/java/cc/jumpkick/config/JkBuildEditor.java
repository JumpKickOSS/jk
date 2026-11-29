// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlParseResult;

/**
 * The writer for {@code jk.toml}: surgical line edits that preserve formatting and comments, with
 * every result run back through {@link Toml#parse} by {@link #validated} before it is returned.
 *
 * <p>Scalars are quoted by {@link MinimalToml}, the one TOML encoder, so control characters are
 * escaped rather than rejected by {@code validated} as invalid TOML.
 */
public final class JkBuildEditor {

    /**
     * Any table header, {@code [table]} or {@code [[array.of.tables]]}: where the table before it
     * ends. Every header pattern is matched by {@link #isHeader}, so a trailing comment is allowed.
     */
    private static final Pattern ANY_HEADER = Pattern.compile("^\\s*(\\[[^\\[\\]]+]|\\[\\[[^\\[\\]]+]])\\s*$");

    /** Header line for the {@code [workspace]} table. */
    private static final Pattern WORKSPACE_HEADER = Pattern.compile("^\\s*\\[workspace]\\s*$");

    /** The {@code modules = ...} assignment within {@code [workspace]}. */
    private static final Pattern MODULES_KEY = Pattern.compile("^\\s*modules\\s*=.*$");

    /**
     * A double-quoted string literal element, escapes included. The escape alternative is
     * load-bearing: the writer emits {@link MinimalToml#quote}d values, so a module path carrying a
     * quote is written as {@code "a\\"b"} — and a pattern that stops at the first {@code "} cannot
     * find its own output again, which made {@code removeWorkspaceModule} a silent no-op for it.
     */
    private static final Pattern QUOTED = Pattern.compile("\"((?:[^\"\\\\]|\\\\.)*)\"");

    /** A dependency entry: its bare or quoted key (an import writes {@code "jakarta.inject-api"}) in group 2, then {@code =}. */
    private static final Pattern DEP_ENTRY =
            Pattern.compile("^(\\s*)(\"[^\"]+\"|[A-Za-z][A-Za-z0-9_-]*)(?:\\.[a-zA-Z][a-zA-Z0-9_-]*)?\\s*=.*$");

    /** The entry key {@link #DEP_ENTRY} matched, unquoted. */
    private static String depKey(Matcher m) {
        String key = m.group(2);
        return key.startsWith("\"") ? key.substring(1, key.length() - 1) : key;
    }

    private JkBuildEditor() {}

    /**
     * Add a dependency to the scope section (creates the section if missing). The entry is spelled
     * by {@link #renderDependencyEntry} against the bundled catalog. A table whose keys are already
     * in the manifest writer's order takes the new key in that order; any other table appends it.
     *
     * @param versionLiteral the selector as it should appear in the file: {@code "1.2.3"} pins,
     *     {@code "^1.2.3"} floats
     */
    public static String addDependency(
            String content, Scope scope, String name, String group, String artifact, String versionLiteral) {
        return addDependency(content, scope, name, group, artifact, versionLiteral, LibraryCatalog.bundled());
    }

    /** {@link #addDependency(String, Scope, String, String, String, String)} spelled against {@code catalog}. */
    public static String addDependency(
            String content,
            Scope scope,
            String name,
            String group,
            String artifact,
            String versionLiteral,
            LibraryCatalog catalog) {
        return addDependency(content, scope, name, group, artifact, versionLiteral, null, catalog);
    }

    /**
     * As {@link #addDependency(String, Scope, String, String, String, String, LibraryCatalog)}; a
     * non-null {@code classifier} names the classified jar, which only the inline table can spell:
     *
     * <pre>{@code
     * lwjgl-natives-linux = { group = "org.lwjgl", name = "lwjgl", version = "3.3.6", classifier = "natives-linux" }
     * }</pre>
     */
    public static String addDependency(
            String content,
            Scope scope,
            String name,
            String group,
            String artifact,
            String versionLiteral,
            @Nullable String classifier,
            LibraryCatalog catalog) {
        return addDependency(
                content, scope, scope.tomlSection(), name, group, artifact, versionLiteral, classifier, catalog);
    }

    /**
     * {@link #addDependency(String, Scope, String, String, String, String, String, LibraryCatalog)}
     * into the table at {@code tablePath} instead of the scope's own: a manifest that keeps a
     * language's dependency tables under its table ({@code java.dependencies} in jkd's format).
     */
    public static String addDependency(
            String content,
            Scope scope,
            String tablePath,
            String name,
            String group,
            String artifact,
            String versionLiteral,
            @Nullable String classifier,
            LibraryCatalog catalog) {
        requireWritable(scope);
        validateName(name);
        if (group == null || group.isBlank()) {
            throw new IllegalArgumentException("group must not be blank");
        }
        requireVersionLiteral(versionLiteral);
        if (artifact == null || artifact.isBlank()) artifact = name;
        if (classifier != null && (classifier.isBlank() || classifier.indexOf(':') >= 0)) {
            throw new IllegalArgumentException("classifier must be a non-blank word without `:`");
        }

        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        if (findDepKey(lines, tablePath, name) >= 0) {
            throw new IllegalStateException(tablePath + " already contains \"" + name + "\"");
        }
        String entry = classifier == null
                ? renderDependencyEntry(catalog, name, group, artifact, versionLiteral)
                : renderClassifiedEntry(name, group, artifact, versionLiteral, classifier);
        insertEntry(lines, scope, tablePath, entry);
        return validated(manifest.join());
    }

    /** The inline table for a classified jar: group, name, version and classifier, every key written. */
    private static String renderClassifiedEntry(
            String name, String group, String artifact, String versionLiteral, String classifier) {
        return name + " = { group = " + MinimalToml.quote(group)
                + ", name = " + MinimalToml.quote(artifact)
                + ", version = " + MinimalToml.quote(bareLiteral(versionLiteral))
                + ", classifier = " + MinimalToml.quote(classifier) + " }";
    }

    /** The plugin scope has no manifest table: its rows are the lock's own ({@link ManifestDeps#PLUGIN_TABLE_REFUSED}). */
    private static void requireWritable(Scope scope) {
        if (scope == Scope.PLUGIN) throw new IllegalArgumentException(ManifestDeps.PLUGIN_TABLE_REFUSED);
    }

    /**
     * One dependency entry line, in the one spelling jk writes for a plain Maven coordinate:
     *
     * <ol>
     *   <li>{@code name = "1.2.3"} when {@code catalog} maps {@code name} to exactly this
     *       group:artifact;
     *   <li>{@code name = "group:artifact:1.2.3"} otherwise.
     * </ol>
     *
     * An exact selector is written bare ({@code =1.2.3} becomes {@code 1.2.3}); {@code ^}, {@code ~},
     * ranges and {@code latest} are written as given. The literal {@code managed} leaves the
     * version to the platform: {@code name = "managed"} on a catalog hit, {@code name =
     * "group:artifact"} otherwise. Entries that need more fields (sha256, classifier, optional,
     * features, git, path) are inline tables and are rendered by their own writers.
     */
    public static String renderDependencyEntry(
            LibraryCatalog catalog, String name, String group, String artifact, String versionLiteral) {
        validateName(name);
        if (group == null || group.isBlank()) {
            throw new IllegalArgumentException("group must not be blank");
        }
        requireVersionLiteral(versionLiteral);
        if (artifact == null || artifact.isBlank()) artifact = name;
        String literal = bareLiteral(versionLiteral);
        var hit = catalog.lookup(name);
        boolean catalogHit = hit.isPresent()
                && hit.get().group().equals(group)
                && hit.get().artifact().equals(artifact);
        if (catalogHit) return name + " = " + MinimalToml.quote(literal);
        if (Dependency.MANAGED_KEYWORD.equals(literal)) return name + " = " + MinimalToml.quote(group + ":" + artifact);
        return name + " = " + MinimalToml.quote(group + ":" + artifact + ":" + literal);
    }

    /** The selector as written to the file: an exact {@code =1.2.3} is spelled {@code 1.2.3}. */
    private static String bareLiteral(String versionLiteral) {
        String t = versionLiteral.strip();
        return t.startsWith("=") ? t.substring(1).strip() : t;
    }

    /**
     * Insert {@code entryLine} into the scope's table, creating the table at EOF when absent.
     * Keys already in the manifest writer's order (String order, the order a full rewrite emits)
     * take the new key among them. A table that is not in that order appends, and so does
     * {@code [platform-dependencies]}: its rows stay in declaration order, because the first BOM wins.
     */
    private static List<String> insertEntry(List<String> lines, Scope scope, String entryLine) {
        return insertEntry(lines, scope, scope.tomlSection(), entryLine);
    }

    private static List<String> insertEntry(List<String> lines, Scope scope, String tablePath, String entryLine) {
        int header = findHeader(lines, tableHeader(tablePath));
        if (header < 0) {
            ensureTrailingBlankLine(lines);
            lines.add("[" + tablePath + "]");
            lines.add(entryLine);
            return lines;
        }
        int end = endOfTable(lines, header);
        Matcher fresh = DEP_ENTRY.matcher(entryLine);
        int sorted = fresh.matches() ? sortedInsertAt(lines, header, end, depKey(fresh), scope) : -1;
        int insertAt = sorted;
        if (insertAt < 0) {
            insertAt = end;
            while (insertAt > header + 1 && lines.get(insertAt - 1).isBlank()) insertAt--;
        }
        lines.add(insertAt, entryLine);
        return lines;
    }

    /**
     * Line index for {@code newKey} when the table's keys are strictly increasing, or {@code -1}
     * to append. A comment or blank line stays with the entry that follows it.
     */
    private static int sortedInsertAt(List<String> lines, int header, int end, String newKey, Scope scope) {
        if (scope == Scope.PLATFORM) return -1;
        int prev = -1;
        String prevKey = null;
        int slot = -1;
        for (int i = header + 1; i < end; i++) {
            String line = lines.get(i);
            if (line.isBlank() || line.stripLeading().startsWith("#")) continue;
            Matcher m = DEP_ENTRY.matcher(line);
            if (!m.matches()) return -1;
            String key = depKey(m);
            if (prevKey != null && prevKey.compareTo(key) >= 0) return -1;
            if (slot < 0 && key.compareTo(newKey) > 0) slot = (prev < 0 ? header : prev) + 1;
            prev = i;
            prevKey = key;
        }
        if (prev < 0) return -1;
        return slot >= 0 ? slot : prev + 1;
    }

    /**
     * Add a file-backed (CAS sha256) dependency entry to the scope's dependency section. The extra
     * field keeps this an inline table:
     *
     * <pre>{@code
     * library = { sha256 = "...", group = "...", version = "1.2.3" }
     * }</pre>
     *
     * {@code name} is omitted when {@code artifact} equals {@code library}; the version is written bare.
     */
    public static String addFileDependency(
            String content, Scope scope, String library, String group, String artifact, String version, String sha256) {
        requireWritable(scope);
        validateName(library);
        if (group == null || group.isBlank()) {
            throw new IllegalArgumentException("group must not be blank");
        }
        requireVersionLiteral(version);
        if (sha256 == null || sha256.isBlank()) {
            throw new IllegalArgumentException("sha256 must not be blank");
        }
        if (artifact == null || artifact.isBlank()) artifact = library;

        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        if (findDepKey(lines, scope, library) >= 0) {
            throw new IllegalStateException(scope.tomlSection() + " already contains \"" + library + "\"");
        }

        StringBuilder sb = new StringBuilder(library)
                .append(" = { sha256 = ")
                .append(MinimalToml.quote(sha256))
                .append(", group = ")
                .append(MinimalToml.quote(group));
        if (!artifact.equals(library)) {
            sb.append(", name = ").append(MinimalToml.quote(artifact));
        }
        sb.append(", version = ")
                .append(MinimalToml.quote(bareLiteral(version)))
                .append(" }");
        insertEntry(lines, scope, sb.toString());
        return validated(manifest.join());
    }

    /**
     * Remove a dependency by short {@code name} from its scope section (e.g. {@code [dependencies]}
     * for MAIN, {@code [test-dependencies]} for TEST). Leaves the
     * (possibly now-empty) sub-table in place — minimal blast radius on surrounding formatting.
     *
     * @throws IllegalStateException if the scope or name isn't present.
     */
    public static String removeDependency(String content, Scope scope, String name) {
        return removeDependency(content, scope, scope.tomlSection(), name);
    }

    /** {@link #removeDependency(String, Scope, String)} from the table at {@code tablePath}. */
    public static String removeDependency(String content, Scope scope, String tablePath, String name) {
        requireWritable(scope);
        validateName(name);
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int hit = findDepKey(lines, tablePath, name);
        if (hit < 0) {
            // Determine whether the scope section existed for a better error.
            if (findHeader(lines, tableHeader(tablePath)) < 0) {
                throw new IllegalStateException(tablePath + " not found in jk.toml");
            }
            throw new IllegalStateException("\"" + name + "\" not found in " + tablePath);
        }
        lines.remove(hit);
        return validated(manifest.join());
    }

    /**
     * Append {@code modulePath} to the root manifest's {@code [workspace].modules} array, preserving
     * the array's existing shape (single-line vs multi-line) and any surrounding comments.
     *
     * <p>Idempotent: if the path is already a module the content is returned unchanged. Used by
     * {@code jk new}/{@code jk init}/ {@code jk add <path>} to register a new module, the way {@code
     * cargo new} / {@code uv init} edit the workspace manifest.
     *
     * @throws IllegalStateException if there is no {@code [workspace]} table.
     */
    public static String addWorkspaceModule(String content, String modulePath) {
        return addWorkspaceModule(content, modulePath, false);
    }

    /**
     * Register a workspace module, <em>creating</em> the {@code [workspace]} table if the manifest
     * doesn't have one yet. This is how adding the first module promotes a plain single-project
     * {@code jk.toml} into a workspace root (Cargo/uv semantics). When a {@code [workspace]} table
     * already exists this is identical to {@link #addWorkspaceModule(String, String)}.
     */
    public static String registerWorkspaceModule(String content, String modulePath) {
        return addWorkspaceModule(content, modulePath, true);
    }

    private static String addWorkspaceModule(String content, String modulePath, boolean createTable) {
        if (modulePath == null || modulePath.isBlank()) {
            throw new IllegalArgumentException("module path must not be blank");
        }
        String path = modulePath.replace('\\', '/');

        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int wsHeader = findHeader(lines, WORKSPACE_HEADER);
        if (wsHeader < 0) {
            if (!createTable) {
                throw new IllegalStateException("no [workspace] table in jk.toml");
            }
            // Promote a plain project into a workspace: append a [workspace]
            // table with this module as its first entry.
            ensureTrailingBlankLine(lines);
            lines.add("[workspace]");
            lines.add("modules = [" + MinimalToml.quote(path) + "]");
            return validated(manifest.join());
        }

        int end = endOfTable(lines, wsHeader);
        int modulesLine = -1;
        for (int i = wsHeader + 1; i < end; i++) {
            if (MODULES_KEY.matcher(lines.get(i)).matches()) {
                modulesLine = i;
                break;
            }
        }
        // No modules key yet — add one right under the header, at the header's indent.
        if (modulesLine < 0) {
            String wsIndent = indentOf(lines.get(wsHeader));
            lines.add(wsHeader + 1, wsIndent + "modules = [" + MinimalToml.quote(path) + "]");
            return validated(manifest.join());
        }

        int closeLine = arrayClose(lines, modulesLine, end);

        // Idempotency: collect existing elements across the array's lines. A glob that already
        // covers the new module counts — appending the literal beside `libs/*` would list it twice.
        StringBuilder arrayText = new StringBuilder();
        for (int i = modulesLine; i <= closeLine; i++)
            arrayText.append(code(lines.get(i))).append('\n');
        Matcher q = QUOTED.matcher(arrayText);
        List<String> existing = new ArrayList<>();
        while (q.find()) existing.add(decoded(q));
        if (WorkspaceModules.lists(existing, path)) return content; // already a module

        if (modulesLine == closeLine) {
            insertInlineModule(lines, closeLine, path);
        } else {
            insertMultilineModule(lines, modulesLine, closeLine, path);
        }
        return validated(manifest.join());
    }

    /**
     * Remove {@code modulePath} from the root manifest's {@code [workspace].modules} array,
     * preserving the array's shape. Idempotent: a missing {@code [workspace]} table, missing
     * {@code modules} key, or absent element returns the content unchanged.
     */
    public static String removeWorkspaceModule(String content, String modulePath) {
        if (modulePath == null || modulePath.isBlank()) {
            throw new IllegalArgumentException("module path must not be blank");
        }
        String path = modulePath.replace('\\', '/');

        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int wsHeader = findHeader(lines, WORKSPACE_HEADER);
        if (wsHeader < 0) return content;

        int end = endOfTable(lines, wsHeader);
        int modulesLine = -1;
        for (int i = wsHeader + 1; i < end; i++) {
            if (MODULES_KEY.matcher(lines.get(i)).matches()) {
                modulesLine = i;
                break;
            }
        }
        if (modulesLine < 0) return content;

        int closeLine = arrayClose(lines, modulesLine, end);

        for (int i = modulesLine; i <= closeLine; i++) {
            String line = lines.get(i);
            Matcher q = QUOTED.matcher(code(line)); // a quoted string inside a comment is not an element
            while (q.find()) {
                if (!decoded(q).equals(path)) continue;
                // Cut the quoted element plus one adjacent comma (the following one when present,
                // else the preceding one) so the remaining array stays valid.
                String before = line.substring(0, q.start());
                String after = line.substring(q.end());
                int a = 0;
                while (a < after.length() && Character.isWhitespace(after.charAt(a))) a++;
                if (a < after.length() && after.charAt(a) == ',') {
                    after = after.substring(a + 1);
                    if (after.startsWith(" ")) after = after.substring(1);
                } else {
                    int b = before.length() - 1;
                    while (b >= 0 && Character.isWhitespace(before.charAt(b))) b--;
                    if (b >= 0 && before.charAt(b) == ',') before = before.substring(0, b);
                }
                String rewritten = before + after;
                if (rewritten.isBlank() && i != modulesLine) {
                    lines.remove(i); // element-only line of a multi-line array
                } else {
                    lines.set(i, rewritten);
                }
                return validated(manifest.join());
            }
        }
        return content; // not a registered module — idempotent
    }

    /** Insert {@code "path"} before the {@code ]} on a single-line modules array. */
    private static void insertInlineModule(List<String> lines, int lineIdx, String path) {
        String line = lines.get(lineIdx);
        int close = codeIndexOf(line, ']');
        int j = close - 1;
        while (j >= 0 && Character.isWhitespace(line.charAt(j))) j--;
        char prev = j >= 0 ? line.charAt(j) : '\0';
        String insertion =
                switch (prev) {
                    case '[' -> MinimalToml.quote(path); // empty array
                    case ',' -> " " + MinimalToml.quote(path); // trailing comma already present
                    default -> ", " + MinimalToml.quote(path);
                };
        lines.set(lineIdx, line.substring(0, close) + insertion + line.substring(close));
    }

    /** Insert a new element line just before the {@code ]} of a multi-line array. */
    private static void insertMultilineModule(List<String> lines, int modulesLine, int closeLine, String path) {
        // Ensure the last element line carries a trailing comma, placed before any comment.
        for (int i = closeLine - 1; i >= modulesLine; i--) {
            String line = lines.get(i);
            String code = code(line).stripTrailing();
            if (code.isEmpty()) continue; // blank or comment-only
            if (!code.endsWith(",") && !code.endsWith("[")) {
                lines.set(i, code + "," + line.substring(code.length()).stripTrailing());
            }
            break;
        }
        // Indent like the first element line if there is one, else 4 spaces.
        String indent = modulesLine + 1 < closeLine ? indentOf(lines.get(modulesLine + 1)) : "    ";
        lines.add(closeLine, indent + MinimalToml.quote(path) + ",");
    }

    // --- internals ---------------------------------------------------------

    /**
     * The line carrying the {@code ]} that closes the array opened on {@code modulesLine}; a
     * {@code ]} inside a string or a comment does not count.
     */
    private static int arrayClose(List<String> lines, int modulesLine, int end) {
        for (int i = modulesLine; i < end; i++) {
            if (codeIndexOf(lines.get(i), ']') >= 0) return i;
        }
        throw new IllegalStateException("malformed modules array in [workspace]");
    }

    /** The line that opens the dependency table for {@code scope}, or {@code -1}. */
    private static int findScopeHeader(List<String> lines, Scope scope) {
        return findHeader(lines, tableHeader(scope.tomlSection()));
    }

    /** Find the line index of the dep entry named {@code name} in {@code scope}, or {@code -1}. */
    private static int findDepKey(List<String> lines, Scope scope, String name) {
        return findDepKey(lines, scope.tomlSection(), name);
    }

    private static int findDepKey(List<String> lines, String tablePath, String name) {
        int header = findHeader(lines, tableHeader(tablePath));
        if (header < 0) return -1;
        int end = endOfTable(lines, header);
        for (int i = header + 1; i < end; i++) {
            String line = lines.get(i);
            Matcher m = DEP_ENTRY.matcher(line);
            if (m.matches() && depKey(m).equals(name)) return i;
        }
        return -1;
    }

    /**
     * Return the index of the next top-level header after {@code headerLine}, or {@code
     * lines.size()}.
     */
    private static int endOfTable(List<String> lines, int headerLine) {
        for (int i = headerLine + 1; i < lines.size(); i++) {
            if (isHeader(ANY_HEADER, lines.get(i))) return i;
        }
        return lines.size();
    }

    /**
     * The first TOML string literal (basic {@code "…"} or literal {@code '…'}) with its quotes,
     * capturing the opening quote in group 1 and the body in group 2.
     */
    private static final Pattern FIRST_STRING = Pattern.compile("(\")((?:[^\"\\\\]|\\\\.)*)\"|(')([^']*)'");

    /** The {@code version = "…"} pair inside an inline table; the literal is group 2. */
    private static final Pattern TABLE_VERSION =
            Pattern.compile("(\\bversion\\s*=\\s*)(\"(?:[^\"\\\\]|\\\\.)*\"|'[^']*')");

    /**
     * Rewrite the version of the dependency {@code name} in {@code scope} in place, keeping the
     * entry's spelling: a catalog one-liner stays a one-liner, a {@code group:artifact:version}
     * string keeps its coordinate, an inline table keeps every other key and any trailing comment.
     *
     * @param versionLiteral the selector as it should appear in the file, e.g. {@code 1.2.3}
     * @throws IllegalStateException when the entry is absent, or carries no version to rewrite
     *     (path, git, workspace, or versionless coordinate)
     */
    public static String setDependencyVersion(String content, Scope scope, String name, String versionLiteral) {
        return setDependencyVersion(content, scope.tomlSection(), name, versionLiteral);
    }

    /** {@link #setDependencyVersion} for {@code workspace.dependencies}. */
    public static String setWorkspaceDependencyVersion(String content, String name, String versionLiteral) {
        return setDependencyVersion(content, "workspace.dependencies", name, versionLiteral);
    }

    /**
     * {@link #setDependencyVersion} for the dependency table at {@code tablePath}, matched as
     * written: {@code workspace.dependencies}, or a variant value's {@code
     * variants.<dimension>.<value>.dependencies}.
     */
    public static String setDependencyVersion(String content, String tablePath, String name, String versionLiteral) {
        requireName(name);
        requireVersionLiteral(versionLiteral);
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int headerLine = findHeader(lines, tableHeader(tablePath));
        if (headerLine < 0) throw new IllegalStateException("[" + tablePath + "] not found in jk.toml");
        int end = endOfTable(lines, headerLine);
        for (int i = headerLine + 1; i < end; i++) {
            Matcher m = DEP_ENTRY.matcher(lines.get(i));
            if (m.matches() && depKey(m).equals(name)) {
                lines.set(i, rewriteVersion(lines.get(i), tablePath + "." + name, versionLiteral));
                return validated(manifest.join());
            }
        }
        throw new IllegalStateException("\"" + name + "\" not found in [" + tablePath + "]");
    }

    private static void requireVersionLiteral(String versionLiteral) {
        if (versionLiteral == null || versionLiteral.isBlank()) {
            throw new IllegalArgumentException("version must not be blank");
        }
    }

    /**
     * One entry line with its version replaced. A string value is either a catalog selector
     * (replaced whole) or a coordinate (third field replaced); a table value has its {@code version}
     * pair replaced.
     */
    private static String rewriteVersion(String line, String displayPath, String versionLiteral) {
        int eq = line.indexOf('=');
        if (eq < 0) throw new IllegalStateException(displayPath + " is not a dependency entry");
        String before = line.substring(0, eq + 1);
        String after = line.substring(eq + 1);
        String rhs = after.stripLeading();
        if (rhs.startsWith("{")) {
            Matcher m = TABLE_VERSION.matcher(after);
            if (!m.find()) {
                throw new IllegalStateException(
                        displayPath + " has no `version` to rewrite (git, path, sha256 or platform-managed)");
            }
            return keepCommentColumn(
                    line,
                    before
                            + after.substring(0, m.start(2))
                            + MinimalToml.quote(versionLiteral)
                            + after.substring(m.end(2)));
        }
        Matcher m = FIRST_STRING.matcher(after);
        if (!m.find() || m.start() != after.length() - rhs.length()) {
            throw new IllegalStateException(displayPath + " has no version to rewrite");
        }
        String value = m.group(1) != null ? MinimalToml.unquote(m.group()) : m.group(4);
        String replacement;
        if (ManifestDeps.isPathShorthand(value) || ManifestDeps.isGitUrlShorthand(value)) {
            throw new IllegalStateException(displayPath + " is a path or git dependency; it has no version to rewrite");
        } else if (Dependency.MANAGED_KEYWORD.equals(value)) {
            throw new IllegalStateException(
                    displayPath + " is managed; its version comes from a BOM or [managed-dependencies]");
        } else if (value.indexOf(':') >= 0) {
            String[] parts = value.split(":", 3);
            if (parts.length < 3) {
                throw new IllegalStateException(displayPath
                        + ": `"
                        + value
                        + "` has no version; it comes from a BOM in [platform-dependencies]");
            }
            replacement = parts[0] + ":" + parts[1] + ":" + versionLiteral;
        } else {
            replacement = versionLiteral;
        }
        return keepCommentColumn(
                line,
                before + after.substring(0, m.start()) + MinimalToml.quote(replacement) + after.substring(m.end()));
    }

    /**
     * {@code edited} with its trailing comment back at the column it held in {@code original}, so a
     * hand-aligned block stays aligned when a value changes width. A value too wide for the old
     * column keeps one space before the {@code #}.
     */
    private static String keepCommentColumn(String original, String edited) {
        int was = codeIndexOf(original, '#');
        int now = codeIndexOf(edited, '#');
        if (was < 0 || now < 0 || was == now) return edited;
        String code = edited.substring(0, now).stripTrailing();
        return code + " ".repeat(Math.max(was - code.length(), 1)) + edited.substring(now);
    }

    /** A name an existing entry may carry: any non-blank key, quoted in the file when it must be. */
    private static void requireName(String name) {
        if (name == null || name.isBlank()) throw new IllegalArgumentException("dependency name must not be blank");
    }

    private static void validateName(String name) {
        if (name == null || name.isBlank()) {
            throw new IllegalArgumentException("dependency name must not be blank");
        }
        // Bare-key character class per TOML: [A-Za-z0-9_-]+. We additionally
        // require a leading letter to keep the rendered TOML free of quoting.
        if (!name.matches("[A-Za-z][A-Za-z0-9_-]*")) {
            throw new IllegalArgumentException("dependency name must match [A-Za-z][A-Za-z0-9_-]* (got: " + name + ")");
        }
    }

    /**
     * The manifest key a dependency gets when none is named: {@code artifactId} with each character
     * a bare key cannot hold written as {@code -} ({@code spark-sql_2.13} → {@code spark-sql_2-13}),
     * and {@code lib-} in front of one that does not start with a letter.
     */
    public static String handleFor(String artifactId) {
        String key = artifactId.replaceAll("[^A-Za-z0-9_-]", "-");
        return !key.isEmpty() && Character.isLetter(key.charAt(0)) && key.charAt(0) < 128 ? key : "lib-" + key;
    }

    /**
     * Set {@code [application].assembly} and {@code minified} surgically. Artifacts are additive,
     * so both keys are written independently; a minified build also carries {@code assembly = true}
     * because the R8 jar is built beside the fat one. Requires an existing {@code [application]}
     * table with {@code main}; other keys are left intact.
     */
    public static String setArtifacts(String content, boolean assembly, boolean minified) {
        String next = setApplicationFlag(content, "assembly", assembly || minified);
        return setApplicationFlag(next, "minified", minified);
    }

    /** Write {@code key = true} under {@code [application]}, or remove the key when false. */
    private static String setApplicationFlag(String content, String key, boolean value) {
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        Pattern flagKey = Pattern.compile("^(\\s*)" + Pattern.quote(key) + "\\s*=");
        int header = findHeader(lines, tableHeader("application"));
        String assignment = value ? key + " = true" : null;
        if (header < 0) {
            if (assignment == null) return content; // nothing to remove
            throw new IllegalArgumentException("[application].main is required before setting " + key);
        }
        int end = endOfTable(lines, header);
        int existing = -1;
        for (int i = header + 1; i < end; i++) {
            if (flagKey.matcher(lines.get(i)).find()) {
                existing = i;
                break;
            }
        }
        if (assignment == null) {
            if (existing >= 0) lines.remove(existing);
            return validated(manifest.join());
        }
        String line = assignment;
        if (existing >= 0) {
            Matcher m = flagKey.matcher(lines.get(existing));
            if (m.find()) line = m.group(1) + assignment;
            lines.set(existing, line);
        } else {
            int insertAt = end;
            while (insertAt > header + 1 && lines.get(insertAt - 1).isBlank()) insertAt--;
            lines.add(insertAt, line);
        }
        return validated(manifest.join());
    }

    /**
     * Rewrite the string value of {@code key} in the table {@code [tablePath]} in place, keeping the
     * author's spacing and any trailing comment; the header is matched as written, so a dotted path
     * ({@code protobuf.grpc-java}) names a sub-table.
     *
     * @throws IllegalStateException when the table or the key is absent, or the key's value is not a
     *     string
     */
    public static String setTableString(String content, String tablePath, String key, String value) {
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int headerLine = findHeader(lines, tableHeader(tablePath));
        if (headerLine < 0) throw new IllegalStateException("[" + tablePath + "] not found in jk.toml");
        int end = endOfTable(lines, headerLine);
        Pattern entry = Pattern.compile("^([ \\t]*)" + Pattern.quote(key) + "([ \\t]*=[ \\t]*)");
        for (int i = headerLine + 1; i < end; i++) {
            Matcher m = entry.matcher(lines.get(i));
            if (!m.find()) continue;
            String rest = lines.get(i).substring(m.end());
            Matcher literal = FIRST_STRING.matcher(rest);
            if (!literal.find() || literal.start() != 0) {
                throw new IllegalStateException("[" + tablePath + "] " + key + " is not a string");
            }
            lines.set(
                    i,
                    keepCommentColumn(
                            lines.get(i), m.group() + MinimalToml.quote(value) + rest.substring(literal.end())));
            return validated(manifest.join());
        }
        throw new IllegalStateException("[" + tablePath + "] has no `" + key + "` to rewrite");
    }

    /**
     * Rewrite the value of {@code key} in the table {@code [tablePath]} in place with {@code value},
     * already TOML-encoded as for {@link #setRootScalar}, keeping the author's spacing and any
     * trailing comment.
     *
     * @throws IllegalStateException when the table or the key is absent
     */
    public static String setTableScalar(String content, String tablePath, String key, String value) {
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int headerLine = findHeader(lines, tableHeader(tablePath));
        if (headerLine < 0) throw new IllegalStateException("[" + tablePath + "] not found in jk.toml");
        int end = endOfTable(lines, headerLine);
        Pattern entry = Pattern.compile("^([ \\t]*)" + Pattern.quote(key) + "([ \\t]*=[ \\t]*)");
        for (int i = headerLine + 1; i < end; i++) {
            Matcher m = entry.matcher(lines.get(i));
            if (!m.find()) continue;
            String comment = trailingComment(lines.get(i).substring(m.end()));
            lines.set(i, keepCommentColumn(lines.get(i), m.group() + value + comment));
            return validated(manifest.join());
        }
        throw new IllegalStateException("[" + tablePath + "] has no `" + key + "` to rewrite");
    }

    /**
     * Set a root-level scalar key, creating it when absent and replacing its value when present.
     *
     * <p>Insertion position is the whole point: a bare key written after a {@code [table]} header
     * lands <em>inside</em> that table, so a new key goes before the first header (or at the end of
     * a manifest that has none). {@code value} is already TOML-encoded — {@link MinimalToml#quote}
     * for a string, {@link String#valueOf} for a number or boolean — and the result is
     * {@link #validated}, so a caller cannot write a manifest jk will not read back.
     */
    public static String setRootScalar(String content, String key, String value) {
        if (key == null || !key.matches("[A-Za-z][A-Za-z0-9_-]*")) {
            throw new IllegalArgumentException("root key must match [A-Za-z][A-Za-z0-9_-]* (got: " + key + ")");
        }
        String assignment = key + " = " + value;
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        // Groups 1 and 2 keep the author's indent and their `=` column: a hand-aligned manifest
        // stays aligned across an edit.
        Pattern rootKey = Pattern.compile("^([ \\t]*)" + Pattern.quote(key) + "([ \\t]*)=");
        for (int i = 0; i < lines.size(); i++) {
            if (isHeader(ANY_HEADER, lines.get(i))) break; // past the root section
            String line = lines.get(i);
            Matcher m = rootKey.matcher(line);
            if (m.find()) {
                String comment = trailingComment(line.substring(m.end()));
                lines.set(i, keepCommentColumn(line, m.group(1) + key + m.group(2) + "= " + value + comment));
                return validated(manifest.join());
            }
        }
        int firstHeader = findHeader(lines, ANY_HEADER);
        if (firstHeader < 0) firstHeader = lines.size();
        while (firstHeader > 0 && lines.get(firstHeader - 1).isBlank()) firstHeader--;
        lines.add(firstHeader, assignment);
        return validated(manifest.join());
    }

    /**
     * The {@code # …} comment trailing a value, with its leading whitespace, or {@code ""}. A
     * {@code #} inside a quoted value is part of the value, so quoting is tracked rather than
     * assumed away — this is a formatting-preserving editor and silently eating a user's note
     * would be the same class of loss as reflowing their file.
     */
    private static String trailingComment(String afterEquals) {
        int hash = codeIndexOf(afterEquals, '#');
        return hash < 0 ? "" : "  " + afterEquals.substring(hash).strip();
    }

    /**
     * The index of the first {@code ch} on {@code line} that is TOML code: outside a basic or
     * literal string and before any comment. {@code -1} when there is none.
     */
    private static int codeIndexOf(String line, char ch) {
        boolean basic = false;
        boolean literal = false;
        for (int i = 0; i < line.length(); i++) {
            char c = line.charAt(i);
            if (c == '\\' && basic) {
                i++; // an escaped character cannot close the string
            } else if (c == '"' && !literal) {
                basic = !basic;
            } else if (c == '\'' && !basic) {
                literal = !literal;
            } else if (basic || literal) {
                continue;
            } else if (c == ch) {
                return i;
            } else if (c == '#') {
                return -1;
            }
        }
        return -1;
    }

    /** {@code line} up to its trailing comment; a {@code #} inside a string is kept. */
    private static String code(String line) {
        int hash = codeIndexOf(line, '#');
        return hash < 0 ? line : line.substring(0, hash);
    }

    /** The leading whitespace of {@code line}. */
    private static String indentOf(String line) {
        return line.substring(0, line.length() - line.stripLeading().length());
    }

    /** The header pattern for the table {@code [tablePath]}, matched by {@link #isHeader}. */
    private static Pattern tableHeader(String tablePath) {
        return Pattern.compile("^\\s*\\[" + Pattern.quote(tablePath) + "]\\s*$");
    }

    /** Whether {@code line} is the header {@code pattern} names; a trailing comment after the {@code ]} is allowed. */
    private static boolean isHeader(Pattern pattern, String line) {
        return pattern.matcher(code(line)).matches();
    }

    /** The first line that is the header {@code pattern} names, or {@code -1}. */
    private static int findHeader(List<String> lines, Pattern pattern) {
        for (int i = 0; i < lines.size(); i++) {
            if (isHeader(pattern, lines.get(i))) return i;
        }
        return -1;
    }

    /** The element a {@link #QUOTED} match names, decoded by the one TOML codec. */
    private static String decoded(Matcher quotedElement) {
        return MinimalToml.unquote(quotedElement.group());
    }

    private static String validated(String text) {
        TomlParseResult result = Toml.parse(text);
        if (result.hasErrors()) {
            throw new IllegalStateException(
                    "edit produced invalid TOML: " + result.errors().getFirst().getMessage());
        }
        return text;
    }

    /**
     * The manifest as lines without their terminators, plus the terminator its first line uses, so
     * a CRLF file is written back as CRLF with the edit as the only difference. A last line that
     * has no terminator is given one.
     */
    private record Lines(List<String> lines, String terminator) {

        static Lines split(String content) {
            List<String> lines = new ArrayList<>();
            String terminator = "\n";
            int start = 0;
            for (int i = 0; i < content.length(); i++) {
                if (content.charAt(i) != '\n') continue;
                int end = i > start && content.charAt(i - 1) == '\r' ? i - 1 : i;
                if (lines.isEmpty() && end < i) terminator = "\r\n";
                lines.add(content.substring(start, end));
                start = i + 1;
            }
            if (start < content.length()) lines.add(content.substring(start));
            return new Lines(lines, terminator);
        }

        String join() {
            StringBuilder sb = new StringBuilder();
            for (String line : lines) sb.append(line).append(terminator);
            return sb.toString();
        }
    }

    private static void ensureTrailingBlankLine(List<String> lines) {
        if (lines.isEmpty()) return;
        if (!lines.getLast().isBlank()) {
            lines.add("");
        }
    }
}
