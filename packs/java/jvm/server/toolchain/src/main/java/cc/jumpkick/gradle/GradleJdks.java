// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.model.JkBuild;
import java.util.Locale;
import org.jspecify.annotations.Nullable;

/** The JDKs a Gradle project asks for by toolchain: {@code [java] jdk}, and {@code [java.test] jdk} for its tests. */
final class GradleJdks {

    private GradleJdks() {}

    /**
     * The JDK {@code p}'s {@code java.toolchain} pins; null when it asks for none, or for a major the
     * host JDK compiles to with {@code --release} and names no vendor: a language level, which {@code
     * java} already says. The JDK of its tests is {@link #forTests}' to say.
     */
    static @Nullable String pin(GradleModel.Project p) {
        GradleModel.Java java = p.java();
        if (java == null || java.toolchain() == 0) return null;
        if (java.vendor() == null && java.toolchain() <= Runtime.version().feature()) return null;
        String vendor = java.vendor() == null ? null : vendor(java.vendor());
        return vendor == null ? Integer.toString(java.toolchain()) : vendor + "-" + java.toolchain();
    }

    /** jk's name for a vendor as Gradle and the builds spell it ({@code AMAZON}, {@code vendor matching('Azul')}). */
    private static @Nullable String vendor(String gradles) {
        String words = gradles.toLowerCase(Locale.ROOT);
        if (words.contains("adoptium") || words.contains("temurin")) return "temurin";
        if (words.contains("amazon") || words.contains("corretto")) return "corretto";
        if (words.contains("azul") || words.contains("zulu")) return "zulu";
        if (words.contains("bellsoft") || words.contains("liberica")) return "liberica";
        if (words.contains("graal")) return "graalvm-ce";
        if (words.contains("jetbrains")) return "jbr";
        if (words.contains("microsoft")) return "microsoft";
        if (words.contains("sap")) return "sapmachine";
        if (words.contains("ibm") || words.contains("semeru")) return "semeru";
        return words.contains("oracle") ? "openjdk" : null;
    }

    /** A row for a vendor jk has no name for. */
    static void reportVendor(GradleModel.Project p, ImportReport.Builder report) {
        GradleModel.Java java = p.java();
        if (java == null || java.toolchain() == 0 || java.vendor() == null || vendor(java.vendor()) != null) return;
        report.warning("java toolchain vendor " + java.vendor() + ": not imported; [java] jdk names the release alone");
    }

    /** The major of the JDK Gradle runs {@code p}'s tests on, as the build says it; 0 where it says none. */
    private static int tests(GradleModel.Project p) {
        if (p.test() != null && p.test().jdk() > 0) return p.test().jdk();
        return p.java() == null ? 0 : p.java().toolchain();
    }

    /**
     * {@code build} with the JDK of its tests as {@code [java.test] jdk}, where jk would run them on
     * another: its own choice is the line of {@code jdk}, else of the level the tests compile at, never
     * below the oldest it runs on (moshi compiles for 8 and tests on 21). An older one is a row: jk runs
     * tests on 17 or later, where the JDK's internals are closed to reflection (hoplite's kotest {@code
     * withEnvironment} relied on JDK 11's permissive access). {@code java} and {@code jdk} are what the
     * module or its root declares.
     */
    static JkBuild forTests(GradleModel.Project p, JkBuild build, int java, int jdk, ImportReport.Builder report) {
        int line = tests(p);
        if (line <= 0) return build;
        if (line < JavaRelease.FLOOR) {
            report.warning("Gradle runs the tests on JDK " + line + "; jk runs them on JDK " + JavaRelease.FLOOR
                    + " or later, where reflection into the JDK needs --add-opens in [java.test] jvm-args");
            return build;
        }
        int level = build.build().javac().testRelease(java);
        if (line == Math.max(Math.max(jdk, level), JavaRelease.FLOOR)) return build;
        return build.withBuild(build.build().withTestJdk(Integer.toString(line)));
    }
}
