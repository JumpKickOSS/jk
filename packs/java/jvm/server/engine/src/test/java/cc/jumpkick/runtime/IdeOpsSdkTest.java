// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.base.IdeOps;
import cc.jumpkick.runtime.base.ProvidedJars;
import cc.jumpkick.testing.FakeJdk;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A module's SDK in the ide-model is the JDK the build compiles it with: {@code java = 17} under a
 * JDK 25 is the JDK 25 SDK at language level 17, and only a {@code jdk =} pin names another
 * install. Every SDK a module names is listed in {@code sdkEntries}.
 */
class IdeOpsSdkTest {

    @Test
    void java_release_is_a_language_level_and_jdk_pins_the_sdk(@TempDir Path tmp) throws Exception {
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        FakeJdk.create(jdks.resolve("temurin-25.0.1"), "25.0.1");
        FakeJdk.create(jdks.resolve("corretto-24.0.2"), "24.0.2", "Amazon.com Inc.");
        FakeJdk.create(jdks.resolve("temurin-21.0.5"), "21.0.5");

        Path ws = tmp.resolve("ws");
        Files.createDirectories(ws.resolve("legacy"));
        Files.createDirectories(ws.resolve("pinned"));
        Files.createDirectories(ws.resolve("older"));
        Files.writeString(ws.resolve("jk.toml"), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["legacy", "pinned", "older"]
                """);
        Files.writeString(ws.resolve("legacy/jk.toml"), """
                name = "legacy"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 17
                """);
        Files.writeString(ws.resolve("pinned/jk.toml"), """
                name = "pinned"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { vendor = "corretto", version = "24" }
                """);

        Files.writeString(ws.resolve("older/jk.toml"), """
                name = "older"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "21" }
                """);

        IdeWireModel model = IdeOps.ideModel(ws, tmp.resolve("cache"), jdks, null, ProvidedJars.NONE);
        assertThat(model.error()).isNull();

        int legacy = model.names().indexOf("legacy");
        // No JDK 17 installed: the nearest newer major builds level 17.
        assertThat(model.sdkNames().get(legacy)).isEqualTo("jk-temurin-21");
        assertThat(model.sdkLevels().get(legacy)).isEqualTo("17");
        assertThat(model.sdkVersions().get(legacy)).isEqualTo("21.0.5");

        int pinned = model.names().indexOf("pinned");
        assertThat(model.sdkNames().get(pinned)).isEqualTo("jk-corretto-24");
        assertThat(model.sdkLevels().get(pinned)).isEqualTo("24");

        int older = model.names().indexOf("older");
        assertThat(model.sdkNames().get(older)).isEqualTo("jk-temurin-21");
        assertThat(model.sdkLevels().get(older)).isEqualTo("21");

        assertThat(model.defSdkName()).isEqualTo("jk-temurin-25");
        assertThat(model.sdkEntries())
                .extracting(e -> e.substring(0, e.indexOf('|')))
                .containsExactlyInAnyOrder("jk-temurin-25", "jk-corretto-24", "jk-temurin-21");
        for (String home : model.sdkHomes()) assertThat(Path.of(home)).isDirectory();
    }

    @Test
    void a_member_jdk_pin_outranks_the_workspace_lock_suggestion(@TempDir Path tmp) throws Exception {
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        FakeJdk.create(jdks.resolve("temurin-25.0.1"), "25.0.1");
        FakeJdk.create(jdks.resolve("temurin-21.0.5"), "21.0.5");

        Path ws = tmp.resolve("ws");
        Files.createDirectories(ws.resolve("b"));
        Files.writeString(ws.resolve("jk.toml"), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [workspace]
                members = ["b"]
                """);
        Files.writeString(ws.resolve("b/jk.toml"), """
                name = "b"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "21" }
                """);
        Files.writeString(ws.resolve("jk-lock.toml"), """
                version = 1
                generated-by = "jk 0.15.1"
                resolution-algorithm = "pubgrub-v1"
                jk-min = "0.12.0"

                [jdk]
                suggested-vendor = "temurin"
                suggested-version = "25.0.1"
                """);

        IdeWireModel model = IdeOps.ideModel(ws, tmp.resolve("cache"), jdks, null, ProvidedJars.NONE);
        assertThat(model.error()).isNull();
        int b = model.names().indexOf("b");
        assertThat(model.sdkNames().get(b)).isEqualTo("jk-temurin-21");
        assertThat(model.defSdkName()).isEqualTo("jk-temurin-25");
    }
}
