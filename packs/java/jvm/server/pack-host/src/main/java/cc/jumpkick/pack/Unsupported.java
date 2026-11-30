// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildLogicStems;
import cc.jumpkick.config.BuildLogicToml;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * What this pack does not build yet, by the manifest key or table that asks for it (in jk's flat
 * spelling; under {@code [java]} in jkd's), and by the sources a module holds. Nothing is built
 * as plain Java in silence:
 *
 * <ul>
 *   <li>{@link Effect#NOT_BUILT}: a language other than Java the pack does not compile ({@link
 *       Langs#compiles}: Kotlin, Scala, Groovy, by key or by sources), a generator, a framework battery or a build plugin. Building the module as plain
 *       Java would give classes or a jar that are not what the module is, so it is planned no
 *       actions and reported as an error naming each table: the job fails, never green with the
 *       module unbuilt.
 *   <li>{@link Effect#BUILT_WITHOUT}: an extra artifact or check (a native image, jlink, an OCI
 *       image, a war, javadoc and sources jars, a Node step, lint, licence policy). The module's
 *       classes and jar are right, so it is built, with a warning that names what is missing.
 * </ul>
 *
 * Each entry is a jk battery whose steps live in jk's engine and have no action form here yet.
 */
final class Unsupported {

    private Unsupported() {}

    /** What becomes of a module that asks for an entry. */
    enum Effect {
        NOT_BUILT,
        BUILT_WITHOUT
    }

    /** One thing a module asks for that the pack does not do: the key or table, and why. */
    record Finding(String table, Effect effect, String message) {}

    /** The languages beside Java jk compiles, by their source extension. */
    static final Map<String, String> LANGUAGES = Map.of(".kt", "kotlin", ".scala", "scala", ".groovy", "groovy");

    /** Keys and tables of jk's model the pack does not build, in jk's flat spelling. */
    static final Map<String, Finding> KEYS = keys();

    private static Map<String, Finding> keys() {
        Map<String, Finding> t = new LinkedHashMap<>();
        notBuilt(t, "kotlin", "Kotlin is not compiled by the Java pack yet");
        notBuilt(t, "kotlin-plugins", "Kotlin compiler plugins are not run by the Java pack yet");
        notBuilt(t, "scala", "Scala is not compiled by the Java pack yet");
        notBuilt(t, "groovy", "Groovy is not compiled by the Java pack yet");
        notBuilt(t, "multi-release", "multi-release jars (versioned sources) are not built by the Java pack yet");
        notBuilt(t, "variants", "build variants are not built by the Java pack yet");
        notBuilt(t, "plugins", "third-party build plugins are not run by the Java pack yet");
        built(t, "native", "the native image is built by `jk native` only (it takes minutes and gigabytes)");
        built(t, "image", "the OCI image is built by `jk image` only (it pulls a base image and pushes or writes one)");
        built(t, "dokka", "the dokka documentation is not built by the Java pack yet");
        built(t, "train", "the AOT training run is not done by the Java pack yet");
        built(t, "node", "the module's tests do not get Node.js on PATH (a front end is a member of the node pack's)");
        built(t, "deny", "the [deny] licence and source policy is not checked by the Java pack yet");
        // Every battery jk ships a table for: generators and frameworks change what the module
        // is; lint and minified only add a check or an artifact.
        for (Map.Entry<String, String> p : PluginTableRegistry.builtInTables().entrySet()) {
            String table = p.getValue();
            if (t.containsKey(table)) continue;
            if (table.equals("lint")) {
                built(
                        t,
                        table,
                        "the [lint] checks (Checkstyle, PMD, SpotBugs, detekt) are not run by the Java pack yet");
            } else if (table.equals("minified")) {
                // Built (Bundles) when jk's minified plugin lies beside the pack; else said.
                built(
                        t,
                        table,
                        "the minified jar needs jk's minified plugin, which is not laid down beside the Java pack");
            } else if (table.equals("intellij")) {
                notBuilt(
                        t,
                        table,
                        "the [intellij] battery (an IntelliJ platform plugin built against the platform SDK) is not supported by the Java pack yet");
            } else {
                notBuilt(
                        t,
                        table,
                        "the [" + table + "] battery (jk's " + p.getKey()
                                + " plugin) is not supported by the Java pack yet");
            }
        }
        return Collections.unmodifiableMap(t);
    }

    private static void notBuilt(Map<String, Finding> t, String key, String why) {
        t.put(key, new Finding(key, Effect.NOT_BUILT, why));
    }

    private static void built(Map<String, Finding> t, String key, String why) {
        t.put(key, new Finding(key, Effect.BUILT_WITHOUT, why));
    }

    /**
     * The entry a parse error names when jk's model refused its table for want of an installed
     * plugin ({@code [protobuf]: no installed plugin reads this table}), so that the member is said
     * to be not built for what this pack lacks, never told to add a plugin jkd has no place for;
     * null for any other error.
     */
    private static final Pattern REFUSED =
            Pattern.compile("\\[([A-Za-z0-9-]+)\\]: no installed plugin reads this table");

    static @Nullable Finding refusedTable(String message) {
        Matcher m = REFUSED.matcher(message);
        if (!m.find()) return null;
        // The model refused the whole manifest: whatever the table would add, nothing is built.
        return KEYS.get(m.group(1));
    }

    /** Why {@code m} is not built, or null when this pack builds it (perhaps without some of it). */
    static @Nullable String reason(Members.Member m) {
        for (Finding f : findings(m)) {
            if (f.effect() == Effect.NOT_BUILT) return f.message();
        }
        return null;
    }

    /**
     * What becomes of a module's {@code node} key: null when its front end is a node member it
     * carries; "not built: …" when a package.json sits where jk's front-end shapes put one (the
     * module's root with no JVM sources, {@code src/main/node}) and no member builds it, so the jar
     * would lack its front end; else that its tests run without Node on PATH.
     */
    static @Nullable String frontEnd(Members.Member m) {
        if (!m.assetSiblings().isEmpty()) return null;
        for (String rel : List.of(".", "src/main/node")) {
            if (Files.isRegularFile(m.dir().resolve(rel).resolve("package.json"))) {
                String where = rel.equals(".") ? "the module's package.json" : rel + "/package.json";
                return "not built: the front end (" + where + ") is the node pack's: give it a member of its own"
                        + " (pack = \"node\" and [node] version in its jk.toml; packs/java/bin/jk-manifest-rewrite does it)"
                        + " and depend on it, and its static files ride in the jar under static/";
            }
        }
        return "built without node: " + KEYS.get("node").message();
    }

    /** What {@code m} asks for that this pack does not do, in manifest order then by sources. */
    static List<Finding> findings(Members.Member m) {
        List<Finding> out =
                new ArrayList<>(manifestFindings(m.dir().resolve(ManifestNames.MANIFEST), m.javaWorkspace()));
        // A table whose plugin the bridge runs (Plugins) is built, not a finding.
        out.removeIf(f ->
                PluginTableRegistry.builtInId(f.table()).map(Plugins::carries).orElse(false));
        // A language the pack compiles (Langs) is built, by key and by sources.
        out.removeIf(f -> (LANGUAGES.containsValue(f.table()) && Langs.compiles(f.table()))
                || (f.table().equals("kotlin-plugins") && Langs.compiles("kotlin")));
        out.removeIf(
                f -> f.table().equals(Bundles.MINIFIED) && Plugins.bundled().containsKey(Bundles.MINIFIED));
        for (Map.Entry<String, String> lang : LANGUAGES.entrySet()) {
            if (Langs.compiles(lang.getValue())) continue;
            Finding f = KEYS.get(lang.getValue());
            if (f == null || out.contains(f)) continue;
            if (hasSources(m, lang.getKey())) {
                out.add(new Finding(
                        f.table(), Effect.NOT_BUILT, f.message() + " (the module has " + lang.getKey() + " sources)"));
            }
        }
        out.addAll(buildLogic(m.dir()));
        return out;
    }

    /** The table name a finding about build-logic scripts carries. */
    static final String BUILD_LOGIC = "build logic";

    /**
     * jk's build-logic scripts ({@code .jk/scripts/<stem>.groovy|.kts}, or {@code [build] logic}),
     * which this pack does not run: the member is built without them, and the warning names each
     * script and what is missing (a module stem's generated sources or resources; a root stem's
     * after-build or guard run). A script whose output a checkout already holds (netty's
     * before-compile codegen, which its setup also runs) leaves a correct build.
     */
    static List<Finding> buildLogic(Path moduleDir) {
        List<String> module = new ArrayList<>();
        List<String> root = new ArrayList<>();
        try {
            for (Path dir : BuildLogicToml.dirs(moduleDir)) {
                PathUtil.forEachChild(dir, (f, attrs) -> {
                    String n = f.getFileName().toString();
                    String stem = n.endsWith(".groovy")
                            ? n.substring(0, n.length() - ".groovy".length())
                            : n.endsWith(".kts") ? n.substring(0, n.length() - ".kts".length()) : null;
                    if (stem == null || !Files.isRegularFile(f)) return true;
                    String shown = BuildLogicToml.shown(dir) + "/" + n;
                    BuildLogicStems.match(stem)
                            .ifPresent(base -> (BuildLogicStems.MODULE.contains(base) ? module : root).add(shown));
                    return true;
                });
            }
        } catch (IOException | RuntimeException e) {
            return List.of(new Finding(
                    BUILD_LOGIC,
                    Effect.BUILT_WITHOUT,
                    "its build-logic scripts could not be read (" + e.getMessage()
                            + "), and the Java pack does not run them"));
        }
        List<Finding> out = new ArrayList<>();
        module.sort(null);
        root.sort(null);
        if (!module.isEmpty()) {
            out.add(new Finding(
                    BUILD_LOGIC,
                    Effect.BUILT_WITHOUT,
                    "the Java pack does not run build-logic scripts yet: " + String.join(", ", module)
                            + " did not run, and what " + (module.size() == 1 ? "it adds" : "they add")
                            + " (generated sources, resources, classes) is not in this build"));
        }
        if (!root.isEmpty()) {
            out.add(new Finding(
                    BUILD_LOGIC,
                    Effect.BUILT_WITHOUT,
                    "the Java pack does not run build-logic scripts yet: " + String.join(", ", root) + " did not run"));
        }
        return out;
    }

    /** A manifest's findings for the text they were read from. */
    private record Read(String text, List<Finding> findings) {}

    /** The last manifest findings per jk.toml: a plan asks for every member each time. */
    private static final Map<Path, Read> READS = new ConcurrentHashMap<>();

    /** The findings {@code toml}'s own keys give, as its flat text is now (memoized on that text). */
    private static List<Finding> manifestFindings(Path toml, boolean javaWorkspace) {
        String text;
        try {
            text = Manifests.flatText(toml, javaWorkspace);
        } catch (IOException | RuntimeException e) {
            return List.of(); // unreadable here: the model's own read reports it
        }
        Read known = READS.get(toml);
        if (known != null && known.text().equals(text)) return known.findings();
        List<Finding> out = new ArrayList<>();
        try {
            TomlParseResult doc = Toml.parse(text);
            for (String key : doc.keySet()) {
                Finding f = KEYS.get(key);
                if (f != null && on(doc.get(key))) out.add(f);
            }
        } catch (RuntimeException e) {
            // unparsable here: the model's own read reports it
        }
        List<Finding> findings = List.copyOf(out);
        READS.put(toml, new Read(text, findings));
        return findings;
    }

    /** Whether a key's value asks for the feature: anything but {@code false}, "never", "off", an empty table or array. */
    static boolean on(@Nullable Object value) {
        if (value == null) return false;
        if (value instanceof Boolean b) return b;
        if (value instanceof String s) {
            // jk's spellings of "no" ("never" is [native] enabled's), else a value that asks for it.
            return !"never".equals(s.trim().toLowerCase(Locale.ROOT))
                    && EnvValues.parseBool(s).orElse(true);
        }
        if (value instanceof TomlTable t) {
            if (t.isEmpty()) return false;
            Object enabled = t.get("enabled");
            return enabled == null || on(enabled);
        }
        if (value instanceof TomlArray a) return !a.isEmpty();
        return true;
    }

    /** Whether the module's main or test sources hold a file with {@code ext} (".kt"). */
    private static boolean hasSources(Members.Member m, String ext) {
        List<Path> roots = m.simpleLayout()
                ? List.of(m.dir().resolve("src"), m.dir().resolve("test"))
                : List.of(m.dir().resolve("src"));
        for (Path root : roots) {
            try {
                if (PathUtil.anyRegularFile(
                        root,
                        d -> d.getFileName() != null
                                && d.getFileName().toString().equals("resources"),
                        f -> f.toString().endsWith(ext))) return true;
            } catch (IOException e) {
                // an unreadable tree has no sources this check can name
            }
        }
        return false;
    }
}
