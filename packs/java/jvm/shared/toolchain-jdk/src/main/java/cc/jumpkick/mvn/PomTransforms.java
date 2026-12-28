// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * A module's {@code [java.transform]} entries as executions of {@code exec-maven-plugin}, which runs
 * the class over {@code target/classes} itself once Maven has compiled it. An entry with a tool of
 * its own is left out, for that plugin's class path is the module's; so is one that says a word the
 * POM has none for. Each is named in the report.
 */
final class PomTransforms {

    private static final String EXEC_PLUGIN = "3.8.0"; // org.codehaus.mojo:exec-maven-plugin

    private static final Pattern VARIABLE = Pattern.compile("\\$\\{([^}]*)}");

    private PomTransforms() {}

    static void append(StringBuilder sb, JkBuild jk, ImportReport.Builder report) {
        PluginConfig config = jk.pluginConfigs().get("transformer");
        if (config == null) return;
        StringBuilder executions = new StringBuilder();
        config.entries().forEach((name, entry) -> {
            String execution = execution(name, entry, report);
            if (execution != null) executions.append(execution);
        });
        if (executions.isEmpty()) return;
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.codehaus.mojo</groupId>\n");
        sb.append("        <artifactId>exec-maven-plugin</artifactId>\n");
        sb.append("        <version>").append(EXEC_PLUGIN).append("</version>\n");
        sb.append("        <executions>\n").append(executions).append("        </executions>\n");
        sb.append("      </plugin>\n");
    }

    private static @Nullable String execution(String name, Map<String, Object> entry, ImportReport.Builder report) {
        String where = "[java.transform." + name + "]";
        String main = entry.get("main") instanceof String s ? s : null;
        if (main == null || entry.containsKey("tool")) {
            report.warning(where + " tool: the step, which the classes may need, is dropped");
            return null;
        }
        boolean tests = "test".equals(entry.get("classes"));
        List<String> jvmArgs = said(entry.get("jvm-args"), tests);
        List<String> args = said(entry.get("args"), tests);
        if (jvmArgs == null || args == null) {
            report.warning(where + " args use a variable Maven has no value for; the step is dropped");
            return null;
        }
        if (entry.get("secret-env") instanceof Map<?, ?> secrets && !secrets.isEmpty()) {
            report.warning(where + " secret-env dropped");
        }
        StringBuilder sb = new StringBuilder("          <execution>\n");
        PomExporter.element(sb, "            ", "id", name);
        PomExporter.element(sb, "            ", "phase", tests ? "process-test-classes" : "process-classes");
        sb.append("            <goals><goal>exec</goal></goals>\n            <configuration>\n");
        PomExporter.element(sb, "              ", "executable", "java");
        PomExporter.element(
                sb,
                "              ",
                "classpathScope",
                tests ? "test" : "compile".equals(entry.get("classpath")) ? "compile" : "runtime");
        if (entry.get("env") instanceof Map<?, ?> env && !env.isEmpty()) {
            sb.append("              <environmentVariables>\n");
            env.forEach((key, value) ->
                    PomExporter.element(sb, "                ", String.valueOf(key), String.valueOf(value)));
            sb.append("              </environmentVariables>\n");
        }
        sb.append("              <arguments>\n");
        for (String arg : jvmArgs) PomExporter.element(sb, "                ", "argument", arg);
        PomExporter.element(sb, "                ", "argument", "-classpath");
        sb.append("                <classpath/>\n");
        PomExporter.element(sb, "                ", "argument", main);
        for (String arg : args) PomExporter.element(sb, "                ", "argument", arg);
        sb.append("              </arguments>\n            </configuration>\n          </execution>\n");
        return sb.toString();
    }

    /** The arguments with the step's variables as Maven's; null when one of them has none. */
    private static @Nullable List<String> said(@Nullable Object raw, boolean tests) {
        List<String> out = new ArrayList<>();
        if (!(raw instanceof List<?> list)) return out;
        for (Object arg : list) {
            Matcher m = VARIABLE.matcher(String.valueOf(arg));
            StringBuilder said = new StringBuilder();
            while (m.find()) {
                String to = switch (m.group(1)) {
                    case "classes" ->
                        tests ? "${project.build.testOutputDirectory}" : "${project.build.outputDirectory}";
                    case "module.dir" -> "${project.basedir}";
                    default -> null;
                };
                if (to == null) return null;
                m.appendReplacement(said, Matcher.quoteReplacement(to));
            }
            out.add(m.appendTail(said).toString());
        }
        return out;
    }
}
