// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import java.util.ArrayList;
import java.util.List;

/**
 * What a module's Kotlin compile takes beside its sources, in the terms both build tools have: the
 * compiler plugins each ships a ready form of, whether parameter names are kept, and the arguments
 * of {@code [java.kotlinc]}.
 */
public record ExportKotlin(List<Plugin> plugins, List<String> unknown, boolean javaParameters, List<String> args) {

    /** A compiler plugin with a preset: {@code kotlin("plugin.<gradle>")}, and Maven's name and artifact for it. */
    public record Plugin(String gradle, String maven, String mavenArtifact) {}

    private static final Plugin SPRING = new Plugin("spring", "spring", "kotlin-maven-allopen");

    private static final Plugin JPA = new Plugin("jpa", "jpa", "kotlin-maven-noarg");

    /** Reads {@code jk}'s; {@code unknown} names the compiler plugins neither tool has a ready form of. */
    public static ExportKotlin of(JkBuild jk) {
        List<Plugin> plugins = new ArrayList<>();
        List<String> unknown = new ArrayList<>();
        for (BuildBlock.KotlinPluginDecl d : jk.build().kotlinPlugins()) {
            if (d.coordinate().contains(":kotlin-allopen") && d.options().equals(List.of("preset=spring"))) {
                plugins.add(SPRING);
            } else if (d.coordinate().contains(":kotlin-noarg") && d.options().equals(List.of("preset=jpa"))) {
                plugins.add(JPA);
            } else {
                unknown.add(d.id());
            }
        }
        List<String> args = jk.build().kotlinc().args();
        // What a framework asks of one compiler it asks of the other (Spring reads the names of both).
        boolean names = jk.build().javac().args().contains("-parameters") && !args.contains("-java-parameters");
        return new ExportKotlin(plugins, unknown, names, args);
    }
}
