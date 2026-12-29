// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.NullnessConfig;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.model.Variants;
import cc.jumpkick.model.VersionSelector;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.BiConsumer;
import java.util.stream.Collectors;
import java.util.stream.Stream;

/**
 * The build tool {@code jk export} writes for, and the rules both exports share: what a dependency
 * with no coordinate becomes, which version an edge is written with, and which {@code jk.toml}
 * concerns are dropped. Only the spellings differ between the two.
 */
public enum ExportTarget {
    MAVEN(
            "Maven",
            "jk install it, then add a <dependency>",
            "jk install it, then add a <dependency>",
            "",
            "LATEST, which Maven 3 deprecates",
            "LATEST, which Maven 3 deprecates",
            "LATEST",
            "LATEST"),
    GRADLE(
            "Gradle",
            "includeBuild a local checkout",
            "includeBuild that directory",
            "; consider Gradle feature variants",
            "latest.release",
            "latest.integration",
            "latest.release",
            // Gradle's own name for the same intent: newest, pre-releases included.
            "latest.integration");

    private final String tool;
    private final String gitFix;
    private final String pathFix;
    private final String featuresNote;
    private final String latestSaid;
    private final String snapshotSaid;
    private final String latest;
    private final String snapshot;

    ExportTarget(
            String tool,
            String gitFix,
            String pathFix,
            String featuresNote,
            String latestSaid,
            String snapshotSaid,
            String latest,
            String snapshot) {
        this.tool = tool;
        this.gitFix = gitFix;
        this.pathFix = pathFix;
        this.featuresNote = featuresNote;
        this.latestSaid = latestSaid;
        this.snapshotSaid = snapshotSaid;
        this.latest = latest;
        this.snapshot = snapshot;
    }

    /**
     * True, with a warning, when {@code d} has no coordinate the tool can name: a workspace edge
     * that names no member or shared dependency, or a git, path or content-addressed file source.
     * The export leaves it out.
     */
    public boolean dropped(Dependency d, ImportReport.Builder report) {
        if (d.isWorkspace()) {
            report.warning(d.workspaceName() + ": no workspace member or shared dependency; dropped");
            return true;
        }
        if (d.isGit()) {
            report.warning(d.module() + ": git source dropped; " + gitFix);
            return true;
        }
        if (d.isPath()) {
            report.warning(Objects.requireNonNull(d.pathSource()).rawPath() + ": path dependency dropped; " + pathFix);
            return true;
        }
        if (d.isFile()) {
            report.warning(d.module() + ": sha256 file dependency dropped");
            return true;
        }
        return false;
    }

    /**
     * The version {@code d} is written with: its lock row (keyed by package id, {@code
     * g:a:type:classifier}, then by bare {@code group:artifact}), else its selector collapsed to one
     * version, with a warning when that loses meaning.
     */
    public String version(Dependency d, Map<String, String> locked, ImportReport.Builder report) {
        String fromLock = locked.get(d.packageKey());
        if (fromLock == null || fromLock.isBlank()) fromLock = locked.get(d.module());
        if (fromLock != null && !fromLock.isBlank()) return fromLock;
        return version(d.version(), d.module(), report);
    }

    /** {@code v} as one version the tool reads, warning when that loses what {@code v} meant. */
    public String version(VersionSelector v, String module, ImportReport.Builder report) {
        return switch (v) {
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Caret c -> {
                report.warning(module + ": ^" + c.version() + " pinned to " + c.version());
                yield c.version();
            }
            case VersionSelector.Tilde t -> {
                report.warning(module + ": ~" + t.version() + " pinned to " + t.version());
                yield t.version();
            }
            case VersionSelector.Range r -> {
                // jk range expressions usually read as the tool's own ranges; the user reviews.
                report.warning(module + ": range " + r.raw() + " written as is; check " + tool + "'s syntax");
                yield r.raw();
            }
            case VersionSelector.Latest l -> {
                report.warning(module + ": latest written as " + latestSaid);
                yield latest;
            }
            case VersionSelector.Snapshot s -> {
                report.warning(module + ": snapshot written as " + snapshotSaid);
                yield snapshot;
            }
        };
    }

    /**
     * Whether {@code jk} compiles by {@code -source} and {@code -target}: it says so, or its options
     * open a package of the JDK, which javac refuses beside {@code --release}.
     */
    public static boolean sourceTarget(JkBuild jk) {
        JavacConfig javac = jk.build().javac();
        return javac.sourceTarget()
                || Stream.concat(javac.args().stream(), javac.forTests().args().stream())
                        .anyMatch(a -> a.startsWith("--add-exports") || a.startsWith("--add-reads"));
    }

    /** A Java level in the form every compiler takes: {@code 1.8}, then {@code 9} and up. */
    public static String level(int release) {
        return release == 8 ? "1.8" : String.valueOf(release);
    }

    /** Warns when {@code d}, an edge onto a workspace member, is onto that member's tests or fixtures. */
    public void warnTests(Dependency d, ImportReport.Builder report) {
        if (d.fixtures()) {
            report.warning(d.module() + ": fixtures of a workspace member written as the member itself");
        } else if (d.isTestsKind() && this == MAVEN) {
            report.warning(d.module() + ": tests of a workspace member written as a test-jar its pom does not build");
        } else if (d.isTestsKind()) {
            report.warning(d.module() + ": tests of a workspace member written as the member itself");
        }
    }

    /**
     * Warn about every {@code jk.toml} concern the exported build leaves out, by its table or key, so
     * nobody takes a build that lacks it for the whole project.
     */
    public void warnDropped(JkBuild jk, ExportProcessors processors, ImportReport.Builder report) {
        for (RepositorySpec r : jk.repositories()) {
            if (r.blocked() || r.url().getRawUserInfo() == null) continue;
            report.warning("repository " + r.name() + " is written without the login in its URL; "
                    + (this == MAVEN
                            ? "Maven reads one from the <server> of that id in ~/.m2/settings.xml"
                            : "give it credentials { } that read ~/.gradle/gradle.properties"));
        }
        if (!jk.features().isEmpty()) {
            Set<String> kept = jk.dependencies().byScope().values().stream()
                    .flatMap(List::stream)
                    .map(Dependency::library)
                    .collect(Collectors.toSet());
            String off = jk.features().byName().values().stream()
                    .flatMap(f -> f.deps().stream())
                    .filter(name -> !kept.contains(name))
                    .distinct()
                    .sorted()
                    .collect(Collectors.joining(", "));
            report.warning("[java.features] dropped"
                    + (off.isEmpty() ? "" : ", with what no default feature turns on (" + off + ")") + featuresNote);
        }
        if (jk.profiles() != null && !jk.profiles().byName().isEmpty()) {
            report.warning("[profiles] dropped");
        }
        for (Scope s : new Scope[] {Scope.DEV, Scope.TEST_DEV}) {
            if (!jk.dependencies().of(s).isEmpty()) report.warning("[" + s.tomlTable() + "] dropped");
        }
        if (this == MAVEN) {
            // Each on its own line: what it generates is missing, and the sources that use it do not compile.
            Stream.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR)
                    .flatMap(s -> jk.dependencies().of(s).stream())
                    .filter(d -> processors.ksp(jk, d))
                    .map(Dependency::module)
                    .distinct()
                    .forEach(module -> report.warning(
                            module + ": KSP runs it, which has no Maven plugin; what it generates dropped"));
        }
        BuildBlock.War war = jk.build().war();
        if (war != null && (war.name() != null || !BuildBlock.War.DEFAULT_WEBAPP.equals(war.webapp()))) {
            report.warning("[java.war] name and webapp dropped; the war plugin reads " + BuildBlock.War.DEFAULT_WEBAPP);
        }
        for (RepositorySpec r : jk.repositories()) {
            List<String> keys = unwritten(r);
            if (keys.isEmpty() || r.blocked()) continue;
            report.warning("[java.repositories." + r.name() + "] " + String.join(", ", keys) + " dropped");
        }
        String jdk = jk.project().jdk();
        int major = jk.project().jdkMajor();
        if (jdk != null && !jdk.equals(String.valueOf(major))) {
            report.warning("[java] jdk: " + jdk + " written as "
                    + (major > 0 ? "Java " + major : "Java " + jk.project().javaRelease()));
        }
        JkBuild.Application app = jk.application();
        JkBuild.NativeConfig image = jk.nativeConfig();
        if (this == GRADLE
                && image != null
                && image.mainClass() != null
                && !image.mainClass().equals(app == null ? null : app.main())) {
            report.warning("[java.native] main dropped");
        }
        boolean ksp = this == GRADLE
                && processors.ksp(
                        jk,
                        Stream.concat(
                                        jk.dependencies().of(Scope.PROCESSOR).stream(),
                                        ExportProcessors.testPath(jk).stream())
                                .toList());
        for (String said : unwritten(jk, ksp)) report.warning(said + " dropped");
    }

    /** What {@code r} says that neither export writes; a credential's place is the tool's own settings. */
    private static List<String> unwritten(RepositorySpec r) {
        if (r.equals(RepositorySpec.JUMPKICK)) return List.of();
        List<String> out = new ArrayList<>();
        if (r.credential() != null || r.objectStore() != null) out.add("credentials");
        if (!r.claims().isEmpty()) out.add("groups");
        if (r.publishUrl() != null) out.add("publish-url");
        return out;
    }

    /** The tables and keys of {@code jk} the export does not write, each as {@code jk.toml} spells it; {@code ksp}: it runs KSP. */
    private static List<String> unwritten(JkBuild jk, boolean ksp) {
        BuildBlock b = jk.build();
        BuildBlock none = BuildBlock.EMPTY;
        List<String> out = new ArrayList<>();
        BiConsumer<Boolean, String> when = (set, name) -> {
            if (set) out.add(name);
        };
        for (String plugin : jk.javac().plugins().keySet()) {
            boolean nullness = b.nullness() != null && plugin.equals(NullnessConfig.PLUGIN);
            out.add((nullness ? "[java.nullness]" : "[java.javac.plugins." + plugin + "]") + ": its checks are");
        }
        for (String plugin : b.javac().forTests().plugins().keySet()) {
            if (!jk.javac().plugins().containsKey(plugin)) {
                out.add("[java.javac.test.plugins." + plugin + "]: its checks are");
            }
        }
        when.accept(b.kotlinc().test() != null, "[java.kotlinc.test]");
        for (String id : ExportKotlin.of(jk).unknown()) out.add("[[java.kotlin-plugins]] " + id);
        when.accept(!ksp && !b.kspOptions().isEmpty(), "[java.build] ksp-options");
        when.accept(!ksp && b.kspVersion() != null, "[java.build] ksp-version");
        when.accept(!b.extraSrc().isEmpty(), "[java.build] extra-src");
        when.accept(!b.generatedSrc().isEmpty(), "[java.build] generated-src");
        when.accept(b.debug() != none.debug(), "[java.build] debug");
        when.accept(!b.testExtraSrc().isEmpty(), "[java.test] extra-src");
        when.accept(!b.testExcludeSrc().isEmpty(), "[java.test] exclude-src");
        when.accept(!b.sourceGlobs().equals(none.sourceGlobs()), "include-src and exclude-src globs");
        when.accept(!b.testExcludeDependencies().isEmpty(), "[java.test] exclude-dependencies");
        when.accept(b.testScan().nestedClasses(), "[java.test] nested-classes");
        when.accept(b.testScan().onJar(), "[java.test] on-jar");
        when.accept(!b.testAssertions(), "[java.test] assertions = false");
        when.accept(b.testJvm().classesPerJvm() > 0, "[java.test] classes-per-jvm");
        when.accept(!b.testJvm().locale().equals(TestJvm.DEFAULT_LOCALE), "[test] locale");
        when.accept(!b.testJvm().timezone().equals(TestJvm.DEFAULT_TIMEZONE), "[test] timezone");
        when.accept(!b.testPluginJars().isEmpty(), "[java.build] test-plugin-jars");
        when.accept(b.buildInfo() != null, "[java.build-info]");
        when.accept(!b.multiRelease().isEmpty(), "[java.multi-release]");
        when.accept(b.node() != null || !jk.project().nodeSpec().isEmpty(), "[java.node]");
        when.accept(!b.resources().equals(none.resources()), "[java.resources]");
        when.accept(b.jlink() != null, "[java.jlink]");
        when.accept(b.moduleServices(), "[java.build] module-services");
        when.accept(!b.jarExclude().isEmpty(), "[java.jar] exclude");
        when.accept(jk.nativeMode() == JkBuild.NativeMode.SUPPORTED, "[java.native]");
        JkBuild.NativeConfig image = jk.nativeConfig();
        if (image != null) {
            when.accept(image.name() != null, "[java.native] name");
            when.accept(!image.args().isEmpty(), "[java.native] args");
            when.accept(!image.graal().isEmpty(), "[java.native] graal");
        }
        for (Dependency d : jk.dependencies().byScope().values().stream()
                .flatMap(List::stream)
                .filter(Dependency::hasFeatureSelection)
                .toList()) {
            out.add(d.module() + ": features and default-features");
        }
        when.accept(jk.application() != null && jk.application().config() != null, "[java.application] config");
        when.accept(jk.minified(), "[java.application] minified");
        when.accept(jk.libDir() != null, "[java.application] lib-dir");
        when.accept(!jk.relocate().isEmpty(), "[java.application] relocate");
        when.accept(jk.publish() != null, "[publish]");
        when.accept(!jk.image().equals(ImageTable.EMPTY), "[image]");
        when.accept(!jk.variants().equals(Variants.EMPTY), "[java.variants]");
        for (String id : jk.pluginConfigs().keySet())
            out.add("[java." + id + "]: the plugin's build steps, which its tests may need, are");
        for (PluginDeclaration d : jk.plugins()) out.add("[java.plugins] " + d.alias() + ": what the plugin does is");
        return out;
    }
}
