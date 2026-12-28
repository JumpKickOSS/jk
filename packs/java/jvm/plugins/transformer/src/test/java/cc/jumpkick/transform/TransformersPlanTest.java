// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.transform;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.ProtocolWriter;
import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What the transformer plugin declares on the describe protocol, and the entries it refuses. */
class TransformersPlanTest {

    @Test
    void one_step_per_entry_in_the_order_written(@TempDir Path dir) throws Exception {
        List<String> tasks = describe(
                dir,
                List.of(
                        entry("weave", "tool", "string", "\"org.acme:weaver:1.0\""),
                        entry("proxies", "main", "string", "\"com.acme.Proxies\""),
                        entry("proxies", "inputs", "list", "[\"src/tz/**\",\"rules.txt\"]"),
                        entry("agent", "main", "string", "\"com.acme.Agent\""),
                        entry("agent", "classes", "string", "\"test\"")));

        assertThat(tasks).hasSize(3);
        assertThat(tasks.get(0))
                .contains(
                        "\"name\":\"transform-weave\"",
                        "\"inputs\":[\"classes\",\"config\"]",
                        "\"outputs\":[\"classes\"]",
                        "\"transformsClasses\":\"classes\"",
                        "\"changesApi\":true",
                        "\"stage\":\"compile\"");
        assertThat(tasks.get(1))
                .contains(
                        "\"name\":\"transform-proxies\"",
                        "\"inputs\":[\"classes\",\"project:src/tz\",\"project:rules.txt\",\"runtime-classpath\",\"config\"]");
        assertThat(tasks.get(2))
                .contains(
                        "\"name\":\"transform-agent\"",
                        "\"inputs\":[\"classes\",\"test-classes\",\"test-runtime-entries\",\"config\"]",
                        "\"transformsClasses\":\"test-classes\"",
                        "\"changesApi\":false");
    }

    @Test
    void an_entry_that_cannot_run_is_refused_by_name() {
        refused(Map.of(), "names nothing to run");
        refused(Map.of("main", "a.B", "classes", "tests"), "classes must be main or test, not \"tests\"");
        refused(Map.of("main", "a.B", "classpath", "test"), "compile or runtime for the main classes");
        refused(Map.of("main", "a.B", "classes", "test", "classpath", "runtime"), "test for the test classes");
        refused(Map.of("main", "a.B", "inputs", List.of("../x/**")), "is not under the module");
        refused(Map.of("main", "a.B", "inputs", List.of("target/classes/**")), "names what a build writes");
    }

    private static void refused(Map<String, Object> values, String why) {
        assertThatThrownBy(() -> TransformEntry.fromConfig("weave", values))
                .hasMessageStartingWith("[java.transform.weave] ")
                .hasMessageContaining(why);
    }

    private static String entry(String name, String field, String kind, String json) {
        String valueKey = kind.equals("list") ? "values" : "value";
        return "{\"t\":\"config\",\"key\":\"*\",\"entry\":\"" + name + "\",\"field\":\"" + field + "\",\"kind\":\""
                + kind + "\",\"" + valueKey + "\":" + json + "}";
    }

    private static List<String> describe(Path dir, List<String> config) throws Exception {
        List<String> lines = new ArrayList<>();
        lines.add("{\"t\":\"op\",\"op\":\"describe\",\"plugin\":\"jk-transformer\"}");
        lines.addAll(config);
        lines.add("{\"t\":\"project\",\"group\":\"com.example\",\"name\":\"svc\",\"version\":\"1\","
                + "\"javaRelease\":25,\"nativeDeclared\":false,\"kotlin\":false}");
        Path spec = Files.write(dir.resolve("describe.spec"), lines);
        var buffer = new ByteArrayOutputStream();
        Transformers plugin = new Transformers();
        var writer = new ProtocolWriter(
                new PrintStream(buffer, true, StandardCharsets.UTF_8),
                plugin.manifest().protocolPrefix());
        assertThat(plugin.run(List.of(spec.toString()), writer)).isZero();
        return buffer.toString(StandardCharsets.UTF_8)
                .lines()
                .filter(l -> l.contains("\"t\":\"task\""))
                .toList();
    }
}
