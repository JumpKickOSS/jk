// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SearchCeiling;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.guard.api.Blank;
import cc.jumpkick.guard.api.Text;
import cc.jumpkick.guard.api.runtime.TextView;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Profile;
import cc.jumpkick.testing.RepoRoot;
import cc.jumpkick.wire.EnginePaths;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every environment variable a test reads reaches the JVM it runs in. jk forks a test JVM from an
 * allow-list, not from the shell, so a name its module does not forward reads as unset: a capture
 * mode that never captures, a tool home that skips its test on every machine. The names come out
 * of the test sources; what reaches comes out of each module's manifest and the engine's own
 * allow-list, never restated.
 */
@Tag("tree")
class TestEnvForwardedTest {

    /** A read by name: the JDK's own, and the host facade that wraps it. */
    private static final Pattern GETENV = Pattern.compile("\\b(?:System\\.getenv|ProcessEnv\\.get)\\s*\\(");

    /** {@code System.getenv().get("X")} and {@code getOrDefault("X", …)}: a named read through the map. */
    private static final Pattern MAP_READ = Pattern.compile("\\s*\\.\\s*(?:get|getOrDefault)\\s*\\(\\s*\"([^\"]+)\"");

    /** JUnit's conditions read the environment of the JVM that evaluates them, the test JVM. */
    private static final Pattern CONDITION = Pattern.compile("@(?:Enabled|Disabled)IfEnvironmentVariable\\b");

    private static final Pattern NAMED = Pattern.compile("named\\s*=\\s*\"([^\"]+)\"");
    private static final Pattern LITERAL = Pattern.compile("\"([^\"]+)\"");
    private static final Pattern CONSTANT = Pattern.compile("(?:([A-Z]\\w*)\\.)?([A-Z][A-Z0-9_]*)");

    /**
     * What the launcher sets on every test JVM beyond the names it inherits: the JDK it runs under
     * ({@code WorkerEnv}), the nested engine's listeners and self-update switch and the search
     * ceilings ({@code TestEnv.forModule}), and the fast tier's walls ({@code ForkSpec}).
     */
    private static final Set<String> LAUNCHER = Set.of(
            "JAVA_HOME",
            "JK_HTTP_ENABLED",
            "JK_HTTP_PORT",
            "JK_SELF_UPDATE",
            SearchCeiling.ENV,
            Http.DENY_HOSTS_ENV,
            EnginePaths.NO_SPAWN_ENV);

    /** A module that pins Node.js runs its tests with that Node.js named. */
    private static final String NODE_HOME = "NODE_HOME";

    /**
     * Reads whose name is computed, keyed {@code <file> | <argument>}: each iterates the names its
     * JVM already has, asks a store root for names the harness masks, or runs in a child process
     * whose environment its test sets.
     */
    private static final Set<String> COMPUTED = Set.of(
            "plugins/generator/src/test/java/cc/jumpkick/generate/StubTool.java"
                    + " | argv.get(argv.indexOf(\"--env\") + 1)",
            "server/resolver/src/test/java/cc/jumpkick/resolver/QuarkusLockPerfTest.java | k",
            "shared/core/src/test/java/cc/jumpkick/config/BuildEnvToolchainTest.java | k",
            "shared/core/src/test/java/cc/jumpkick/config/BuildEnvToolchainTest.java | name");

    private record Read(int line, String name, boolean computed) {}

    /** The names a module's test JVM is handed, beyond the defaults every test JVM gets. */
    private record Reach(boolean everything, Set<String> names) {

        boolean has(String name) {
            return everything || names.contains(name) || reachesEveryTestJvm(name);
        }
    }

    /** A read that reaches no test JVM on purpose, keyed {@code <file> | <name>}, with why. */
    private static final Map<String, String> ELSEWHERE = Map.of(
            "server/engine/src/test/java/cc/jumpkick/runtime/base/KtsReaderCarrierProbe.java | CLASSPATH",
            "a child JVM: it reads the CLASSPATH its test hands the child",
            "server/io/src/test/java/cc/jumpkick/repo/SettingsXmlCredentialStubTest.java | JK_SETTINGS_STUB_PW",
            "the test asserts the serving process does not have it; only the requesting shell does",
            "shared/plugin-sdk/src/test/java/cc/jumpkick/plugin/build/EnvEchoMain.java | JK_TOOLRUN_PROBE",
            "a tool's child process: it reads the environment its test hands the child");

    /** What a scan found: how many reads, the reads that never arrive, and the exceptions they used. */
    private record Scan(int reads, List<String> sites, Set<String> used) {}

    @Test
    void every_variable_a_test_reads_reaches_its_jvm() {
        Path root = RepoRoot.find(TestEnvForwardedTest.class);
        Scan scan = scan(root);
        assertThat(scan.reads()).as("environment reads found in test sources").isGreaterThan(30);
        assertThat(scan.sites())
                .as("forward the bare name in the module's [test] env, or read a property the harness sets")
                .isEmpty();
        Set<String> declared = new TreeSet<>(COMPUTED);
        declared.addAll(ELSEWHERE.keySet());
        assertThat(scan.used()).as("an exception no read uses is deleted").containsExactlyElementsOf(declared);
    }

    @Test
    void a_read_its_module_does_not_forward_is_found(@TempDir Path root) throws Exception {
        plant(root, "jk.toml", """
                name = "demo"
                version = "1"

                [java]
                group = "com.example"

                [workspace]
                members = ["a"]
                """);
        plant(root, "a/jk.toml", """
                name = "a"
                version = "1"

                [java]
                group = "com.example"

                [test]
                env = ["FORWARDED"]
                """);
        plant(root, "a/src/test/java/Names.java", "class Names { static final String DUMP = \"DUMP_DIR\"; }\n");
        plant(root, "a/src/test/java/ReadsTest.java", """
                @EnabledIfEnvironmentVariable(named = "GATED", matches = "1")
                class ReadsTest {
                    String a = System.getenv("FORWARDED");
                    String b = System.getenv("PATH");
                    String c = System.getenv("TOOL_HOME");
                    String d = ProcessEnv.get(Names.DUMP);
                    String e = System.getenv().getOrDefault("MAPPED", "");
                    String f = System.getenv(prefix + "_X");
                    String g = "System.getenv(\\"QUOTED\\")"; // System.getenv("COMMENTED")
                }
                """);
        plant(root, "a/src/fixtures/java/Shared.java", "class Shared { String s = System.getenv(\"FORWARDED\"); }\n");
        String file = "a/src/test/java/ReadsTest.java:";
        assertThat(scan(root).sites())
                .containsExactlyInAnyOrder(
                        file + "1: GATED never reaches a's test JVM: forward it in a/jk.toml",
                        file + "5: TOOL_HOME never reaches a's test JVM: forward it in a/jk.toml",
                        file + "6: DUMP_DIR never reaches a's test JVM: forward it in a/jk.toml",
                        file + "7: MAPPED never reaches a's test JVM: forward it in a/jk.toml",
                        file + "8: the name is computed (prefix + \"_X\"): list what it can be in COMPUTED",
                        "a/src/fixtures/java/Shared.java:1: FORWARDED is read by a fixture, which runs in the test"
                                + " JVM of every module that uses it");
    }

    private static void plant(Path root, String rel, String body) throws Exception {
        Path file = root.resolve(rel);
        Files.createDirectories(file.getParent());
        Files.writeString(file, body);
    }

    private static Scan scan(Path root) {
        Text text = new TextView(root, List.of(root));
        JkBuild workspace = parse(text, "jk.toml");
        Map<String, List<String>> sourcesByType = new HashMap<>();
        for (String f : text.files("**/src/**/*.java")) {
            String simple = f.substring(f.lastIndexOf('/') + 1, f.length() - ".java".length());
            sourcesByType.computeIfAbsent(simple, k -> new ArrayList<>()).add(f);
        }
        List<String> sites = new ArrayList<>();
        Set<String> used = new TreeSet<>();
        int reads = 0;
        for (String manifest : text.files("**/jk.toml")) {
            String module = manifest.contains("/") ? manifest.substring(0, manifest.lastIndexOf('/')) : "";
            if (!workspace.workspaceModules().contains(module)) continue;
            JkBuild build = parse(text, manifest);
            Set<String> names = new HashSet<>(profileNames(workspace));
            names.addAll(profileNames(build));
            for (EnvDecl d : build.build().testEnv()) names.add(d.name());
            names.addAll(build.build().env().declared());
            if (!build.project().nodeSpec().isEmpty()) names.add(NODE_HOME);
            Reach own = new Reach(build.build().env().inherit(), names);
            for (String set : List.of("test", "fixtures")) {
                boolean fixtures = set.equals("fixtures");
                for (String rel : text.files(module + "/src/" + set + "/**/*")) {
                    if (!rel.endsWith(".java") && !rel.endsWith(".kt")) continue;
                    for (Read r : reads(text, rel, sourcesByType)) {
                        reads++;
                        String key = rel + " | " + r.name();
                        String at = rel + ":" + r.line() + ": ";
                        if (r.computed()) {
                            if (COMPUTED.contains(key)) used.add(key);
                            else
                                sites.add(at + "the name is computed (" + r.name()
                                        + "): list what it can be in COMPUTED");
                            continue;
                        }
                        String name = r.name();
                        if (fixtures ? reachesEveryTestJvm(name) : own.has(name)) continue;
                        if (ELSEWHERE.containsKey(key)) used.add(key);
                        else
                            sites.add(at
                                    + name
                                    + (fixtures
                                            ? " is read by a fixture, which runs in the test JVM of every module that"
                                                    + " uses it"
                                            : " never reaches " + module + "'s test JVM: forward it in " + manifest));
                    }
                }
            }
        }
        return new Scan(reads, sites, used);
    }

    private static JkBuild parse(Text text, String manifest) {
        return JkBuildParser.parse(text.blanked(manifest, Blank.NONE));
    }

    /** Inherited from the engine (the allow-list on either platform's spelling) or set by the launcher. */
    private static boolean reachesEveryTestJvm(String name) {
        return WorkerEnv.allowed(name, false) || WorkerEnv.allowed(name, true) || LAUNCHER.contains(name);
    }

    /** The variables a profile or a suite of {@code build} hands its test JVMs. */
    private static Set<String> profileNames(JkBuild build) {
        Set<String> out = new HashSet<>();
        for (Profile p : build.profiles().byName().values()) out.addAll(p.env().keySet());
        for (DeclaredSuite s : build.build().testSuites().values())
            out.addAll(s.settings().env().keySet());
        return out;
    }

    /** Every environment read in one source file: by name, through the map, or by a JUnit condition. */
    private static List<Read> reads(Text text, String rel, Map<String, List<String>> sourcesByType) {
        String code = text.blanked(rel, Blank.COMMENTS_AND_STRINGS);
        if (!code.contains("getenv") && !code.contains("ProcessEnv.get") && !code.contains("IfEnvironmentVariable"))
            return List.of();
        String src = text.blanked(rel, Blank.COMMENTS);
        if (src.length() != code.length())
            throw new IllegalStateException(rel + ": the two blanked views differ in length; offsets do not line up");
        List<Read> out = new ArrayList<>();
        Matcher m = GETENV.matcher(code);
        while (m.find()) {
            int open = m.end();
            int close = closing(code, open);
            int line = line(code, m.start());
            if (close < 0) {
                out.add(new Read(
                        line,
                        code.substring(open, Math.min(code.length(), open + 40)).strip(),
                        true));
                continue;
            }
            String arg = src.substring(open, close).strip();
            if (arg.isEmpty()) {
                Matcher map = MAP_READ.matcher(src).region(close + 1, src.length());
                if (map.lookingAt()) out.add(new Read(line, map.group(1), false));
                continue;
            }
            String name = resolve(text, src, arg, sourcesByType);
            out.add(name != null ? new Read(line, name, false) : new Read(line, arg, true));
        }
        Matcher c = CONDITION.matcher(code);
        while (c.find()) {
            int open = code.indexOf('(', c.end());
            int close = open < 0 ? -1 : closing(code, open + 1);
            Matcher named = close < 0 ? null : NAMED.matcher(src.substring(open, close));
            if (named != null && named.find()) out.add(new Read(line(code, c.start()), named.group(1), false));
        }
        return out;
    }

    /** The name {@code arg} spells: a literal, a constant of this file, or {@code Type.CONSTANT}; else null. */
    private static @Nullable String resolve(
            Text text, String src, String arg, Map<String, List<String>> sourcesByType) {
        Matcher lit = LITERAL.matcher(arg);
        if (lit.matches()) return lit.group(1);
        Matcher constant = CONSTANT.matcher(arg);
        if (!constant.matches()) return null;
        Pattern declared = Pattern.compile("\\b" + constant.group(2) + "\\s*=\\s*\"([^\"]+)\"");
        if (constant.group(1) == null) {
            Matcher d = declared.matcher(src);
            return d.find() ? d.group(1) : null;
        }
        for (String owner : sourcesByType.getOrDefault(constant.group(1), List.of())) {
            Matcher d = declared.matcher(text.blanked(owner, Blank.COMMENTS));
            if (d.find()) return d.group(1);
        }
        return null;
    }

    /** The offset of the parenthesis closing the one before {@code from}, or -1 within a short reach. */
    private static int closing(String code, int from) {
        int depth = 1;
        for (int i = from; i < code.length() && i < from + 400; i++) {
            char ch = code.charAt(i);
            if (ch == '(') depth++;
            else if (ch == ')' && --depth == 0) return i;
        }
        return -1;
    }

    private static int line(String code, int offset) {
        int line = 1;
        for (int i = 0; i < offset; i++) if (code.charAt(i) == '\n') line++;
        return line;
    }
}
