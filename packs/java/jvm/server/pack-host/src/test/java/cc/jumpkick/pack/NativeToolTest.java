// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.host.Os;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.ToolchainSpec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The native-image launcher is found in the caller's environment, whichever process plans the image. */
class NativeToolTest {

    @TempDir
    Path dir;

    private final Set<String> reads = new TreeSet<>();

    @Test
    void theCallersGraalvmHomeSuppliesTheLauncher() throws Exception {
        Path graal = graal("graal", "one");
        NativeTool.Found found = find(jdk(), Map.of("GRAALVM_HOME", graal.toString(), "PATH", ""));
        assertThat(found.launcher()).isEqualTo(launcher(graal));
    }

    @Test
    void windowsCallsPathPath() {
        Map<String, String> env = PackHostMain.jobEnv(Map.of("env", Map.of("Path", "tools")));
        assertThat(env).isNotNull();
        assertThat(env.get("PATH")).isEqualTo(Os.isWindows() ? "tools" : null);
    }

    @Test
    void theCallersPathSuppliesTheLauncher() throws Exception {
        Path graal = graal("graal", "one");
        NativeTool.Found found = find(jdk(), Map.of("PATH", graal.resolve("bin").toString()));
        assertThat(found.launcher()).isEqualTo(launcher(graal));
    }

    @Test
    void theMembersOwnGraalComesFirst() throws Exception {
        Path own = graal("own", "one");
        Path other = graal("other", "two");
        assertThat(find(own, Map.of("GRAALVM_HOME", other.toString())).launcher())
                .isEqualTo(launcher(own));
    }

    @Test
    void withNoneTheErrorNamesTheHomesAndCommandsThatInstallOne() throws Exception {
        Path jdk = jdk();
        Path wrong = Files.createDirectories(dir.resolve("wrong"));
        assertThatThrownBy(() -> find(jdk, Map.of("GRAALVM_HOME", wrong.toString(), "PATH", "")))
                .isInstanceOf(IOException.class)
                .hasMessageContaining(jdk.toString())
                .hasMessageContaining(wrong.toString())
                .hasMessageContaining("jk toolchain install jdk \"=graalvm-ce-25\"");
        assertThat(reads)
                .as("a GraalVM put where the search looked must plan the image again")
                .anyMatch(r -> r.startsWith(wrong.toString()));
    }

    @Test
    void anotherGraalvmIsAnotherImage() throws Exception {
        Path graal = graal("graal", "one");
        Map<String, String> env = Map.of("GRAALVM_HOME", graal.toString());
        String before = find(jdk(), env).identity();
        assertThat(reads).contains(graal.resolve("release").toRealPath().toString());
        Files.writeString(graal.resolve("release"), "two");
        assertThat(find(jdk(), env).identity()).isNotEqualTo(before);
    }

    /** A version manager's shim runs what its own settings name that day: it is no answer to key an image on. */
    @Test
    void aLauncherInNoGraalvmIsRefusedNamingTheRemedy() throws Exception {
        for (String shims : List.of("shims", "bin")) {
            Path shim = Files.createDirectories(dir.resolve("manager").resolve(shims))
                    .resolve(GraalLauncher.filenames().getFirst());
            Files.writeString(shim, "#!/bin/sh\n");
            Path jdk = jdk();
            assertThatThrownBy(() -> find(jdk, Map.of("PATH", shim.getParent().toString())))
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining(shim.toString())
                    .hasMessageContaining("set GRAALVM_HOME");
        }
    }

    @Test
    void aGraalvmHomeWithoutALauncherIsSaidWhenPathServes() throws Exception {
        Path graal = graal("graal", "one");
        Path wrong = Files.createDirectories(dir.resolve("wrong"));
        String path = graal.resolve("bin").toString();
        assertThat(find(jdk(), Map.of("GRAALVM_HOME", wrong.toString(), "PATH", path))
                        .passedOver())
                .containsExactly("GRAALVM_HOME=" + wrong + " has no native-image (looked in bin, lib/svm/bin)");
        assertThat(find(jdk(), Map.of("PATH", path)).passedOver()).isEmpty();
        assertThat(find(graal, Map.of("GRAALVM_HOME", wrong.toString())).passedOver())
                .as("the JDK the member builds with comes first, so the variable is not asked")
                .isEmpty();
    }

    /** jkd's binding comes last, and what the caller named that does not serve is said beside it. */
    @Test
    void theBoundGraalvmServesWhenTheCallersDoNot() throws Exception {
        Path old = graal("old", release("GraalVM Community", "21.0.2"));
        Path bound = graal("bound", release("GraalVM Community", "25.0.2"));
        NativeTool.Found found = NativeTool.find(
                jdk(),
                Map.of("GRAALVM_HOME", old.toString()),
                bound,
                new NativeTool.Ask(ToolchainSpec.NONE, 25),
                reads);
        assertThat(found.launcher()).isEqualTo(launcher(bound));
        assertThat(found.name()).isEqualTo("graalvm-ce-25.0.2");
        assertThat(found.passedOver())
                .containsExactly("GRAALVM_HOME=" + old + " is Java 21, and the code is compiled for Java 25");
        Path env = graal("env", release("GraalVM Community", "25.0.1"));
        assertThat(NativeTool.find(
                                jdk(),
                                Map.of("GRAALVM_HOME", env.toString()),
                                bound,
                                new NativeTool.Ask(ToolchainSpec.NONE, 25),
                                reads)
                        .launcher())
                .as("the caller's own comes before jkd's")
                .isEqualTo(launcher(env));
    }

    /** A suggestion takes what the machine has; a required table takes nothing but what it names. */
    @Test
    void onlyARequiredTableRefusesAnotherGraalvm() throws Exception {
        Path oracle = graal("oracle", release("Oracle Corporation", "25.0.3"));
        Map<String, String> env = Map.of("GRAALVM_HOME", oracle.toString());
        assertThat(find(env, JdkTable.spec("mandrel", "25", false)).name()).isEqualTo("graalvm-25.0.3");
        assertThat(find(env, JdkTable.spec("graal", ">=25.0.2", true)).name()).isEqualTo("graalvm-25.0.3");
        for (ToolchainSpec other : List.of(
                JdkTable.spec("mandrel", "25", true),
                JdkTable.spec("graalvm", "25.0.2", true),
                JdkTable.spec(null, ">=25.0.4", true)))
            assertThatThrownBy(() -> find(env, other))
                    .as(other.toString())
                    .isInstanceOf(NativeTool.None.class)
                    .hasMessageContaining("is graalvm-25.0.3, and [java.native] graal requires ");
    }

    @Test
    void whatJkdIsAskedForFollowsTheTable() {
        assertThat(request(ToolchainSpec.NONE)).isEqualTo("graalvm-ce >=17");
        assertThat(request(JdkTable.spec("graalvm", null, false))).isEqualTo("graalvm >=17");
        assertThat(request(JdkTable.spec(null, "25", false))).isEqualTo("graalvm-ce-25");
        assertThat(request(JdkTable.spec(null, "25", true))).isEqualTo("=25");
        assertThat(request(JdkTable.spec("graalce", "25.0.2", true))).isEqualTo("=graalvm-ce-25.0.2");
        assertThat(request(JdkTable.spec("mandrel", ">=25.0.2", true))).isEqualTo("=mandrel >=25.0.2 <26");
    }

    private static String request(ToolchainSpec graal) {
        return new NativeTool.Ask(graal, 17).request();
    }

    private NativeTool.Found find(Path jdk, Map<String, String> env) throws IOException {
        return NativeTool.find(jdk, env, null, new NativeTool.Ask(ToolchainSpec.NONE, 25), reads);
    }

    private NativeTool.Found find(Map<String, String> env, ToolchainSpec graal) throws IOException {
        return NativeTool.find(jdk(), env, null, new NativeTool.Ask(graal, 25), reads);
    }

    private static String release(String implementor, String version) {
        return "IMPLEMENTOR=\"" + implementor + "\"\nJAVA_VERSION=\"" + version + "\"\nJAVA_RUNTIME_VERSION=\""
                + version + "+10\"\n";
    }

    private Path jdk() throws IOException {
        return Files.createDirectories(dir.resolve("temurin"));
    }

    private Path graal(String name, String release) throws IOException {
        Path home = dir.resolve(name);
        Files.createDirectories(home.resolve("bin"));
        Files.writeString(home.resolve("release"), release);
        Path launcher = Files.writeString(launcher(home), "#!/bin/sh\n");
        launcher.toFile().setExecutable(true);
        return home;
    }

    private static Path launcher(Path home) {
        return home.resolve("bin").resolve(GraalLauncher.filenames().getFirst());
    }
}
