// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedKotlinc;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.model.BuildBlock.KotlinPluginDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.KotlincConfig;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.function.Predicate;

/** The Kotlin compiler's plugins and arguments: {@code [[java.kotlin-plugins]]} and {@code [java.kotlinc]}. */
final class GradleKotlin {

    private GradleKotlin() {}

    static final String SERIALIZATION = "org.jetbrains.kotlin.plugin.serialization";
    static final String ALL_OPEN = "org.jetbrains.kotlin.plugin.allopen";
    static final String NO_ARG = "org.jetbrains.kotlin.plugin.noarg";
    static final String SAM_WITH_RECEIVER = "org.jetbrains.kotlin.plugin.sam.with.receiver";
    static final String POWER_ASSERT = "org.jetbrains.kotlin.plugin.power-assert";

    /** A Gradle plugin's compiler plugin: its id, its artifact, and whether it does nothing without options. */
    private record Plugin(String id, String artifact, boolean configured) {}

    private static final Map<String, Plugin> PLUGINS = Map.of(
            SERIALIZATION,
            new Plugin("org.jetbrains.kotlinx.serialization", "kotlin-serialization-compiler-plugin-embeddable", false),
            ALL_OPEN,
            new Plugin("org.jetbrains.kotlin.allopen", "kotlin-allopen-compiler-plugin-embeddable", true),
            NO_ARG,
            new Plugin("org.jetbrains.kotlin.noarg", "kotlin-noarg-compiler-plugin-embeddable", true),
            SAM_WITH_RECEIVER,
            new Plugin(
                    "org.jetbrains.kotlin.samWithReceiver",
                    "kotlin-sam-with-receiver-compiler-plugin-embeddable",
                    true),
            POWER_ASSERT,
            new Plugin("org.jetbrains.kotlin.powerassert", "kotlin-power-assert-compiler-plugin-embeddable", true));

    /** What {@code [java.spring-boot]} brings a Kotlin module, and so is not written again. */
    private static final Set<String> BOOT_OPTIONS = Set.of("preset=spring", "preset=jpa");

    /** {@code quarkus} is whether the module has a {@code [java.quarkus]} table. */
    static JkBuild apply(
            GradleModel.Project p,
            Set<String> applied,
            boolean quarkus,
            JkBuild build,
            Predicate<GradleModel.SourceSet> asTests,
            PortablePaths paths,
            ImportReport.Builder report) {
        boolean boot = applied.contains("org.springframework.boot");
        List<KotlinPluginDecl> plugins = new ArrayList<>();
        for (Map.Entry<String, Plugin> e : new TreeMap<>(PLUGINS).entrySet()) {
            Plugin plugin = e.getValue();
            List<String> options = p.kotlinPlugins().getOrDefault(plugin.id(), List.of()).stream()
                    .filter(o -> !boot || !BOOT_OPTIONS.contains(o))
                    .toList();
            if (plugin.configured() ? options.isEmpty() : !applied.contains(e.getKey())) continue;
            plugins.add(new KotlinPluginDecl(plugin.id(), "org.jetbrains.kotlin:" + plugin.artifact(), options));
        }
        if (!plugins.isEmpty()) build = build.withBuild(build.build().withKotlinPlugins(plugins));
        return arguments(p, boot || quarkus, build, asTests, paths, report);
    }

    /**
     * The arguments of {@code compileKotlin} as {@code [java.kotlinc] args}, and those of {@code
     * compileTestKotlin} as {@code [java.kotlinc.test]} when they differ. What jk sets itself, a path
     * of this machine and a language the compiler no longer takes are each a row, as is {@code
     * -Werror} where the import raised the compiler, whose warnings are not the ones the build
     * answered to. A source set that compiles with the tests has its arguments named where theirs lack them.
     * {@code named} is whether the module's framework has jk keep the parameters' names already.
     */
    private static JkBuild arguments(
            GradleModel.Project p,
            boolean named,
            JkBuild build,
            Predicate<GradleModel.SourceSet> asTests,
            PortablePaths paths,
            ImportReport.Builder report) {
        ImportedKotlinc main = given(p, MAIN, named, build, paths);
        ImportedKotlinc test = p.kotlinArgs().containsKey(TEST) ? given(p, TEST, named, build, paths) : main;
        List<String> suites = new ArrayList<>();
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (s.name().equals(TEST) || !p.kotlinArgs().containsKey(s.name()) || !asTests.test(s)) continue;
            suites.add(s.name());
            List<String> more =
                    new ArrayList<>(given(p, s.name(), named, build, paths).args());
            more.removeAll(test.args());
            if (!more.isEmpty()) {
                report.warning("Kotlin compiler arguments " + String.join(" ", more) + " of the source set " + s.name()
                        + ": not imported; jk compiles it with the tests, under [java.kotlinc.test]");
            }
        }
        if (!suites.isEmpty() && test.args().contains(ImportedKotlinc.WERROR)) {
            test = test.without(ImportedKotlinc.WERROR);
            report.warning("compileTestKotlin's -Werror is not imported: jk compiles " + String.join(", ", suites)
                    + " with the tests, and Gradle held only the tests to it");
        }
        KotlincConfig kotlinc = ImportedKotlinc.table("Kotlin compiler arguments", main, test, report);
        return kotlinc.equals(KotlincConfig.EMPTY)
                ? build
                : build.withBuild(build.build().withKotlinc(kotlinc));
    }

    private static final String MAIN = "main";
    private static final String TEST = "test";

    private static ImportedKotlinc given(
            GradleModel.Project p, String sourceSet, boolean named, JkBuild build, PortablePaths paths) {
        Set<String> local = new LinkedHashSet<>();
        List<String> args = GradleModuleSettings.withoutPaths(
                p.kotlinArgs().getOrDefault(sourceSet, List.of()).stream()
                        .filter(a -> !named || !a.equals("-java-parameters"))
                        .toList(),
                paths,
                local);
        return ImportedKotlinc.of(args, p.kotlinVersion(), build.project().kotlin())
                .refusing(local, "it names a path on this machine");
    }
}
