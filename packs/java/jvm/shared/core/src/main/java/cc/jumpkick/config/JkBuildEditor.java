// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.List;
import java.util.function.UnaryOperator;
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
        return addDependency(content, scope, name, group, artifact, versionLiteral, null, LibraryCatalog.bundled());
    }

    /**
     * As {@link #addDependency(String, Scope, String, String, String, String)}; a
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
        if (findDepKey(lines, scope, name) >= 0) {
            throw new IllegalStateException(scope.tomlTable() + " already contains \"" + name + "\"");
        }
        String entry = classifier == null
                ? renderDependencyEntry(catalog, name, group, artifact, versionLiteral)
                : renderClassifiedEntry(name, group, artifact, versionLiteral, classifier);
        insertEntry(lines, scope, entry);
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
     * {@code [java.platform-dependencies]}: its rows stay in declaration order, because the first BOM wins.
     */
    private static List<String> insertEntry(List<String> lines, Scope scope, String entryLine) {
        String tablePath = scope.tomlTable();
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
     * Remove a dependency by short {@code name} from its scope section (e.g. {@code [java.dependencies]}
     * for MAIN, {@code [java.test-dependencies]} for TEST). Leaves the
     * (possibly now-empty) sub-table in place — minimal blast radius on surrounding formatting.
     *
     * @throws IllegalStateException if the scope or name isn't present.
     */
    public static String removeDependency(String content, Scope scope, String name) {
        requireWritable(scope);
        String tablePath = scope.tomlTable();
        validateName(name);
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int hit = findDepKey(lines, scope, name);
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

    // --- internals ---------------------------------------------------------

    /** Find the line index of the dep entry named {@code name} in {@code scope}, or {@code -1}. */
    private static int findDepKey(List<String> lines, Scope scope, String name) {
        int header = findHeader(lines, tableHeader(scope.tomlTable()));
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
        return setDependencyVersion(content, scope.tomlTable(), name, versionLiteral);
    }

    /**
     * {@link #setDependencyVersion} for the dependency table at {@code tablePath}, matched as
     * written: {@code workspace.java.dependencies}, or a variant value's {@code
     * java.variants.<dimension>.<value>.dependencies}.
     */
    public static String setDependencyVersion(String content, String tablePath, String name, String versionLiteral) {
        requireVersionLiteral(versionLiteral);
        return editEntry(
                content, tablePath, name, line -> rewriteVersion(line, tablePath + "." + name, versionLiteral));
    }

    /** Puts {@code entry}, a whole line, where the table at {@code tablePath} has its entry {@code name}. */
    public static String setDependencyEntry(String content, String tablePath, String name, String entry) {
        return editEntry(content, tablePath, name, line -> entry);
    }

    private static String editEntry(String content, String tablePath, String name, UnaryOperator<String> edit) {
        requireName(name);
        Lines manifest = Lines.split(content);
        List<String> lines = manifest.lines();
        int headerLine = findHeader(lines, tableHeader(tablePath));
        if (headerLine < 0) throw new IllegalStateException("[" + tablePath + "] not found in jk.toml");
        int end = endOfTable(lines, headerLine);
        for (int i = headerLine + 1; i < end; i++) {
            Matcher m = DEP_ENTRY.matcher(lines.get(i));
            if (m.matches() && depKey(m).equals(name)) {
                lines.set(i, edit.apply(lines.get(i)));
                return validated(manifest.join());
            }
        }
        throw new IllegalStateException("\"" + name + "\" not found in [" + tablePath + "]");
    }

    /** Whether the entry {@code name} of the table at {@code tablePath} writes a version {@link #setDependencyVersion} can change. */
    public static boolean versionWritten(String content, String tablePath, String name) {
        List<String> lines = Lines.split(content).lines();
        int header = findHeader(lines, tableHeader(tablePath));
        if (header < 0) return false;
        for (int i = header + 1, end = endOfTable(lines, header); i < end; i++) {
            Matcher m = DEP_ENTRY.matcher(lines.get(i));
            if (!m.matches() || !depKey(m).equals(name)) continue;
            try {
                rewriteVersion(lines.get(i), tablePath + "." + name, "0");
                return true;
            } catch (IllegalStateException none) {
                return false;
            }
        }
        return false;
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
                    displayPath + " is managed; its version comes from a BOM or [java.managed-dependencies]");
        } else if (value.indexOf(':') >= 0) {
            String[] parts = value.split(":", 3);
            if (parts.length < 3) {
                throw new IllegalStateException(displayPath
                        + ": `"
                        + value
                        + "` has no version; it comes from a BOM in [java.platform-dependencies]");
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
