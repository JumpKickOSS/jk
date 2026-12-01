// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.jar.Attributes;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A plugin's JVM modules ({@code [contribute.jvm-modules]}, JavaFX's): only a jar that declares a
 * module under the prefix joins the module path (OpenJFX's platform jars do; its empty
 * unclassified jars are automatic modules and do not), the named modules are added once, and
 * {@code jk run}'s arguments name the launch layout's {@code modules/} output.
 */
class JvmModulesTest {

    @TempDir
    Path tmp;

    private static final List<JvmModules.Use> FX =
            List.of(new JvmModules.Use("javafx.", List.of("javafx.controls", "javafx.fxml")));

    @Test
    void onlyAnExplicitModuleUnderThePrefixJoinsTheModulePath() throws IOException {
        Path base = modularJar("javafx-base-27-linux.jar", "javafx.base");
        Path other = modularJar("other.jar", "com.example.other");
        Path empty = automaticJar("javafx-base-27.jar", "javafx.baseEmpty");
        Path plain = automaticJar("plain.jar", null);
        assertThat(JvmModules.modulePath(FX, List.of(plain, empty, base, other)))
                .containsExactly(base);
        assertThat(JvmModules.explicitModule(empty)).isNull();
    }

    @Test
    void aTestJvmGetsTheModulePathAndTheAddedModules() throws IOException {
        Path base = modularJar("javafx-base-27-linux.jar", "javafx.base");
        Path controls = modularJar("javafx-controls-27-linux.jar", "javafx.controls");
        Map<String, Object> spec = J.obj(JvmModules.SPEC, JvmModules.spec(FX));
        assertThat(JvmModules.testArgs(spec, List.of(controls.toString(), base.toString())))
                .containsExactly(
                        "--module-path",
                        controls + File.pathSeparator + base,
                        "--add-modules",
                        "javafx.controls,javafx.fxml");
        // No contribution, or no jar that answers it: nothing, as jk's launcher adds nothing.
        assertThat(JvmModules.testArgs(J.obj(), List.of(base.toString()))).isEmpty();
        assertThat(JvmModules.testArgs(
                        spec, List.of(automaticJar("plain.jar", null).toString())))
                .isEmpty();
    }

    @Test
    void jkRunNamesTheLaunchLayoutsModulesOutput() {
        assertThat(JvmModules.runArgs(FX))
                .containsExactly("--module-path", "${output:modules}", "--add-modules", "javafx.controls,javafx.fxml");
        assertThat(JvmModules.runArgs(List.of())).isEmpty();
    }

    @Test
    void theSpecRoundTripsAndModulesAreAddedOnce() {
        List<JvmModules.Use> two = List.of(FX.getFirst(), new JvmModules.Use("javafx.", List.of("javafx.fxml")));
        assertThat(JvmModules.read(J.obj(JvmModules.SPEC, JvmModules.spec(two))))
                .isEqualTo(two);
        assertThat(JvmModules.added(two)).containsExactly("javafx.controls", "javafx.fxml");
        assertThat(JvmModules.spec(List.of())).isNull();
    }

    private Path modularJar(String file, String module) throws IOException {
        Path src = Files.createDirectories(tmp.resolve("src-" + file));
        Files.writeString(src.resolve("module-info.java"), "module " + module + " {}\n");
        Path out = Files.createDirectories(tmp.resolve("out-" + file));
        int exit = ToolProvider.getSystemJavaCompiler()
                .run(
                        null,
                        null,
                        null,
                        "-d",
                        out.toString(),
                        src.resolve("module-info.java").toString());
        assertThat(exit).isZero();
        Path jar = tmp.resolve(file);
        try (OutputStream o = Files.newOutputStream(jar);
                JarOutputStream j = new JarOutputStream(o)) {
            j.putNextEntry(new JarEntry("module-info.class"));
            Files.copy(out.resolve("module-info.class"), j);
            j.closeEntry();
        }
        return jar;
    }

    private Path automaticJar(String file, @Nullable String automaticName) throws IOException {
        Manifest mf = new Manifest();
        mf.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        if (automaticName != null) mf.getMainAttributes().putValue("Automatic-Module-Name", automaticName);
        Path jar = tmp.resolve(file);
        try (OutputStream o = Files.newOutputStream(jar);
                JarOutputStream j = new JarOutputStream(o, mf)) {
            j.putNextEntry(new JarEntry("META-INF/x.txt"));
            j.closeEntry();
        }
        return jar;
    }
}
