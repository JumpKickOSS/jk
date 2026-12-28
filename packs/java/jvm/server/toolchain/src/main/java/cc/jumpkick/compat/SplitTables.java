// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static cc.jumpkick.compat.JkBuildRenderer.PACK;
import static cc.jumpkick.compat.JkBuildRenderer.header;
import static cc.jumpkick.compat.JkBuildRenderer.inlineTable;
import static cc.jumpkick.compat.JkBuildRenderer.list;
import static cc.jumpkick.compat.JkBuildRenderer.quote;

import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.TestCache;
import cc.jumpkick.model.TestFailureMode;
import cc.jumpkick.model.TestJdkSpec;
import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * The tables with a half every language has and a half the Java pack owns, as {@link
 * JkBuildRenderer} writes them: {@code [test]} and {@code [java.test]}, each suite's {@code
 * [test.suites.<name>]} and {@code [java.test.suites.<name>]}, {@code [format]} and {@code
 * [java.format]}, {@code [profiles.<name>]} and {@code [profiles.<name>.java]}, {@code [publish]} and
 * {@code [java.publish]}. A half with no key is not written.
 */
final class SplitTables {

    private SplitTables() {}

    /** One {@code [test.suites.<name>]} and its {@code [java.test.suites.<name>]} per suite. */
    static void suites(StringBuilder sb, BuildBlock build) {
        // A suite's tag routing, environment and timeout are any language's ([test.suites.<name>]);
        // its class patterns and JVM flags are the pack's ([java.test.suites.<name>]).
        build.testSuites().forEach((suite, spec) -> {
            StringBuilder core = new StringBuilder();
            StringBuilder jvm = new StringBuilder();
            if (!spec.classes().isEmpty())
                jvm.append("classes = ").append(list(spec.classes())).append('\n');
            if (spec.claimsTags() || spec.untagged())
                core.append("tags = ").append(list(spec.tags())).append('\n');
            if (!spec.excludeClasses().isEmpty()) {
                jvm.append("exclude-classes = ")
                        .append(list(spec.excludeClasses()))
                        .append('\n');
            }
            if (!spec.excludeTags().isEmpty()) {
                core.append("exclude-tags = ").append(list(spec.excludeTags())).append('\n');
            }
            SuiteSettings run = spec.settings();
            if (!run.env().isEmpty())
                core.append("env = ").append(inlineTable(run.env())).append('\n');
            if (!run.jvmArgs().isEmpty())
                jvm.append("jvm-args = ").append(list(run.jvmArgs())).append('\n');
            if (!run.systemProperties().isEmpty()) {
                jvm.append("system-properties = ")
                        .append(inlineTable(run.systemProperties()))
                        .append('\n');
            }
            if (run.timeoutMs() != null)
                core.append("timeout = \"").append(run.timeoutMs()).append("ms\"\n");
            if (spec.explicit()) core.append("explicit = true\n");
            if (!core.isEmpty() || jvm.isEmpty())
                sb.append("\n[test.suites.").append(suite).append("]\n").append(core);
            if (!jvm.isEmpty()) sb.append(header("test.suites." + suite)).append(jvm);
        });
    }

    static void test(StringBuilder sb, BuildBlock build) {
        if (build.testExtraSrc().isEmpty()
                && build.fixtures() == null
                && build.testExcludeClasses().isEmpty()
                && build.testScan().isDefault()
                && build.testExcludeSrc().isEmpty()
                && build.sourceGlobs().testInclude().isEmpty()
                && build.testExcludeDependencies().isEmpty()
                && build.testFailures() == TestFailureMode.FAIL
                && build.testFastMethodBudgetMs() == 0
                && build.testIdleTimeoutMs() == 0
                && build.testCache() == TestCache.CLASS
                && build.testJvm().isEmpty()
                && build.testEnv().isEmpty()
                && build.testJdk().isEmpty()) {
            return;
        }
        // Selection by tags, failures, timing, the cache and the environment are any language's
        // ([test]); the JDK, fixtures, source roots, class patterns and the JVM are the pack's
        // ([java.test]).
        StringBuilder core = new StringBuilder();
        StringBuilder jvm = new StringBuilder();
        if (!build.testJdk().isEmpty())
            jvm.append("jdk = ").append(TestJdkSpec.tomlOf(build.testJdk())).append('\n');
        if (build.fixtures() != null)
            jvm.append("fixtures = ")
                    .append(
                            build.fixtures().equals(BuildBlock.DEFAULT_FIXTURES)
                                    ? "true"
                                    : build.fixtures().equals(BuildBlock.NO_FIXTURES)
                                            ? "false"
                                            : quote(Objects.requireNonNull(build.fixtures())))
                    .append('\n');
        if (!build.testExtraSrc().isEmpty())
            jvm.append("extra-src = ").append(list(build.testExtraSrc())).append('\n');
        TestScanToml.renderSources(jvm, build.sourceGlobs().testInclude(), build.testExcludeSrc());
        if (!build.testExcludeClasses().isEmpty())
            jvm.append("exclude-classes = ")
                    .append(list(build.testExcludeClasses()))
                    .append('\n');
        TestScanToml.render(jvm, build.testScan());
        if (!build.testExcludeDependencies().isEmpty())
            jvm.append("exclude-dependencies = ")
                    .append(list(build.testExcludeDependencies()))
                    .append('\n');
        if (build.testFailures() != TestFailureMode.FAIL)
            core.append("failures = ")
                    .append(quote(build.testFailures().wireName()))
                    .append('\n');
        long budget = build.testFastMethodBudgetMs();
        if (budget > 0)
            core.append("fast-method-budget = ")
                    .append(quote(budget % 1000 == 0 ? budget / 1000 + "s" : budget + "ms"))
                    .append('\n');
        if (build.testCache() != TestCache.CLASS)
            core.append("cache = ").append(quote(build.testCache().wireName())).append("\n");
        long idle = build.testIdleTimeoutMs();
        if (idle > 0)
            core.append("idle-timeout = ")
                    .append(quote(idle % 1000 == 0 ? idle / 1000 + "s" : idle + "ms"))
                    .append('\n');
        if (build.testJvm().classesPerJvm() > 0)
            jvm.append("classes-per-jvm = ")
                    .append(build.testJvm().classesPerJvm())
                    .append('\n');
        if (!build.testJvm().jvmArgs().isEmpty())
            jvm.append("jvm-args = ").append(list(build.testJvm().jvmArgs())).append('\n');
        if (!build.testJvm().systemProperties().isEmpty()) {
            jvm.append("system-properties = ")
                    .append(inlineTable(build.testJvm().systemProperties()))
                    .append('\n');
        }
        if (!build.testEnv().isEmpty())
            core.append("env = ").append(envArray(build.testEnv())).append('\n');
        if (!core.isEmpty()) sb.append("\n[test]\n").append(core);
        if (!jvm.isEmpty()) sb.append(header("test")).append(jvm);
    }

    /** {@code [test] env}: a bare name forwards, a one-entry table sets. */
    private static String envArray(List<EnvDecl> decls) {
        List<String> items = new ArrayList<>();
        for (EnvDecl d : decls) {
            items.add(
                    switch (d) {
                        case EnvDecl.Forward f -> quote(f.name());
                        case EnvDecl.Set set -> inlineTable(Map.of(set.name(), set.value()));
                    });
        }
        return "[" + String.join(", ", items) + "]";
    }

    /** {@code [format]} and {@code [java.format]}, each key only when it is set. */
    static void format(StringBuilder sb, JkBuild.FormatConfig format) {
        if (format.equals(JkBuild.FormatConfig.EMPTY)) return;
        // The preset and enforcement are any language's ([format]); each JVM language's style is the
        // pack's ([java.format]).
        StringBuilder core = new StringBuilder();
        StringBuilder jvm = new StringBuilder();
        if (format.style() != null)
            core.append("style = \"").append(format.style()).append("\"\n");
        if (format.java() != null) jvm.append("java = \"").append(format.java()).append("\"\n");
        if (format.kotlin() != null)
            jvm.append("kotlin = \"").append(format.kotlin()).append("\"\n");
        if (format.enforce()) core.append("enforce = true\n");
        if (!core.isEmpty() || jvm.isEmpty()) sb.append("\n[format]\n").append(core);
        if (!jvm.isEmpty()) sb.append(header("format")).append(jvm);
    }

    /**
     * One {@code [profiles.<name>]} per profile ({@code inherits}), with its {@code javac}, {@code kotlinc}
     * and {@code jvm-args} in the pack's {@code [profiles.<name>.java]}.
     */
    static void profiles(StringBuilder sb, JkBuild jkBuild) {
        for (Profile p : jkBuild.profiles().byName().values()) {
            String name = "profiles." + MinimalToml.key(p.name());
            StringBuilder jvm = new StringBuilder();
            if (!p.javacArgs().isEmpty())
                jvm.append("javac = ").append(list(p.javacArgs())).append('\n');
            if (!p.kotlincArgs().isEmpty())
                jvm.append("kotlinc = ").append(list(p.kotlincArgs())).append('\n');
            if (!p.jvmArgs().isEmpty())
                jvm.append("jvm-args = ").append(list(p.jvmArgs())).append('\n');
            if (p.inherits() != null || jvm.isEmpty()) {
                sb.append("\n[").append(name).append("]\n");
                if (p.inherits() != null)
                    sb.append("inherits = ").append(quote(p.inherits())).append('\n');
            }
            if (!jvm.isEmpty())
                sb.append("\n[")
                        .append(name)
                        .append('.')
                        .append(PACK)
                        .append("]\n")
                        .append(jvm);
        }
    }

    /**
     * {@code [publish]} (signing and attestation, any language's) and {@code [java.publish]} (the
     * POM metadata and the release target), never a secret.
     */
    static void publish(StringBuilder sb, @Nullable PomMetadata publish) {
        if (publish == null || publish.isEmpty()) return;
        StringBuilder core = new StringBuilder();
        StringBuilder jvm = new StringBuilder();
        if (publish.name() != null)
            jvm.append("name = ").append(quote(publish.name())).append('\n');
        if (publish.url() != null)
            jvm.append("url = ").append(quote(publish.url())).append('\n');
        if (!publish.licenses().isEmpty()) {
            List<String> licenses = new ArrayList<>();
            for (PomMetadata.License l : publish.licenses()) {
                Map<String, String> t = new LinkedHashMap<>();
                t.put("name", l.name());
                if (l.url() != null) t.put("url", l.url());
                licenses.add(inlineTable(t));
            }
            jvm.append("licenses = [").append(String.join(", ", licenses)).append("]\n");
        }
        if (!publish.developers().isEmpty()) {
            List<String> developers = new ArrayList<>();
            for (PomMetadata.Developer d : publish.developers()) {
                Map<String, String> t = new LinkedHashMap<>();
                t.put("id", d.id());
                if (d.name() != null) t.put("name", d.name());
                if (d.email() != null) t.put("email", d.email());
                developers.add(inlineTable(t));
            }
            jvm.append("developers = [").append(String.join(", ", developers)).append("]\n");
        }
        PomMetadata.Scm scm = publish.scm();
        if (scm != null) {
            Map<String, String> t = new LinkedHashMap<>();
            if (scm.url() != null) t.put("url", scm.url());
            if (scm.connection() != null) t.put("connection", scm.connection());
            if (scm.developerConnection() != null) t.put("developer-connection", scm.developerConnection());
            if (!t.isEmpty()) jvm.append("scm = ").append(inlineTable(t)).append('\n');
        }
        if (publish.repository() != null)
            jvm.append("repository = ").append(quote(publish.repository())).append('\n');
        if (!publish.sign()) core.append("sign = false\n");
        if (!publish.sbom()) core.append("sbom = false\n");
        if (!publish.provenance()) core.append("provenance = false\n");
        if (publish.hold()) jvm.append("hold = true\n");
        if (publish.keyFile() != null)
            core.append("key-file = ").append(quote(publish.keyFile())).append('\n');
        if (publish.skip()) core.append("skip = true\n");
        if (!core.isEmpty()) sb.append("\n[publish]\n").append(core);
        if (!jvm.isEmpty()) sb.append(header("publish")).append(jvm);
    }
}
