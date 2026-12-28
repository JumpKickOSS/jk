// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.model.TestJvm;
import java.io.IOException;
import java.io.StringReader;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.TreeSet;
import org.apache.maven.model.Model;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The one {@code [java.test] jvm-args} / {@code system-properties} pair a module has. Surefire fills
 * it; Failsafe fills whichever half Surefire left empty, and what it cannot land is a row, since
 * jk runs every suite with the same test JVM settings.
 */
final class TestJvmSettings {

    private final List<String> jvmArgs = new ArrayList<>();
    private final Map<String, String> properties = new LinkedHashMap<>();
    /** {@code <reuseForks>false</reuseForks>}: a fresh test JVM per class ({@code [java.test] classes-per-jvm = 1}). */
    private boolean jvmPerClass;

    final @Nullable PortablePaths paths;

    TestJvmSettings(@Nullable PortablePaths paths) {
        this.paths = paths;
    }

    TestJvm toTestJvm() {
        return new TestJvm(jvmArgs, properties).withClassesPerJvm(jvmPerClass ? 1 : 0);
    }

    /**
     * {@code <argLine>} tokens minus the JaCoCo agent (coverage is {@code jk test -T}); the {@code
     * argLine} property counts when the plugin declares none. Failsafe's values behind Surefire's are a row.
     */
    void take(List<Xpp3Dom> configs, String label, Model model, ImportReport.Builder report) {
        Source from = new Source(label, new ArgLineValues(model), paths, report);
        List<String> args = new ArrayList<>();
        Map<String, String> props = new LinkedHashMap<>();
        boolean configured = false;
        for (Xpp3Dom config : configs) {
            // reuseForks = false with forked JVMs (forkCount above 0): each class in a JVM of
            // its own, which the argLine's heap (commons-io's -Xmx25M) is sized for.
            boolean reuse = EnvValues.parseBool(PluginFacts.usable(PluginFacts.text(config.getChild("reuseForks"))))
                    .orElse(true);
            String forks = PluginFacts.usable(PluginFacts.text(config.getChild("forkCount")));
            if (!reuse && !inProcess(forks)) jvmPerClass = true;
            String argLine = PluginFacts.text(config.getChild("argLine"));
            if (argLine != null) {
                configured = true;
                args.addAll(jvmArgs(argLine, from));
            }
            props.putAll(systemProperties(config, from));
            providerProperties(config, from).forEach(props::putIfAbsent);
        }
        if (!configured) {
            String argLine = model.getProperties().getProperty("argLine");
            if (argLine != null) args.addAll(jvmArgs(argLine, from));
        }
        if (!jvmPerClass && args.stream().anyMatch(TestJvmSettings::mocksTheJvm)) {
            jvmPerClass = true;
            report.warning(label + " <argLine>: JMockit replaces methods for every test in a JVM, and jk gives a JVM"
                    + " classes in an order of its own; written as [java.test] classes-per-jvm = 1, a JVM for each"
                    + " test class");
        }
        if (!args.isEmpty()) {
            if (jvmArgs.isEmpty()) {
                jvmArgs.addAll(args);
            } else if (!jvmArgs.equals(args)) {
                report.warning(label + " <argLine> " + String.join(" ", args)
                        + ": not imported; merge it into [java.test] jvm-args by hand");
            }
        }
        if (!props.isEmpty()) {
            if (properties.isEmpty()) {
                properties.putAll(props);
            } else if (!properties.equals(props)) {
                report.warning(label + " system properties " + render(props)
                        + ": not imported; merge them into [java.test] system-properties by hand");
            }
        }
    }

    /**
     * JMockit's agent. What one test class mocks ({@code java.nio.file.Files} in swagger-parser) is
     * mocked for the whole JVM: in a JVM that ran several classes, swagger-parser's found the mocks of
     * the ones before them, and the runner itself failed on a mocked file attribute.
     */
    private static boolean mocksTheJvm(String arg) {
        return arg.startsWith("-javaagent:") && arg.contains("jmockit");
    }

    /** Surefire's {@code forkCount} 0 (or {@code 0C}): the tests run in Maven's JVM, no fork to renew. */
    private static boolean inProcess(@Nullable String forkCount) {
        if (forkCount == null) return false;
        String n = forkCount.strip();
        if (n.endsWith("C") || n.endsWith("c")) n = n.substring(0, n.length() - 1);
        try {
            return Double.parseDouble(n) == 0;
        } catch (NumberFormatException notANumber) {
            return false;
        }
    }

    private static String render(Map<String, String> props) {
        List<String> out = new ArrayList<>();
        props.forEach((k, v) -> out.add("-D" + k + "=" + v));
        return String.join(" ", out);
    }

    /** Where a run's settings come from, and where what cannot be carried is said. */
    private record Source(
            String label, ArgLineValues values, @Nullable PortablePaths paths, ImportReport.Builder report) {}

    /**
     * The argLine's tokens, their placeholders as Surefire fills them ({@link ArgLineValues}), minus
     * the JaCoCo agent. A token left with one is a row.
     */
    private static List<String> jvmArgs(String argLine, Source from) {
        List<String> out = new ArrayList<>();
        List<String> open = new ArrayList<>();
        for (String token : tokens(from.values().fill(argLine))) {
            if (token.isEmpty()) continue;
            if (token.startsWith("-javaagent:") && token.contains("jacoco")) continue;
            if (ArgLineValues.open(token)) {
                open.add(token);
                continue;
            }
            String portable = portablePath("<argLine> " + token, token, from.paths(), from.label(), from.report());
            if (portable != null) out.add(portable);
        }
        if (!open.isEmpty()) {
            from.report()
                    .warning(from.label() + " <argLine> " + String.join(" ", open)
                            + ": Maven placeholder; not imported, and the tests run without it. Add it to [java.test]"
                            + " jvm-args (an agent of a test dependency is -javaagent:${jar:group:artifact})");
        }
        return out;
    }

    /**
     * {@code argLine} split as Surefire splits it: at white space outside quotes, the quotes
     * themselves left out ({@code "-Dname=a b"} is one argument).
     */
    static List<String> tokens(String argLine) {
        List<String> out = new ArrayList<>();
        StringBuilder token = new StringBuilder();
        boolean within = false;
        char quote = 0;
        for (char c : argLine.toCharArray()) {
            if (quote != 0) {
                if (c == quote) quote = 0;
                else token.append(c);
            } else if (c == '"' || c == '\'') {
                quote = c;
                within = true;
            } else if (Character.isWhitespace(c)) {
                if (within) out.add(token.toString());
                token.setLength(0);
                within = false;
            } else {
                token.append(c);
                within = true;
            }
        }
        if (within) out.add(token.toString());
        return out;
    }

    /**
     * {@code <systemPropertyVariables><k>v</k>} and {@code <systemProperties><property>} as {@code
     * k -> v}. A value the effective model left uninterpolated ({@code ${…}} / {@code @{…}}) names a
     * build-time path or a plugin placeholder jk has no value for; it is a row, not a property.
     */
    private static Map<String, String> systemProperties(Xpp3Dom config, Source from) {
        Map<String, String> out = new LinkedHashMap<>();
        Xpp3Dom variables = config.getChild("systemPropertyVariables");
        if (variables != null) {
            for (Xpp3Dom variable : variables.getChildren()) {
                put(out, variable.getName(), PluginFacts.text(variable), from);
            }
        }
        Xpp3Dom properties = config.getChild("systemProperties");
        if (properties != null) {
            for (Xpp3Dom property : properties.getChildren()) {
                String name = PluginFacts.child(property, "name");
                if (name != null) {
                    put(out, name, PluginFacts.text(property.getChild("value")), from);
                }
            }
        }
        return out;
    }

    /**
     * What {@code <properties>} hands the test framework: the lines of {@code
     * <configurationParameters>} are JUnit Platform parameters, which it also reads from the test
     * JVM's system properties; any other is a row.
     */
    private static Map<String, String> providerProperties(Xpp3Dom config, Source from) {
        Map<String, String> out = new LinkedHashMap<>();
        Xpp3Dom declared = config.getChild("properties");
        if (declared == null) return out;
        List<String> others = new ArrayList<>();
        for (Xpp3Dom child : declared.getChildren()) {
            String named = PluginFacts.child(child, "name");
            String name = named == null ? child.getName() : named;
            String value = PluginFacts.text(named == null ? child : child.getChild("value"));
            if (!name.equals("configurationParameters")) {
                others.add(name);
                continue;
            }
            Properties parameters = new Properties();
            try {
                parameters.load(new StringReader(value == null ? "" : value));
            } catch (IOException | IllegalArgumentException malformed) {
                others.add(name);
                continue;
            }
            for (String key : new TreeSet<>(parameters.stringPropertyNames()))
                put(out, key, parameters.getProperty(key), from);
        }
        if (!others.isEmpty()) {
            from.report()
                    .warning(
                            from.label() + " <properties> " + String.join(", ", others)
                                    + ": not imported; they set how the test framework runs, so see what the tests need of them");
        }
        return out;
    }

    private static void put(Map<String, String> out, String name, @Nullable String raw, Source from) {
        String value = raw == null ? "" : from.values().fill(raw.trim());
        String label = from.label();
        if (ArgLineValues.open(value)) {
            from.report()
                    .warning(label + " system property " + name + "=" + value
                            + ": Maven placeholder; set it in [java.test] system-properties");
            return;
        }
        PortablePaths paths = from.paths();
        String portable = portablePath("system property " + name, value, paths, label, from.report());
        if (portable == null) return;
        out.put(name, portable);
        // Maven's build directory of a member; a single module's is where jk's is.
        if (paths != null
                && !paths.module().equals(paths.root())
                && (portable.equals(OutputDirs.TARGET) || portable.startsWith(OutputDirs.TARGET + "/"))) {
            from.report()
                    .warning(label + " system property " + name + " is " + portable
                            + ", a path of Maven's build directory of this module, written as is; JumpKick builds a"
                            + " member under the root's target/, so a test that reads what the build put there finds"
                            + " nothing: point it at the member's file there");
        }
    }

    /**
     * The effective model interpolates {@code ${project.basedir}}, {@code ${project.build.directory}}
     * and the like into this checkout's absolute paths. A path in the reactor is written from the
     * module's directory, since jk forks the test JVM there as Surefire does. A value with any other
     * path of this machine is null, and an absolute path the POM itself writes ({@code /dev/urandom})
     * stays; each is a row.
     */
    static @Nullable String portablePath(
            String what, String value, @Nullable PortablePaths paths, String label, ImportReport.Builder report) {
        if (paths == null) return value;
        String portable = paths.portable(value);
        if (portable == null) {
            report.warning(label + " " + what + " names a path on this machine and is not imported; set it in"
                    + " [java.test] if the tests need it");
        } else if (PortablePaths.isAbsolute(portable)) {
            report.warning(label + " " + what + " is the absolute path " + portable
                    + ", written as is; a machine without it needs another");
        }
        return portable;
    }
}
