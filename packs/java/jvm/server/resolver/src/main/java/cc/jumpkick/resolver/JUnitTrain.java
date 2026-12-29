// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The one JUnit release a module's test classpath runs on. Jupiter, Vintage and the Platform are
 * released together, and an engine beside a Platform of another release fails to discover as often as
 * not: Jupiter reaches into the Platform's internals, so 5.10 does not run on Platform 1.12 and 5.13
 * does not on 1.12, while each runs on its own. A library that brings a Platform or a Jupiter of
 * its own (ArchUnit, a test support library) therefore moves nothing alone: every JUnit artifact is
 * held at one release, whichever solve brought it.
 *
 * <p>The release is the one the module declares or its platform tables manage, as Surefire takes it
 * off the resolved classpath, where the module's own declaration is the nearest ({@link
 * JupiterLine#release}); else the newest that
 * any library asks for, as Gradle takes it from the BOM each JUnit artifact names. The main
 * dependencies' JUnit is on the test classpath whatever the tests ask for: a newer one there is the
 * tests' too.
 *
 * @param jupiter the release, by its Jupiter's version
 * @param overMain whether main's JUnit decided over a declaration of the tests
 */
record JUnitTrain(String jupiter, boolean overMain) {

    /** A version inside a selector as an edge declares it. */
    private static final Pattern NUMBER = Pattern.compile("\\d[A-Za-z0-9.+-]*");

    /** The release for the graphs {@code main} and {@code test}, or null where neither holds a Jupiter. */
    static @Nullable JUnitTrain of(JkBuild project, Map<String, String> managed, Resolution main, Resolution test) {
        String own = own(project, managed, main, test);
        String mains = newestHeld(main);
        // A Jupiter main declares itself is not raised to the tests' (JupiterLine.raised).
        boolean fixed = JupiterLine.declaredJupiter(project, TestEngines.CLASSPATH_SCOPES) != null;
        if (own != null) {
            return mains != null && !mains.equals(own) && (fixed || Versions.compare(mains, own) > 0)
                    ? new JUnitTrain(mains, true)
                    : new JUnitTrain(own, false);
        }
        String newest = newestHeld(main);
        boolean jupiter = false;
        for (String module : JupiterLine.ON_JUPITER) {
            String held = held(main, test, module);
            if (held == null || module.equals(JupiterLine.VINTAGE)) continue;
            jupiter = true;
            newest = newer(newest, held);
        }
        // Without a Jupiter the launcher rides the Platform the module's engine resolved.
        if (!jupiter) return null;
        for (Resolution graph : List.of(main, test)) newest = newer(newest, newestAsked(graph));
        return newest == null ? null : new JUnitTrain(newest, false);
    }

    /** Whether {@code module} is an artifact of JUnit's one release. */
    static boolean isJUnit(String module) {
        return JupiterLine.ON_JUPITER.contains(module) || JupiterLine.ON_PLATFORM.contains(module);
    }

    /** The version {@code module} has in this release, or null when it is no artifact of JUnit's. */
    @Nullable
    String versionOf(String module) {
        if (JupiterLine.ON_JUPITER.contains(module)) return jupiter;
        return JupiterLine.ON_PLATFORM.contains(module) ? JupiterLine.platformVersion(jupiter) : null;
    }

    /**
     * The roots that move each JUnit artifact the test classpath holds at another release onto this
     * one. What the module declares stays as it is written, but where main's JUnit decides.
     */
    List<Dependency> moved(JkBuild project, Resolution main, Resolution test) {
        Set<String> declared = new HashSet<>(TestEngines.declaredClasspathKeys(project));
        if (!overMain) declared.addAll(TestEngines.declaredTestKeys(project));
        List<Dependency> roots = new ArrayList<>();
        for (List<String> modules : List.of(JupiterLine.ON_JUPITER, JupiterLine.ON_PLATFORM)) {
            for (String module : modules) {
                String held = held(main, test, module);
                String version = versionOf(module);
                if (held == null || version == null || held.equals(version)) continue;
                if (version.startsWith("6") && JupiterLine.GONE_IN_6.contains(module)) continue;
                Dependency root = new Dependency(module, VersionSelector.parse("=" + version));
                if (!declared.contains(root.packageKey())) roots.add(root);
            }
        }
        return roots;
    }

    /** The Jupiter of what the module itself says: a declared Jupiter, a managed one, else a declared Platform. */
    private static @Nullable String own(
            JkBuild project, Map<String, String> managed, Resolution main, Resolution test) {
        Dependency jupiter = JupiterLine.declaredJupiter(project);
        if (jupiter != null) {
            String held = held(main, test, jupiter.module());
            if (held != null) return JupiterLine.release(jupiter.module(), held, managed);
        }
        String train = JupiterLine.trainVersion(project, managed);
        if (train != null) return train;
        List<Scope> scopes = new ArrayList<>(List.of(Scope.TEST, Scope.TEST_DEV));
        scopes.addAll(TestEngines.CLASSPATH_SCOPES);
        for (Scope scope : scopes) {
            for (Dependency d : project.dependencies().of(scope)) {
                if (d.isFile() || !JupiterLine.ON_PLATFORM.contains(d.module())) continue;
                String held = held(main, test, d.module());
                if (held != null) return JupiterLine.jupiterVersion(held);
            }
        }
        return null;
    }

    /** The newest release {@code graph} holds an artifact of, by its Jupiter's version. */
    private static @Nullable String newestHeld(Resolution graph) {
        String newest = null;
        for (String module : JupiterLine.ON_JUPITER) newest = newer(newest, held(graph, module));
        for (String module : JupiterLine.ON_PLATFORM) {
            String held = held(graph, module);
            if (held != null) newest = newer(newest, JupiterLine.jupiterVersion(held));
        }
        return newest;
    }

    /**
     * The newest release an artifact of another project asks a Platform of. What the graph holds says
     * less: the launcher the first solve is seeded with brings its own Platform.
     */
    private static @Nullable String newestAsked(Resolution graph) {
        String newest = null;
        for (Resolution.ResolvedModule holder : graph.modules().values()) {
            if (holder.module().startsWith("org.junit.")) continue;
            for (var edge : holder.declared().entrySet()) {
                String key =
                        edge.getKey().substring(0, Math.max(0, edge.getKey().lastIndexOf('@')));
                if (!JupiterLine.ON_PLATFORM.contains(ga(key))) continue;
                Matcher number = NUMBER.matcher(edge.getValue());
                if (number.find()) newest = newer(newest, JupiterLine.jupiterVersion(number.group()));
            }
        }
        return newest;
    }

    private static @Nullable String held(Resolution main, Resolution test, String module) {
        String held = held(main, module);
        return held != null ? held : held(test, module);
    }

    /** The version {@code graph} resolved for {@code group:artifact}'s jar, or null. */
    static @Nullable String held(Resolution graph, String ga) {
        Resolution.ResolvedModule held =
                graph.modules().get(new Dependency(ga, VersionSelector.parse("latest")).packageKey());
        return held == null ? null : held.version();
    }

    private static String ga(String packageKey) {
        return PackageId.isMavenPackageKey(packageKey)
                ? PackageId.parse(packageKey).ga()
                : packageKey;
    }

    private static @Nullable String newer(@Nullable String a, @Nullable String b) {
        if (a == null || b == null) return a == null ? b : a;
        return Versions.compare(a, b) >= 0 ? a : b;
    }
}
