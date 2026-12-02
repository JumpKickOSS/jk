// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.Predicate;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Android is not built by this release (the owner's decision of 2026-12-01 for 0.70.0; planned
 * after it, docs/roadmap.md decision 7): an import of a Gradle build that Gradle would build as
 * Android is refused whole, naming the Android projects. What Gradle would build decides, not what
 * mentions the Android Gradle Plugin:
 *
 * <ul>
 *   <li>Before Gradle runs ({@link #appliedRefusal}): the projects certain to apply an Android
 *       plugin by their scripts alone. Those are the root and each project the settings script
 *       includes unconditionally (an {@code include} at its top level, not inside a block such as an
 *       {@code if}), whose build script applies an Android plugin in its {@code plugins {}} block
 *       (by id, {@code kotlin("android")} or a version catalog alias) without {@code apply false},
 *       or with a top-level {@code apply plugin:} / {@code apply(plugin = …)}. A version catalog
 *       entry, an {@code apply false} declaration, {@code pluginManagement} and a project included
 *       under a condition are not applications: Gradle decides those.
 *   <li>After Gradle evaluated the build ({@link #inModel}): the projects Gradle includes and
 *       applies an Android plugin to (convention plugins included).
 *   <li>When Gradle could not evaluate it ({@link #mentioned}): a build whose scripts or catalogs
 *       declare the Android Gradle Plugin at all is refused rather than half read by the scanner.
 * </ul>
 */
public final class GradleAndroid {

    private GradleAndroid() {}

    /** Why: the sentence every Android refusal carries (jk-examples' Android scenarios match it). */
    public static final String NOT_BUILT = "Android is not built by this release of JumpKick";

    /** What to do meanwhile, after the reason. */
    public static final String MEANWHILE = "build it with Gradle and the Android Gradle Plugin meanwhile;"
            + " Android is planned after the first release (docs/roadmap.md, decision 7)";

    /** An import refused because Gradle would build some of it as Android; the message is the refusal. */
    public static final class Refused extends IOException {
        private static final long serialVersionUID = 1L;

        Refused(String message) {
            super(message);
        }
    }

    /** The plugin ids that make a project Android (the lint plugin, which JVM projects apply, is not one). */
    static final Set<String> IDS = Set.of(
            "com.android.application",
            "com.android.library",
            "com.android.test",
            "com.android.dynamic-feature",
            "com.android.feature",
            "com.android.instantapp",
            "com.android.asset-pack",
            "com.android.asset-pack-bundle",
            "com.android.fused-library",
            "com.android.kotlin.multiplatform.library",
            "org.jetbrains.kotlin.android",
            "kotlin-android",
            "android",
            "android-library");

    /** AGP's plugin classes by simple name, as the id a build script names. */
    private static final Map<String, String> CLASS_IDS = Map.of(
            "AppPlugin", "com.android.application",
            "LibraryPlugin", "com.android.library",
            "TestPlugin", "com.android.test",
            "DynamicFeaturePlugin", "com.android.dynamic-feature",
            "AssetPackPlugin", "com.android.asset-pack",
            "FusedLibraryPlugin", "com.android.fused-library",
            "KotlinMultiplatformAndroidPlugin", "com.android.kotlin.multiplatform.library",
            "KotlinAndroidPluginWrapper", "org.jetbrains.kotlin.android");

    /** Any mention of the Android Gradle Plugin: an id, its artifact or the conventional catalog alias. */
    private static final Pattern MENTION = Pattern.compile(
            "[\"']com\\.android\\.(application|library|test|dynamic-feature|asset-pack|kotlin\\.multiplatform\\.library)[\"']"
                    + "|\\bcom\\.android\\.tools\\.build:gradle\\b"
                    + "|\\blibs\\.plugins\\.android\\.(application|library|test|dynamic\\.feature)\\b");

    private static final Pattern INCLUDE = Pattern.compile("(?<![\\w.$])include(?![\\w$])");
    private static final Pattern PLUGINS_BLOCK = Pattern.compile("(?<![\\w.$])plugins\\s*\\{");
    private static final Pattern LITERAL = Pattern.compile("\"([^\"\\\\]*)\"|'([^'\\\\]*)'");
    private static final Pattern APPLY_FALSE = Pattern.compile("\\bapply\\s*\\(?\\s*false\\b");
    private static final Pattern KOTLIN_ANDROID = Pattern.compile("\\bkotlin\\s*\\(\\s*\"android\"\\s*\\)");
    private static final Pattern ACCESSOR =
            Pattern.compile("(?<![\\w.])([A-Za-z_]\\w*)\\s*\\.\\s*plugins\\s*\\.\\s*([A-Za-z_][\\w.]*)");
    private static final Pattern CONVENTIONAL_ALIAS =
            Pattern.compile("android\\.(application|library|test|dynamic\\.feature)(\\..*)?");
    private static final Pattern APPLY_PLUGIN = Pattern.compile(
            "(?<![\\w.])apply\\s*\\(?\\s*plugin\\s*[:=]\\s*[\"']([^\"']+)[\"']"
                    + "|(?<![\\w.])(?:project\\s*\\.\\s*)?(?:pluginManager|plugins)\\s*\\.\\s*apply\\s*\\(\\s*[\"']([^\"']+)[\"']");

    /** Directories a Gradle build's sources never live in. */
    private static final Set<String> SKIP =
            Set.of(".git", ".gradle", "build", "node_modules", ".idea", OutputDirs.TARGET);

    // ---- the refusals ----

    /**
     * The refusal of an import of the build at {@code buildRoot} whose scripts alone show it applies
     * an Android plugin to a project Gradle certainly includes, or {@code null}. A read only.
     */
    public static @Nullable String appliedRefusal(Path buildRoot) throws IOException {
        List<String> applied = applied(buildRoot);
        return applied.isEmpty() ? null : refusal("Android plugins applied to " + named(applied));
    }

    /** The refusal of an import whose evaluated model has the Android projects {@code projects}. */
    static String modelRefusal(List<String> projects) {
        return refusal("Gradle applies Android plugins to " + named(projects));
    }

    /** The refusal of an import Gradle could not evaluate ({@code why}) that declares the plugin in {@code files}. */
    static String unevaluatedRefusal(String why, List<String> files) {
        String reason = why.length() > 300 ? why.substring(0, 300) + "…" : why;
        return refusal("Gradle could not evaluate the build (" + reason + ") and it declares the Android Gradle"
                + " Plugin in " + named(files));
    }

    private static String refusal(String where) {
        return "jk import: not imported: " + NOT_BUILT + " (" + where + "), so nothing was imported or written:"
                + " keep building it with Gradle and the Android Gradle Plugin meanwhile; Android is planned after"
                + " the first release (docs/roadmap.md, decision 7)";
    }

    private static String named(List<String> items) {
        int shown = Math.min(items.size(), 5);
        return String.join(", ", items.subList(0, shown))
                + (items.size() > shown ? " and " + (items.size() - shown) + " more" : "");
    }

    // ---- after Gradle: the model ----

    /** Each project of {@code model} Gradle applies an Android plugin to, as {@code :path (ids)}. */
    static List<String> inModel(GradleModel model) {
        List<String> out = new ArrayList<>();
        for (GradleModel.Project p : model.projects()) {
            Set<String> ids = new TreeSet<>();
            boolean android = false;
            for (String id : p.plugins()) {
                if (IDS.contains(id)) {
                    ids.add(id);
                    android = true;
                }
            }
            for (String cls : p.pluginClasses()) {
                String simple = cls.substring(cls.lastIndexOf('.') + 1);
                boolean agp = cls.startsWith("com.android.") && !simple.contains("Lint") && !cls.contains(".lint.");
                if (!agp && !simple.equals("KotlinAndroidPluginWrapper")) continue;
                android = true;
                String id = CLASS_IDS.get(simple);
                if (id != null) ids.add(id);
            }
            if (android) out.add(project(p.path()) + (ids.isEmpty() ? "" : " (" + String.join(", ", ids) + ")"));
        }
        return out;
    }

    private static String project(String path) {
        return path.equals(":") ? "the root project" : path;
    }

    // ---- before Gradle: the scripts ----

    /**
     * The projects of the build at {@code buildRoot} certain to apply an Android plugin, as
     * {@code :path (ids, in dir/build.gradle.kts)}: the root and each project included at the
     * settings script's top level, by its build script's {@code plugins {}} block or top-level
     * {@code apply}. Empty for a build without one.
     */
    static List<String> applied(Path buildRoot) throws IOException {
        List<String> out = new ArrayList<>();
        if (!Files.isDirectory(buildRoot)) return out;
        Map<String, String> aliases = catalogAliases(buildRoot);
        Map<String, String> projects = new LinkedHashMap<>();
        projects.put(":", "");
        Path settings = GradleBuildImport.settingsIn(buildRoot);
        if (settings != null) projects.putAll(unconditionalIncludes(read(settings)));
        for (Map.Entry<String, String> e : projects.entrySet()) {
            Path dir = e.getValue().isEmpty() ? buildRoot : buildRoot.resolve(e.getValue());
            Path script = GradleBuildImport.buildScriptIn(dir);
            if (script == null) continue;
            Set<String> ids = appliedIds(read(script), aliases);
            if (ids.isEmpty()) continue;
            String file = buildRoot.relativize(script).toString().replace('\\', '/');
            out.add(project(e.getKey()) + " (" + String.join(", ", ids) + ", in " + file + ")");
        }
        return out;
    }

    /**
     * The projects a settings script includes at its top level, path → root-relative directory:
     * an {@code include} inside a block (an {@code if}, a loop, a closure) is Gradle's to decide.
     */
    static Map<String, String> unconditionalIncludes(String settings) {
        String code = code(settings);
        String text = uncommented(settings);
        Map<String, String> out = new LinkedHashMap<>();
        Matcher m = INCLUDE.matcher(code);
        while (m.find()) {
            if (depth(code, m.start()) != 0) continue;
            int i = m.end();
            while (i < code.length() && (code.charAt(i) == ' ' || code.charAt(i) == '\t')) i++;
            int end;
            if (i < code.length() && code.charAt(i) == '(') {
                end = closing(code, i, '(', ')');
            } else {
                end = i;
                while (true) {
                    int nl = code.indexOf('\n', end);
                    if (nl < 0) {
                        end = code.length();
                        break;
                    }
                    if (!code.substring(end, nl).strip().endsWith(",")) {
                        end = nl;
                        break;
                    }
                    end = nl + 1;
                }
            }
            Matcher lit = LITERAL.matcher(text.substring(i, end));
            while (lit.find()) {
                String path = lit.group(1) != null ? lit.group(1) : lit.group(2);
                if (path == null || path.isBlank() || path.contains("$")) continue;
                String gradlePath = path.startsWith(":") ? path : ":" + path;
                out.put(gradlePath, gradlePath.substring(1).replace(':', '/'));
            }
        }
        return out;
    }

    /**
     * The Android plugin ids a build script certainly applies: in its top-level {@code plugins {}}
     * block without {@code apply false}, or with a top-level {@code apply}. {@code aliases} maps a
     * catalog accessor ({@code libs.plugins.android.application}) to its plugin id.
     */
    static Set<String> appliedIds(String script, Map<String, String> aliases) {
        String code = code(script);
        String text = uncommented(script);
        Set<String> ids = new LinkedHashSet<>();
        Matcher block = PLUGINS_BLOCK.matcher(code);
        while (block.find()) {
            if (depth(code, block.start()) != 0) continue;
            int open = block.end() - 1;
            int close = closing(code, open, '{', '}');
            for (String statement :
                    text.substring(open + 1, Math.max(open + 1, close)).split("[\n;]")) {
                if (APPLY_FALSE.matcher(statement).find()) continue;
                ids.addAll(androidIn(statement, aliases));
            }
        }
        Matcher apply = APPLY_PLUGIN.matcher(text);
        while (apply.find()) {
            if (depth(code, apply.start()) != 0) continue;
            String id = apply.group(1) != null ? apply.group(1) : apply.group(2);
            if (id != null && IDS.contains(id)) ids.add(id);
        }
        return ids;
    }

    /** The Android plugin ids one {@code plugins {}} statement names. */
    private static Set<String> androidIn(String statement, Map<String, String> aliases) {
        Set<String> ids = new LinkedHashSet<>();
        Matcher lit = LITERAL.matcher(statement);
        while (lit.find()) {
            String s = lit.group(1) != null ? lit.group(1) : lit.group(2);
            if (s != null && IDS.contains(s) && !s.equals("android") && !s.equals("android-library")) ids.add(s);
        }
        if (KOTLIN_ANDROID.matcher(statement).find()) ids.add("org.jetbrains.kotlin.android");
        Matcher acc = ACCESSOR.matcher(statement);
        while (acc.find()) {
            String catalog = acc.group(1);
            String path = acc.group(2);
            String id = null;
            boolean known = false;
            // The longest prefix of the accessor a catalog of that name declares (`.get()` and the like follow it).
            for (String p = path; !p.isEmpty(); p = p.contains(".") ? p.substring(0, p.lastIndexOf('.')) : "") {
                String key = catalog + "." + p;
                if (aliases.containsKey(key)) {
                    id = aliases.get(key);
                    break;
                }
            }
            for (String k : aliases.keySet()) known |= k.startsWith(catalog + ".");
            if (id == null && !known && CONVENTIONAL_ALIAS.matcher(path).matches())
                id = "com.android." + path.split("\\.")[1].replace("dynamic", "dynamic-feature");
            if (id != null && IDS.contains(id)) ids.add(id);
        }
        return ids;
    }

    /**
     * The plugin aliases of the version catalogs under {@code gradle/}, as {@code <catalog>.<key>}
     * (the key's {@code -} and {@code _} as {@code .}, the accessor's form) → plugin id; a catalog
     * is named by its file ({@code libs.versions.toml} → {@code libs}).
     */
    static Map<String, String> catalogAliases(Path buildRoot) throws IOException {
        Map<String, String> out = new LinkedHashMap<>();
        Path dir = buildRoot.resolve("gradle");
        if (!Files.isDirectory(dir)) return out;
        List<Path> catalogs = new ArrayList<>();
        PathUtil.forEachChild(dir, (f, attrs) -> {
            if (attrs.isRegularFile() && f.getFileName().toString().endsWith(".versions.toml")) catalogs.add(f);
            return true;
        });
        catalogs.sort(null);
        Pattern entry = Pattern.compile("^\\s*([A-Za-z0-9_.-]+)\\s*=\\s*(.*)$");
        Pattern id = Pattern.compile("\\bid\\s*=\\s*\"([^\"]+)\"");
        for (Path f : catalogs) {
            String name = f.getFileName().toString();
            name = name.substring(0, name.length() - ".versions.toml".length());
            String section = "";
            for (String line : read(f).split("\n")) {
                String t = line.strip();
                if (t.startsWith("[")) {
                    section = t.replaceAll("[\\[\\]\\s]", "");
                    continue;
                }
                if (!section.equals("plugins")) continue;
                Matcher m = entry.matcher(line);
                if (!m.matches()) continue;
                String value = m.group(2).strip();
                String pluginId = null;
                Matcher i = id.matcher(value);
                if (i.find()) pluginId = i.group(1);
                else if (value.startsWith("\"") && value.length() > 1) {
                    String v = value.substring(1, Math.max(1, value.indexOf('"', 1)));
                    pluginId = v.contains(":") ? v.substring(0, v.indexOf(':')) : v;
                }
                if (pluginId != null)
                    out.put(name + "." + m.group(1).replace('-', '.').replace('_', '.'), pluginId);
            }
        }
        return out;
    }

    // ---- when Gradle could not evaluate ----

    /**
     * The files under {@code buildRoot} (Gradle scripts, and the version catalogs under
     * {@code gradle/}) that mention the Android Gradle Plugin at all, relative to it.
     */
    static List<String> mentioned(Path buildRoot) throws IOException {
        List<String> found = new ArrayList<>();
        if (!Files.isDirectory(buildRoot)) return found;
        Predicate<Path> deep = PathUtil.deeperThan(buildRoot, 12);
        PathUtil.forEachReadableFile(
                buildRoot,
                d -> deep.test(d)
                        || (!d.equals(buildRoot)
                                && d.getFileName() != null
                                && SKIP.contains(d.getFileName().toString())),
                (f, attrs) -> {
                    String n = f.getFileName().toString();
                    boolean script = n.endsWith(".gradle") || n.endsWith(".gradle.kts");
                    boolean catalog = n.endsWith(".versions.toml")
                            && f.getParent() != null
                            && f.getParent().getFileName() != null
                            && f.getParent().getFileName().toString().equals("gradle");
                    if ((script || catalog)
                            && attrs.size() < (4 << 20)
                            && MENTION.matcher(read(f)).find())
                        found.add(buildRoot.relativize(f).toString().replace('\\', '/'));
                });
        found.sort(null);
        return found;
    }

    // ---- the script text ----

    private static String read(Path f) throws IOException {
        return new String(Files.readAllBytes(f), StandardCharsets.UTF_8);
    }

    /** {@code text} with comments blanked (newlines kept): positions are the original's. */
    static String uncommented(String text) {
        return scan(text, false);
    }

    /** {@code text} with comments and every string's contents blanked (quotes kept): braces are code's. */
    static String code(String text) {
        return scan(text, true);
    }

    private static String scan(String text, boolean blankStrings) {
        char[] out = text.toCharArray();
        int n = out.length;
        int i = 0;
        while (i < n) {
            char c = text.charAt(i);
            if (c == '/' && i + 1 < n && text.charAt(i + 1) == '/') {
                while (i < n && text.charAt(i) != '\n') out[i++] = ' ';
            } else if (c == '/' && i + 1 < n && text.charAt(i + 1) == '*') {
                int end = text.indexOf("*/", i + 2);
                end = end < 0 ? n : end + 2;
                for (; i < end; i++) if (out[i] != '\n') out[i] = ' ';
            } else if (c == '"' || c == '\'') {
                boolean triple = i + 2 < n && text.charAt(i + 1) == c && text.charAt(i + 2) == c;
                int start = i + (triple ? 3 : 1);
                int end = stringEnd(text, start, c, triple);
                if (blankStrings) for (int k = start; k < end; k++) if (out[k] != '\n') out[k] = ' ';
                i = Math.min(n, end + (triple ? 3 : 1));
            } else {
                i++;
            }
        }
        return new String(out);
    }

    /** Where the string whose contents start at {@code i} ends (its closing quote), templates skipped. */
    private static int stringEnd(String text, int i, char quote, boolean triple) {
        int n = text.length();
        while (i < n) {
            char c = text.charAt(i);
            if (c == '\\') {
                i += 2;
            } else if (c == '$' && quote == '"' && i + 1 < n && text.charAt(i + 1) == '{') {
                int depth = 0;
                for (i++; i < n; i++) {
                    char d = text.charAt(i);
                    if (d == '{') depth++;
                    else if (d == '}' && --depth == 0) break;
                }
                i++;
            } else if (c == quote
                    && (!triple || text.startsWith(String.valueOf(quote).repeat(3), i))) {
                return i;
            } else if (c == '\n' && !triple) {
                return i;
            } else {
                i++;
            }
        }
        return n;
    }

    /** The brace depth of {@code code} at {@code at}. */
    private static int depth(String code, int at) {
        int d = 0;
        for (int i = 0; i < at; i++) {
            char c = code.charAt(i);
            if (c == '{') d++;
            else if (c == '}' && d > 0) d--;
        }
        return d;
    }

    /** The position of the bracket closing the one at {@code open}, or the end of {@code code}. */
    private static int closing(String code, int open, char o, char c) {
        int d = 0;
        for (int i = open; i < code.length(); i++) {
            char ch = code.charAt(i);
            if (ch == o) d++;
            else if (ch == c && --d == 0) return i;
        }
        return code.length();
    }
}
