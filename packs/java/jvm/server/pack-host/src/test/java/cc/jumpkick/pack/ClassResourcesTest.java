// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@code [java.resources] from-classes}: a compiled file copied below the classes under another name, after the compile. */
class ClassResourcesTest {

    @Test
    void aCompiledClassLandsAsTheResourceNamed(@TempDir Path classes) throws Exception {
        Path cls = Files.createDirectories(classes.resolve("org/acme/inject")).resolve("Dispatcher.class");
        Files.write(cls, new byte[] {(byte) 0xCA, (byte) 0xFE});
        Map<String, Object> spec = J.obj(
                "classResources",
                J.list(J.obj("from", "org/acme/inject/Dispatcher.class", "to", "org/acme/inject-Dispatcher.raw")));
        PackWorkerMain.copyClassResources(spec, classes);
        assertThat(classes.resolve("org/acme/inject-Dispatcher.raw"))
                .hasBinaryContent(new byte[] {(byte) 0xCA, (byte) 0xFE});
        assertThat(cls).as("the class stays").exists();
    }

    @Test
    void aClassTheCompileDidNotWriteFailsNamingIt(@TempDir Path classes) {
        Map<String, Object> spec =
                J.obj("classResources", J.list(J.obj("from", "org/acme/Missing.class", "to", "m.raw")));
        assertThatThrownBy(() -> PackWorkerMain.copyClassResources(spec, classes))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("org/acme/Missing.class was not compiled");
        Map<String, Object> out = J.obj("classResources", J.list(J.obj("from", "../x.class", "to", "m.raw")));
        assertThatThrownBy(() -> PackWorkerMain.copyClassResources(out, classes))
                .hasMessageContaining("leaves the classes");
    }
}
