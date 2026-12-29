// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static cc.jumpkick.gradle.GradleScriptText.STR;
import static cc.jumpkick.gradle.GradleScriptText.firstNonNull;

import cc.jumpkick.compat.CatalogShortNames;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The scanner's reading of a {@code dependencies { }} block: one entry per configuration call,
 * whether it is written {@code implementation("g:a:v")}, Groovy's {@code implementation 'g:a:v'},
 * a comma list of coordinates, a version-catalog accessor, or any of those followed by a
 * configuration closure ({@code { because … }}, {@code { exclude … }}). Each entry lands in the jk
 * table its configuration means; what cannot be mapped is a report row, never a silent drop.
 */
final class GradleDependencies {

    private static final Pattern ENTRY = Pattern.compile("^(?<config>[a-zA-Z][a-zA-Z0-9_]*)\\s*(?<rest>.*)$");
    private static final Pattern CATALOG_ACCESSOR = Pattern.compile("[A-Za-z][A-Za-z0-9_]*(?:\\.[A-Za-z0-9_]+)+");
    private static final Pattern CALL = Pattern.compile("^(?<fn>[A-Za-z]+)\\s*\\((?<arg>.*)\\)$");
    private static final Pattern BARE_STRING = Pattern.compile("^\\s*" + STR + "\\s*$");
    // exclude group: 'g', module: 'm'  /  exclude(group = "g", module = "m")  /  exclude module: 'm'
    private static final Pattern EXCLUDE = Pattern.compile("exclude\\s*\\(?\\s*(?<pairs>[^)\\n]*)");
    private static final Pattern EXCLUDE_SIDE = Pattern.compile("(?<key>group|module)\\s*[:=]\\s*" + STR);
    private static final Pattern INTRANSITIVE = Pattern.compile("(?:isTransitive|transitive)\\s*=\\s*false");

    private final @Nullable GradleVersionCatalog catalog;
    private final GradleProperties properties;
    private final RefreshVersions refreshVersions;
    private final ImportReport.Builder report;
    private final CatalogShortNames shortNames;
    private final Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
    /** {@code testCompileOnly} coordinates, named once in the row explaining where they went. */
    private final List<String> testCompileOnly = new ArrayList<>();

    private GradleDependencies(
            @Nullable GradleVersionCatalog catalog,
            GradleProperties properties,
            RefreshVersions refreshVersions,
            ImportReport.Builder report,
            CatalogShortNames shortNames) {
        this.catalog = catalog;
        this.properties = properties;
        this.refreshVersions = refreshVersions;
        this.report = report;
        this.shortNames = shortNames;
    }

    /**
     * Every dependency the block declares, by jk scope; empty when the script has no block. {@code
     * properties} resolves the {@code $property} placeholders in coordinates; {@code
     * refreshVersions} answers a {@code _} version.
     */
    static Map<Scope, List<Dependency>> parse(
            String script,
            @Nullable GradleVersionCatalog catalog,
            GradleProperties properties,
            RefreshVersions refreshVersions,
            ImportReport.Builder report) {
        GradleDependencies deps =
                new GradleDependencies(catalog, properties, refreshVersions, report, CatalogShortNames.layered());
        GradleScriptText.extractBlock(script, "dependencies").ifPresent(body -> deps.parseBlock(body, false));
        if (!deps.testCompileOnly.isEmpty()) {
            report.warning("testCompileOnly " + String.join(", ", deps.testCompileOnly)
                    + ": written to [java.test-dependencies], so also on the test runtime classpath");
        }
        return deps.byScope;
    }

    /**
     * Walk the block line by line. The first {@code {} outside quotes and parentheses opens an
     * entry's configuration closure, whether it closes on the same line or lines later; its body is
     * read for {@code exclude} rules. A {@code constraints { }} block's entries are managed versions,
     * whatever configuration they name.
     */
    private void parseBlock(String body, boolean managed) {
        String[] lines = body.split("\\n");
        int i = 0;
        while (i < lines.length) {
            String line = lines[i].trim();
            i++;
            if (line.isEmpty() || line.equals("{") || line.equals("}")) continue;
            Matcher m = ENTRY.matcher(line);
            if (!m.matches()) {
                reportNotUnderstood(line);
                continue;
            }
            String configuration = m.group("config");
            String rest = m.group("rest").trim();
            String closure = null;
            int brace = closureStart(rest);
            if (brace >= 0) {
                StringBuilder collected = new StringBuilder();
                i = collectClosure(rest.substring(brace + 1), lines, i, collected);
                rest = rest.substring(0, brace).trim();
                closure = collected.toString();
            }
            if (configuration.equals("constraints") && rest.isEmpty() && closure != null) {
                parseBlock(closure, true);
                continue;
            }
            parseEntry(configuration, rest, closure, managed, line);
        }
    }

    /** The index of the {@code {} that opens {@code rest}'s closure: the first outside quotes and parentheses, or -1. */
    private static int closureStart(String rest) {
        int depth = 0;
        for (int i : outsideQuotes(rest)) {
            char c = rest.charAt(i);
            if (c == '(' || c == '[') depth++;
            else if (c == ')' || c == ']') depth--;
            else if (c == '{' && depth == 0) return i;
        }
        return -1;
    }

    /**
     * Collect a closure's body: {@code opening} is the text after its {@code {}, continued over
     * {@code lines} from {@code from} until the brace closes. A brace inside a string literal
     * ({@code because 'see {x}'}) is text, not nesting. Returns the index after the closing line.
     */
    private static int collectClosure(String opening, String[] lines, int from, StringBuilder into) {
        int depth = 1;
        int i = from;
        String line = opening;
        while (true) {
            int close = -1;
            for (int c : outsideQuotes(line)) {
                if (line.charAt(c) == '{') depth++;
                else if (line.charAt(c) == '}' && --depth <= 0) {
                    close = c;
                    break;
                }
            }
            if (close >= 0) {
                into.append(line, 0, close).append('\n');
                return i;
            }
            into.append(line).append('\n');
            if (i >= lines.length) return i;
            line = lines[i++];
        }
    }

    /** The indices of {@code line}'s characters outside a single- or double-quoted literal, in order. */
    private static int[] outsideQuotes(String line) {
        int[] out = new int[line.length()];
        int n = 0;
        char quote = 0;
        for (int i = 0; i < line.length(); i++) {
            char c = line.charAt(i);
            if (quote != 0) {
                if (c == quote) quote = 0;
            } else if (c == '"' || c == '\'') quote = c;
            else out[n++] = i;
        }
        return Arrays.copyOf(out, n);
    }

    private void parseEntry(String configuration, String rest, @Nullable String closure, boolean managed, String line) {
        Scope scope = managed ? Scope.MANAGED : mapConfiguration(configuration);
        if (scope == null) {
            report.error("configuration " + configuration + ": no jk scope; dropped " + line);
            return;
        }
        String args = rest;
        if (args.startsWith("(") && args.endsWith(")"))
            args = args.substring(1, args.length() - 1).trim();
        if (args.isEmpty()) {
            reportNotUnderstood(line);
            return;
        }
        List<String> exclusions = closure == null ? List.of() : exclusions(closure);
        for (String arg : GradleScriptText.splitArguments(args)) {
            Map<Scope, Integer> before = sizes();
            parseArgument(configuration, scope, arg, line);
            if (!exclusions.isEmpty()) withExclusions(before, exclusions);
        }
        if (scope == Scope.TEST && configuration.equals("testCompileOnly")) {
            for (String arg : GradleScriptText.splitArguments(args)) {
                Matcher bare = BARE_STRING.matcher(arg);
                if (bare.find())
                    testCompileOnly.add(Objects.requireNonNull(firstNonNull(bare.group(1), bare.group(2))));
            }
        }
    }

    /** How many dependencies each scope holds right now. */
    private Map<Scope, Integer> sizes() {
        Map<Scope, Integer> out = new EnumMap<>(Scope.class);
        byScope.forEach((scope, list) -> out.put(scope, list.size()));
        return out;
    }

    /**
     * Put {@code exclusions} on every dependency added since {@code before}, whichever scope it
     * landed in: a {@code platform(…)} argument's closure configures the platform entry, a bundle's
     * each member.
     */
    private void withExclusions(Map<Scope, Integer> before, List<String> exclusions) {
        byScope.forEach((scope, list) -> {
            for (int i = before.getOrDefault(scope, 0); i < list.size(); i++) {
                list.set(i, list.get(i).withExclusions(exclusions));
            }
        });
    }

    /** The {@code group:module} exclusions a configuration closure declares; {@code *:*} for {@code isTransitive = false}. */
    private List<String> exclusions(String closure) {
        List<String> out = new ArrayList<>();
        for (Matcher m = EXCLUDE.matcher(closure); m.find(); ) {
            String group = null;
            String module = null;
            for (Matcher side = EXCLUDE_SIDE.matcher(m.group("pairs")); side.find(); ) {
                String value = firstNonNull(side.group(2), side.group(3));
                if (side.group("key").equals("group")) group = value;
                else module = value;
            }
            if (group == null && module == null) continue;
            out.add((group == null ? "*" : group) + ":" + (module == null ? "*" : module));
        }
        if (INTRANSITIVE.matcher(closure).find()) out.add("*:*");
        return out;
    }

    private void parseArgument(String configuration, Scope scope, String arg, String line) {
        Matcher bare = BARE_STRING.matcher(arg);
        if (bare.find()) {
            addDependency(scope, Objects.requireNonNull(firstNonNull(bare.group(1), bare.group(2))));
            return;
        }
        if (CATALOG_ACCESSOR.matcher(arg).matches()) {
            resolveCatalogAccessor(arg, scope);
            return;
        }
        Matcher call = CALL.matcher(arg);
        if (!call.matches()) {
            report.error(line + ": not understood; add it to jk.toml as a string coordinate");
            return;
        }
        String inner = call.group("arg").trim();
        switch (call.group("fn")) {
            case "platform", "enforcedPlatform" -> {
                if (call.group("fn").equals("enforcedPlatform"))
                    report.warning(line + ": Gradle holds its versions over those of other platforms, where jk takes"
                            + " the highest; write the ones that differ to [java.managed-dependencies]");
                Matcher s = BARE_STRING.matcher(inner);
                if (s.find())
                    addDependency(Scope.PLATFORM, Objects.requireNonNull(firstNonNull(s.group(1), s.group(2))));
                else if (CATALOG_ACCESSOR.matcher(inner).matches()) resolveCatalogAccessor(inner, Scope.PLATFORM);
                else report.error(line + ": not understood; add it to jk.toml as a string coordinate");
            }
            case "project" ->
                report.warning("project(" + literal(inner) + ") on " + configuration
                        + ": not imported; reference the module once it is imported");
            case "kotlin" -> {
                String token = literal(inner);
                report.warning("kotlin(\"" + token + "\"): not imported; add org.jetbrains.kotlin:kotlin-" + token
                        + ":<version> to jk.toml");
            }
            case "files", "fileTree", "testFixtures" ->
                report.warning(arg + " on " + configuration + ": no coordinate; dropped");
            default -> report.error(line + ": not understood; add it to jk.toml as a string coordinate");
        }
    }

    private static String literal(String inner) {
        Matcher s = BARE_STRING.matcher(inner);
        return s.find() ? Objects.requireNonNull(firstNonNull(s.group(1), s.group(2))) : inner;
    }

    private void reportNotUnderstood(String line) {
        report.error(line + ": not understood; add it to [java.dependencies] in jk.toml");
    }

    void addDependency(Scope scope, String rawCoord) {
        if (rawCoord.isBlank()) return;
        GradleProperties.Interpolated interpolated = properties.interpolate(rawCoord);
        String coord = interpolated.text();
        // group:artifact:version:classifier@type, each part after the artifact free to be left out.
        int at = coord.indexOf('@');
        String type = at < 0 ? "" : coord.substring(at + 1);
        String[] parts = (at < 0 ? coord : coord.substring(0, at)).split(":");
        if (parts.length < 2 || parts[0].isBlank() || parts[1].isBlank()) {
            report.error(coord + ": not group:artifact:version; dropped");
            return;
        }
        String module = parts[0] + ":" + parts[1];
        if (module.indexOf('$') >= 0) {
            report.error(rawCoord + ": undefined propert" + plural(interpolated.unresolved())
                    + "; dropped. Add the coordinate to jk.toml");
            return;
        }
        String shortName = shortNames.of(module).orElse(parts[1]);
        if (!type.isBlank() && !type.equals("jar")) GradleVersions.typeDropped(module, type, report);
        if (parts.length == 2) {
            // Version-less `g:a` -- normal in Boot builds, where the plugin's BOM manages the
            // version. jk models it as platform-managed; [java.spring-boot] (or an explicit
            // [java.platform-dependencies] BOM) supplies the pin at resolve time.
            byScope.computeIfAbsent(scope, s -> new ArrayList<>()).add(Dependency.platformManaged(shortName, module));
            return;
        }
        String versionToken = parts[2];
        if (versionToken.indexOf('$') >= 0) {
            report.warning(module + ": version from undefined propert" + plural(interpolated.unresolved())
                    + "; pin it in jk.toml or a [java.platform-dependencies] BOM");
            byScope.computeIfAbsent(scope, s -> new ArrayList<>()).add(Dependency.platformManaged(shortName, module));
            return;
        }
        if (versionToken.equals(REFRESH_VERSIONS_PLACEHOLDER)) {
            RefreshVersions.Lookup pin = refreshVersions.lookup(parts[0], parts[1]);
            if (pin.found()) {
                versionToken = Objects.requireNonNull(pin.version());
            } else {
                report.warning(placeholderRow(module, pin));
                byScope.computeIfAbsent(scope, s -> new ArrayList<>())
                        .add(Dependency.platformManaged(shortName, module));
                return;
            }
        }
        Dependency dep = Dependency.of(shortName, module, GradleVersions.selector(module, versionToken, report));
        if (parts.length > 3 && !parts[3].isBlank()) dep = dep.withClassifier(parts[3]);
        byScope.computeIfAbsent(scope, s -> new ArrayList<>()).add(dep);
    }

    /** The version refreshVersions writes in a script while the pin lives in {@code versions.properties}. */
    static final String REFRESH_VERSIONS_PLACEHOLDER = "_";

    /** The row for a {@code _} version {@code versions.properties} does not settle; {@code pin} names the key read. */
    static String placeholderRow(String module, RefreshVersions.Lookup pin) {
        return module + ": no " + pin.key() + " in versions.properties; pin it in jk.toml";
    }

    /** {@code y a} or {@code ies a, b}, finishing the word "propert". */
    private static String plural(List<String> names) {
        return (names.size() == 1 ? "y " : "ies ") + String.join(", ", names);
    }

    /**
     * Resolve a version-catalog accessor ({@code libs.junit.platform.launcher}, {@code
     * libs.bundles.testing}) against the located catalog and add the coordinate(s). The leading
     * segment is the catalog name. Unresolvable accessors — missing catalog, unknown alias, or a
     * version/plugin accessor that is not a dependency — are reported.
     */
    private void resolveCatalogAccessor(String accessor, Scope scope) {
        if (catalog == null) {
            report.error(accessor + ": no gradle/libs.versions.toml found; add the coordinate to jk.toml");
            return;
        }
        String rest = accessor.substring(accessor.indexOf('.') + 1);
        if (rest.startsWith("bundles.")) {
            addBundle(accessor, rest.substring("bundles.".length()), scope);
            return;
        }
        if (rest.startsWith("versions.") || rest.startsWith("plugins.")) {
            report.warning(accessor + ": not a library or bundle; skipped");
            return;
        }
        Optional<String> coord = catalog.resolveLibrary(rest);
        if (coord.isEmpty()) {
            report.error(accessor + ": not in the version catalog; dropped. Add it to jk.toml");
            return;
        }
        addDependency(scope, coord.get());
    }

    private void addBundle(String accessor, String bundle, Scope scope) {
        Optional<GradleVersionCatalog.BundleResolution> resolved =
                Objects.requireNonNull(catalog).resolveBundle(bundle);
        if (resolved.isEmpty()) {
            report.error(accessor + ": bundle not in the version catalog; dropped");
            return;
        }
        GradleVersionCatalog.BundleResolution br = resolved.get();
        for (String missing : br.missingMembers()) {
            report.warning(accessor + ": member " + missing + " not in [libraries]; skipped");
        }
        if (br.isEmpty()) {
            report.error(accessor + ": bundle has no libraries; dropped");
            return;
        }
        for (String coord : br.coordinates()) addDependency(scope, coord);
    }

    /** The jk scope a Gradle configuration means; {@code null} for one jk has no table for. */
    static @Nullable Scope mapConfiguration(String configuration) {
        return switch (configuration) {
            case "implementation", "api", "compile" -> Scope.MAIN;
            case "runtimeOnly", "runtime" -> Scope.RUNTIME;
            // Boot dev-loop configurations map 1:1 to jk's dev scopes.
            case "developmentOnly" -> Scope.DEV;
            case "testAndDevelopmentOnly" -> Scope.TEST_DEV;
            case "compileOnly", "compileOnlyApi", "providedRuntime", "providedCompile" -> Scope.PROVIDED;
            case "testImplementation", "testApi", "testCompile", "testRuntimeOnly", "testRuntime", "testCompileOnly" ->
                Scope.TEST;
            // java-test-fixtures: jk compiles fixtures against main and the test classpath.
            case "testFixturesApi",
                    "testFixturesImplementation",
                    "testFixturesCompileOnly",
                    "testFixturesRuntimeOnly" -> Scope.TEST;
            case "annotationProcessor", "kapt", "ksp" -> Scope.PROCESSOR;
            case "testAnnotationProcessor", "kaptTest", "kspTest" -> Scope.TEST_PROCESSOR;
            default -> null;
        };
    }
}
