// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.BuildLogicGroovyHost;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** A build-logic script's op and environment, without the script hosts themselves. */
class BuildLogicTest {

    @TempDir
    Path dir;

    /** A cancelled step starts no script and reports no failure of one. */
    @ParameterizedTest
    @ValueSource(strings = {"KTS", "GROOVY"})
    @Timeout(60)
    void a_cancelled_step_is_cancelled_and_not_a_failed_script(String kind) throws Exception {
        ByteArrayOutputStream wire = new ByteArrayOutputStream();
        List<Object> jars = new ArrayList<>();
        for (var jar : BuildLogicGroovyHost.PINNED_JARS) {
            jars.add(J.obj(
                    "role",
                    BuildLogic.ROLE_GROOVY,
                    "path",
                    dir.resolve(jar.fileName()).toString()));
        }
        PackWorkerMain.Exec x = exec(
                wire,
                J.obj(
                        "inputs",
                        jars,
                        "outputs",
                        J.list(J.obj("name", "out", "path", dir.resolve("out").toString()))));
        x.cancel = () -> true;

        PackWorkerMain.Outcome o = BuildLogic.run(
                x, J.obj("kind", kind, "script", dir.resolve("s." + kind).toString(), "moduleDir", dir.toString()));

        assertThat(o.status()).isEqualTo("cancelled");
        assertThat(wire.toString(StandardCharsets.UTF_8)).doesNotContain("diagnostic");
    }

    /**
     * A script gets the caller's allow-listed variables and what [env] declares: nothing else of the
     * caller's, and nothing at all of this process's.
     */
    @Test
    void a_script_gets_what_its_module_declares_from_the_callers_shell() throws Exception {
        Map<String, String> caller = Map.of("PATH", "/callers/bin", "RELEASE", "7", "SECRET", "s", "SHLVL", "3");
        ScriptEnv env = plan("""
                [env]
                optional = ["RELEASE", "UNSET"]
                vars = [{ MODE = "fast" }]
                """, caller);

        Map<String, Object> action = new LinkedHashMap<>();
        Map<String, Object> spec = new LinkedHashMap<>();
        List<Object> ins = new ArrayList<>();
        env.apply(action, ins, spec);
        assertThat(ins)
                .as("each declared name keys the script")
                .containsExactly(J.obj("role", "env", "env", "RELEASE"), J.obj("role", "env", "env", "UNSET"));
        assertThat(env.token()).contains("MODE=fast").doesNotContain("RELEASE=");
        assertThat(env.taken()).isEmpty();
        assertThat(action).containsEntry("jobEnv", true);

        PackWorkerMain.Exec x = exec(
                new ByteArrayOutputStream(),
                J.obj("jobEnv", new LinkedHashMap<>(caller), "env", new LinkedHashMap<>(Map.of("RELEASE", "7"))));
        assertThat(ScriptEnv.of(x, spec))
                .containsEntry("PATH", "/callers/bin")
                .containsEntry("RELEASE", "7")
                .containsEntry("MODE", "fast")
                .containsKey("JAVA_HOME")
                .doesNotContainKeys("SECRET", "SHLVL", "UNSET");
    }

    /** Under inherit it gets the whole shell, and every name of it keys the script but a terminal's. */
    @Test
    void under_inherit_the_whole_shell_reaches_and_keys_a_script() throws Exception {
        Map<String, String> caller = Map.of("PATH", "/callers/bin", "ANY", "1", "SHLVL", "3");
        ScriptEnv env = plan("[env]\ninherit = true\n", caller);
        Map<String, Object> spec = new LinkedHashMap<>();
        List<Object> ins = new ArrayList<>();
        env.apply(new LinkedHashMap<>(), ins, spec);
        assertThat(ins).containsExactly(J.obj("role", "env", "env", "ANY"));

        PackWorkerMain.Exec x = exec(
                new ByteArrayOutputStream(),
                J.obj("jobEnv", new LinkedHashMap<>(caller), "env", new LinkedHashMap<>(Map.of("ANY", "1"))));
        assertThat(ScriptEnv.of(x, spec)).containsEntry("ANY", "1").containsEntry("SHLVL", "3");
    }

    private ScriptEnv plan(String table, Map<String, String> caller) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, "name = \"m\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n" + table);
        JkBuild b = JkBuildParser.parseLocal(toml);
        return RequestShell.where(caller, () -> ScriptEnv.of(b, dir));
    }

    private static PackWorkerMain.Exec exec(ByteArrayOutputStream wire, Map<String, Object> params) {
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                wire,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        return new PackWorkerMain.Exec(rpc, "e1", params);
    }
}
