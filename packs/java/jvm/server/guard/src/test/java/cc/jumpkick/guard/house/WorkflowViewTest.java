// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.house;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import org.junit.jupiter.api.Test;

/**
 * The house guards read a workflow through one comment view, chosen by the file's kind in
 * {@code HouseRules.owner}. The guard source set is compiled by jk alone, so this reads the suite
 * as text. (The workflow rules themselves stayed with the Java-only jk.)
 */
class WorkflowViewTest {

    /** The view's owner; the suite is the directory around it. */
    private static final String OWNER = "server/guard/src/guard/java/cc/jumpkick/guard/house/HouseRules.java";

    private static Map<String, String> houseSources() throws IOException {
        Map<String, String> out = new TreeMap<>();
        Path dir = Objects.requireNonNull(
                RepoRoot.file(WorkflowViewTest.class, OWNER).getParent(), "suite dir");
        PathUtil.forEachRegularFile(dir, (f, attrs) -> {
            if (f.getFileName().toString().endsWith(".java"))
                out.put(f.getFileName().toString(), Files.readString(f, StandardCharsets.UTF_8));
        });
        return out;
    }

    @Test
    void the_yaml_comment_view_has_one_owner() throws IOException {
        Map<String, String> sources = houseSources();
        assertThat(sources.get("HouseRules.java"))
                .contains("static String yamlComments(")
                .contains("isYaml(path) ? yamlComments(");
        for (var e : sources.entrySet())
            if (!e.getKey().equals("HouseRules.java"))
                assertThat(e.getValue())
                        .as(e.getKey() + " reads workflows through HouseRules.owner, not a view of its own")
                        .doesNotContain("yamlComments(")
                        .doesNotContain("indexOf(\" #\")");
    }
}
