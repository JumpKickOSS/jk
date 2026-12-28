// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.BuildBlock.KotlinPluginDecl;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;

/** The Kotlin compiler's plugins and arguments: the plugins as {@code [[java.kotlin-plugins]]}, the arguments a row. */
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
            GradleModel.Project p, Set<String> applied, boolean quarkus, JkBuild build, ImportReport.Builder report) {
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
        List<String> args = p.kotlinArgs().stream()
                .filter(a -> !(boot || quarkus) || !a.equals("-java-parameters"))
                .toList();
        if (!args.isEmpty()) {
            report.warning("Kotlin compiler arguments " + String.join(" ", args)
                    + ": not imported; jk.toml has no key for them, so jk compiles without them");
        }
        return build;
    }
}
