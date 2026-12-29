// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * The JUnit Platform line a Jupiter runs on. Jupiter 5.x.y ships with Platform 1.x.y; from
 * Jupiter 6 the two share one number. A Platform 6 launcher beside a Jupiter 5 engine drops the
 * engine without a word and the run reports no tests, so the launcher {@code jk lock} injects
 * follows the Jupiter the test graph resolves, declared or transitive ({@link TestEngines}), and a
 * lock whose lines still disagree — a launcher the module declares on another line — is refused.
 */
public final class JupiterLine {

    private JupiterLine() {}

    /** The oldest Jupiter whose Platform (1.8) jk's test runner is written to: its launcher sessions and discovery listeners. */
    public static final String OLDEST = "5.8";

    /** Whether {@code dep} declares a Jupiter or JUnit Platform below {@link #OLDEST}'s line. */
    public static boolean tooOld(Dependency dep) {
        String group = dep.module().substring(0, dep.module().indexOf(':') + 1);
        boolean platform = group.equals("org.junit.platform:");
        if (!platform && !group.equals(JUPITER_GROUP + ":")) return false;
        return dep.version() instanceof VersionSelector.Exact v
                && Versions.compare(v.version(), platform ? platformVersion(OLDEST + ".0") : OLDEST) < 0;
    }

    static final String JUPITER_GROUP = "org.junit.jupiter";
    public static final String LAUNCHER = "org.junit.platform:junit-platform-launcher";
    public static final String ENGINE = JUPITER_GROUP + ":junit-jupiter-engine";
    public static final String API = JUPITER_GROUP + ":junit-jupiter-api";
    static final String VINTAGE = "org.junit.vintage:junit-vintage-engine";
    public static final String PLATFORM_ENGINE = "org.junit.platform:junit-platform-engine";

    /** The Platform version Jupiter {@code version} ships with: {@code 5.9.0 -> 1.9.0}, {@code 6.1.3 -> 6.1.3}. */
    public static String platformVersion(String version) {
        return version.startsWith("5.") ? "1." + version.substring(2) : version;
    }

    /** The Jupiter version of the release Platform {@code version} is of: {@code 1.9.0 -> 5.9.0}. */
    static String jupiterVersion(String version) {
        return version.startsWith("1.") ? "5." + version.substring(2) : version;
    }

    /**
     * The selector the launcher seeding the first test solve rides: the declared Jupiter's selector
     * ({@link #declaredJupiter}) moved onto the Platform line ({@code 5.9.0 -> 1.9.0}, {@code ^5.9
     * -> ^1.9}), or {@code latest} when the module declares no Jupiter, or one whose selector names
     * no line (a range, latest).
     */
    public static VersionSelector launcherSelector(JkBuild project) {
        Dependency jupiter = declaredJupiter(project);
        return jupiter == null ? latest() : onLine(jupiter.version(), true);
    }

    /**
     * The selector an injected engine of another framework (Vintage), and the Jupiter added to a
     * module with no test dependencies, seed the first test solve with: the declared Jupiter's own
     * line ({@link #declaredJupiter}), which the engines share, or {@code latest} when the module
     * declares no Jupiter.
     */
    public static VersionSelector engineSelector(JkBuild project) {
        Dependency jupiter = declaredJupiter(project);
        return jupiter == null ? latest() : onLine(jupiter.version(), false);
    }

    private static VersionSelector onLine(VersionSelector declared, boolean platform) {
        return switch (declared) {
            case VersionSelector.Exact e ->
                VersionSelector.parse(platform ? platformVersion(e.version()) : e.version());
            case VersionSelector.Caret c ->
                VersionSelector.parse("^" + (platform ? platformVersion(c.version()) : c.version()));
            case VersionSelector.Tilde t ->
                VersionSelector.parse("~" + (platform ? platformVersion(t.version()) : t.version()));
            default -> latest();
        };
    }

    /** What every JUnit release publishes at its Jupiter's version, and what at its Platform's. */
    static final List<String> ON_JUPITER = List.of(
            JUPITER_GROUP + ":junit-jupiter",
            API,
            ENGINE,
            JUPITER_GROUP + ":junit-jupiter-params",
            JUPITER_GROUP + ":junit-jupiter-migrationsupport",
            VINTAGE);

    static final List<String> ON_PLATFORM = List.of(
            "org.junit.platform:junit-platform-commons",
            PLATFORM_ENGINE,
            LAUNCHER,
            "org.junit.platform:junit-platform-console",
            "org.junit.platform:junit-platform-jfr",
            "org.junit.platform:junit-platform-reporting",
            "org.junit.platform:junit-platform-runner",
            "org.junit.platform:junit-platform-suite",
            "org.junit.platform:junit-platform-suite-api",
            "org.junit.platform:junit-platform-suite-commons",
            "org.junit.platform:junit-platform-suite-engine",
            "org.junit.platform:junit-platform-testkit");

    /** The artifacts JUnit stopped publishing with 6. */
    static final List<String> GONE_IN_6 = List.of(
            "org.junit.platform:junit-platform-jfr",
            "org.junit.platform:junit-platform-runner",
            "org.junit.platform:junit-platform-suite-commons");

    /**
     * The roots that raise the JUnit {@code project}'s main dependencies bring in to the Jupiter its
     * tests declare, one for each artifact {@code main} holds at an older version; none when it
     * declares none for its tests, or a line of its own for main. Main's version of a module is the
     * one on the test classpath, and JUnit runs as one release: an API of main's below the tests'
     * Jupiter gives them neither. Maven settles one version for both classpaths too, the tests' as
     * the nearer. A Jupiter main brings in newer is the tests' as it is, and a version a platform
     * decides ({@code managed}) is the platform's.
     *
     * @param main the version the main graph holds a {@code group:artifact} at, or null
     */
    public static List<Dependency> raised(
            JkBuild project, Map<String, String> managed, Function<String, @Nullable String> main) {
        Dependency jupiter = declaredJupiter(project, List.of(Scope.TEST, Scope.TEST_DEV));
        if (jupiter == null || declaredJupiter(project, TestEngines.CLASSPATH_SCOPES) != null) return List.of();
        String declared = number(jupiter.version());
        if (declared == null) return List.of();
        List<Dependency> roots = new ArrayList<>();
        for (String module : ON_JUPITER) raise(module, false, declared, jupiter, managed, main, roots);
        for (String module : ON_PLATFORM) raise(module, true, platformVersion(declared), jupiter, managed, main, roots);
        roots.removeIf(root -> TestEngines.declaredClasspathKeys(project).contains(root.packageKey()));
        return roots;
    }

    private static void raise(
            String module,
            boolean platform,
            String floor,
            Dependency jupiter,
            Map<String, String> managed,
            Function<String, @Nullable String> main,
            List<Dependency> roots) {
        String held = main.apply(module);
        if (held == null || managed.containsKey(module) || Versions.compare(held, floor) >= 0) return;
        roots.add(new Dependency(module, onLine(jupiter.version(), platform)));
    }

    /** The version an exact, caret or tilde selector names; null for any other. */
    private static @Nullable String number(VersionSelector selector) {
        String named = switch (selector) {
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Caret c -> c.version();
            case VersionSelector.Tilde t -> t.version();
            default -> null;
        };
        return named == null || named.isBlank() ? null : named;
    }

    private static VersionSelector latest() {
        return VersionSelector.parse("latest");
    }

    /**
     * The Jupiter version a module's JUnit release train follows: the version its declared Jupiter
     * names ({@link #declaredJupiter}; an exact, caret or tilde selector's number), else the one
     * {@code managed} (a platform table, module to version) holds for a Jupiter artifact, else null
     * (no Jupiter declared or managed: an implicit one, or a selector that names no line).
     */
    public static @Nullable String trainVersion(JkBuild project, Map<String, String> managed) {
        Dependency jupiter = declaredJupiter(project);
        if (jupiter == null) return managedRelease(managed);
        String declared = number(jupiter.version());
        return declared == null ? managedRelease(managed) : release(jupiter.module(), declared, managed);
    }

    /**
     * The Jupiter release of a module that declares {@code module} at {@code version}: that one, or what
     * {@code managed} holds the engine at where {@code version} is its word too. The aggregate {@code
     * junit-jupiter} is an empty jar, so with its version from a BOM of 6 and the engine managed at
     * 5.14.4, 5.14.4 is what runs.
     */
    static String release(String module, String version, Map<String, String> managed) {
        String runs = version.equals(managed.get(module)) ? managedRelease(managed) : null;
        return runs == null ? version : runs;
    }

    /** The version {@code managed} (module to version) holds Jupiter at, its engine's before its API's; or null. */
    private static @Nullable String managedRelease(Map<String, String> managed) {
        for (String module : List.of(ENGINE, API)) if (managed.containsKey(module)) return managed.get(module);
        for (String module : ON_JUPITER)
            if (!module.equals(VINTAGE) && managed.containsKey(module)) return managed.get(module);
        return null;
    }

    /**
     * {@code pins} (package key or {@code group:artifact} to version, as a prior lock held them)
     * without the JUnit pins off the release train of Jupiter {@code jupiter}: a Jupiter or Vintage
     * artifact on another major, a Platform artifact on another major than {@link #platformVersion}'s.
     * JUnit ships as one train, and a pin a lock kept from another line (an implicit Jupiter 6 before
     * the module declared 5.12.2) beside the declared Jupiter fails every test with a
     * NoSuchMethodError: the declared Jupiter decides the train, as it would in a fresh lock.
     */
    public static Map<String, String> onTrain(Map<String, String> pins, String jupiter) {
        String jupiterMajor = major(jupiter);
        String platformMajor = major(platformVersion(jupiter));
        Map<String, String> out = null;
        for (var e : pins.entrySet()) {
            String key = e.getKey();
            String want;
            if (key.startsWith(JUPITER_GROUP + ":") || key.startsWith("org.junit.vintage:")) want = jupiterMajor;
            else if (key.startsWith("org.junit.platform:")) want = platformMajor;
            else continue;
            if (major(e.getValue()).equals(want)) continue;
            if (out == null) out = new HashMap<>(pins);
            out.remove(key);
        }
        return out == null ? pins : out;
    }

    private static String major(String version) {
        int dot = version.indexOf('.');
        return dot < 0 ? version : version.substring(0, dot);
    }

    /**
     * The launcher version a managed Jupiter implies when nothing manages the launcher itself: the
     * Platform line of the Jupiter {@code managed} (module to version) holds, or null.
     */
    public static @Nullable String launcherForManaged(Map<String, String> managed) {
        String jupiter = managedRelease(managed);
        return jupiter == null ? null : platformVersion(jupiter);
    }

    /**
     * The declared Jupiter artifact — aggregate, api, engine or params — on the module's test
     * classpath, or null: a test-scope one first, else one the module's main or provided
     * dependencies declare ({@link TestEngines#CLASSPATH_SCOPES}), which Maven's test classpath
     * holds as well.
     */
    static @Nullable Dependency declaredJupiter(JkBuild project) {
        Dependency tests = declaredJupiter(project, List.of(Scope.TEST, Scope.TEST_DEV));
        return tests != null ? tests : declaredJupiter(project, TestEngines.CLASSPATH_SCOPES);
    }

    /** The Jupiter artifact {@code project} declares in one of {@code scopes}, or null. */
    static @Nullable Dependency declaredJupiter(JkBuild project, List<Scope> scopes) {
        for (Scope scope : scopes) {
            for (Dependency d : project.dependencies().of(scope)) {
                if (d.module().startsWith(JUPITER_GROUP + ":junit-jupiter") && !d.isFile()) return d;
            }
        }
        return null;
    }
}
