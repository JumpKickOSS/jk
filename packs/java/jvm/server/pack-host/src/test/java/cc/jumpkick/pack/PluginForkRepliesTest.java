// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.Plugin;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a forked plugin answers is what its host reads, whatever is printed beside it. */
class PluginForkRepliesTest {

    @TempDir
    Path dir;

    @Test
    void every_reply_arrives_whatever_the_plugins_tool_prints() throws Exception {
        PluginFork.Result r = PluginFork.fork(
                "noisy-fixture",
                classpath(),
                false,
                NoisyFixturePlugin.PREFIX,
                Files.writeString(dir.resolve("spec.jsonl"), ""),
                System.getProperty("java.home"),
                null,
                null,
                () -> false,
                null,
                Map.of());
        assertThat(r.exit()).as(r.error()).isZero();
        assertThat(r.replies()).hasSize(NoisyFixturePlugin.REPLIES);
        for (int i = 0; i < r.replies().size(); i++) {
            String reply = r.replies().get(i);
            assertThat(reply).startsWith("{\"t\":\"n\",\"n\":" + i + ",").endsWith("}");
            assertThat(Jsonl.str(reply, "long")).isEqualTo(NoisyFixturePlugin.LONG);
        }
        assertThat(String.join("", r.tail()))
                .as("what was printed is the output")
                .contains("no newline");
    }

    /** The fixture in a jar that names it, and what the plugin host runs on. */
    private List<Path> classpath() throws IOException {
        Path fixture = dir.resolve("noisy-fixture.jar");
        String cls = NoisyFixturePlugin.class.getName().replace('.', '/') + ".class";
        try (JarOutputStream j = new JarOutputStream(Files.newOutputStream(fixture));
                InputStream in = NoisyFixturePlugin.class.getClassLoader().getResourceAsStream(cls)) {
            assertThat(in).isNotNull();
            j.putNextEntry(new JarEntry(cls));
            in.transferTo(j);
            j.putNextEntry(new JarEntry("META-INF/services/" + Plugin.class.getName()));
            j.write((NoisyFixturePlugin.class.getName() + "\n").getBytes(StandardCharsets.UTF_8));
        }
        Set<Path> cp = new LinkedHashSet<>(List.of(fixture));
        for (Class<?> c : List.of(Plugin.class, ChildEnv.class, JsonFields.class, Nullable.class)) {
            cp.add(ToolJars.codeSource(c));
        }
        return new ArrayList<>(cp);
    }
}
