// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.config.KotlincArgs;
import cc.jumpkick.engine.plugin.JvmOptions;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.runtime.base.KspResolver;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * What the KSP rounds and their readers derive alike: the output dirs and generated-source
 * unions, the source roots, a round's digest, stamp and key, and the plugin source-contribution
 * helpers.
 */
public final class PlannerKsp {

    private PlannerKsp() {}

    /** One processor-authored KSP diagnostic: the reporting severity plus the bare message. */
    record KspDiagnostic(String severity, String message) {}

    /**
     * The processor-authored diagnostics in a successful KSP round's output.
     *
     * <p>KSP's CLI prefixes them {@code w:} / {@code i:} / {@code v:}, usually with a {@code [ksp]}
     * tag. Everything else on that stream is host noise — the JVM's {@code sun.misc.Unsafe}
     * deprecation banner from KSP's bundled IntelliJ containers, stack frames, blank lines — and
     * reprinting it on every green build would train people to ignore the channel entirely.
     *
     * <p>Both prefixes are stripped: the reporter already renders the step and severity, so
     * carrying them in the text too gives {@code Warning [ksp/ksp]: w: [ksp] …}.
     */
    static List<KspDiagnostic> kspDiagnostics(String output) {
        List<KspDiagnostic> out = new ArrayList<>();
        for (String line : output.split("\n", -1)) {
            String trimmed = line.strip();
            if (trimmed.length() < 2 || trimmed.charAt(1) != ':') continue;
            String severity = switch (trimmed.charAt(0)) {
                case 'w' -> "warn";
                case 'i' -> "info";
                case 'v' -> "verbose";
                default -> null;
            };
            if (severity == null) continue;
            // KSP tags its own output; kotlinc-level warnings on the same stream are the Kotlin
            // compile step's business, not ours.
            String rest = trimmed.substring(2).strip();
            if (!rest.startsWith("[ksp]")) continue;
            String message = rest.substring("[ksp]".length()).strip();
            if (message.isEmpty()) continue;
            out.add(new KspDiagnostic(severity, message));
        }
        return out;
    }

    /**
     * The command of a KSP round, from plain values: {@code java} runs KSP, {@code jvmTarget} is
     * the Kotlin target, {@code jdkHome} the project's JDK, {@code language} the {@link #language}
     * it reads the sources in, {@code options} its processor options.
     */
    public static List<String> command(
            Path java,
            List<Path> kspClasspath,
            String moduleName,
            List<Path> ktRoots,
            Path projectDir,
            Path outBase,
            List<String> language,
            String jvmTarget,
            Path jdkHome,
            List<Path> libs,
            List<String> options,
            List<Path> processorCp) {
        List<String> cmd = new ArrayList<>();
        cmd.add(java.toString());
        cmd.addAll(JvmOptions.batchFlags(1));
        cmd.add("-cp");
        cmd.add(Classpaths.join(kspClasspath));
        cmd.add(KspResolver.KSP_MAIN);
        cmd.add("-module-name=" + moduleName);
        cmd.add("-source-roots=" + Classpaths.join(ktRoots));
        cmd.add("-java-source-roots=" + Classpaths.join(ktRoots));
        cmd.add("-project-base-dir=" + projectDir.toAbsolutePath());
        cmd.add("-output-base-dir=" + outBase.toAbsolutePath());
        cmd.add("-caches-dir=" + outBase.resolve("caches").toAbsolutePath());
        cmd.add("-class-output-dir=" + outBase.resolve("classes").toAbsolutePath());
        cmd.add("-kotlin-output-dir=" + outBase.resolve("kotlin").toAbsolutePath());
        cmd.add("-java-output-dir=" + outBase.resolve("java").toAbsolutePath());
        cmd.add("-resource-output-dir=" + outBase.resolve("resources").toAbsolutePath());
        cmd.addAll(language);
        cmd.add("-jvm-target=" + jvmTarget);
        cmd.add("-jdk-home=" + jdkHome.toAbsolutePath());
        cmd.add("-libraries=" + Classpaths.join(libs));
        // KSP's map syntax joins entries with the platform path separator, same as its list
        // args; relative option paths resolve against the module dir (the KSP process CWD).
        if (!options.isEmpty()) {
            cmd.add("-processor-options=" + String.join(Classpaths.SEPARATOR, options));
        }
        // The trailing processor classpath is the WHOLE [java.processor-dependencies]
        // closure — a provider jar (room-compiler) loads its own deps from it.
        cmd.add(Classpaths.join(processorCp));
        return cmd;
    }

    /** What KSP's {@code -jvm-default-mode} is where kotlinc has the deprecated {@code -Xjvm-default}. */
    private static final Map<String, String> OLD_JVM_DEFAULT =
            Map.of("all", "no-compatibility", "all-compatibility", "enable");

    /**
     * The language a round reads the sources in: the Kotlin compile's, at {@code kotlinVersion}
     * unless its arguments {@code kotlinc} say another. KSP takes the versions and how an interface's
     * default methods compile; it has no argument for a language feature or an opt-in, and resolves
     * code that needs one without.
     */
    public static List<String> language(String kotlinVersion, List<String> kotlinc) {
        String said = KotlincArgs.value(kotlinc, "-language-version");
        String language = said == null ? majorMinor(kotlinVersion) : said;
        String api = KotlincArgs.value(kotlinc, "-api-version");
        List<String> out = new ArrayList<>();
        out.add("-language-version=" + language);
        out.add("-api-version=" + (api == null ? language : api));
        String jvmDefault = KotlincArgs.value(kotlinc, "-jvm-default");
        String old = KotlincArgs.value(kotlinc, "-Xjvm-default");
        if (jvmDefault == null && old != null) jvmDefault = OLD_JVM_DEFAULT.getOrDefault(old, old);
        if (jvmDefault != null) out.add("-jvm-default-mode=" + jvmDefault);
        return out;
    }

    /** {@link #kspDiagnostics} as severity and message pairs, for a caller outside this package. */
    public static List<String[]> diagnostics(String output) {
        List<String[]> out = new ArrayList<>();
        for (KspDiagnostic d : kspDiagnostics(output)) out.add(new String[] {d.severity(), d.message()});
        return out;
    }

    /** The {@code major.minor} language level of a full Kotlin version ({@code 2.4.0} → 2.4). */
    static String majorMinor(String version) {
        int first = version.indexOf('.');
        int second = version.indexOf('.', first + 1);
        return second > 0 ? version.substring(0, second) : version;
    }
}
