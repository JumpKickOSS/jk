// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** A verb's own actions are marked in its plan, and what leads up to them is not. */
class DeliveredTest {

    private static List<Object> plan(String... names) {
        List<Object> out = J.list();
        for (String n : names) out.add(J.obj("id", "app:java:" + n));
        return out;
    }

    private static List<String> marked(List<Object> actions) {
        return J.maps(J.obj("actions", actions), "actions").stream()
                .filter(a -> J.bool(a, "delivers"))
                .map(a -> J.str(a, "id", ""))
                .toList();
    }

    @ParameterizedTest
    @CsvSource({
        "image, image",
        "native, native",
        "assemble, assemble",
        "assemble, minified",
        "docs, javadoc",
        "install, install",
        "publish, publish"
    })
    void aVerbsOwnActionIsMarked(String verb, String action) {
        List<Object> actions = plan("compile", "jar", "sources", "pom", action);
        Delivered.mark(verb, actions);
        assertThat(marked(actions)).containsExactly("app:java:" + action);
    }

    @Test
    void whatLeadsUpToItIsNot() {
        List<Object> actions = plan("compile", "jar", "sources", "pom", "javadoc", "jlink");
        Delivered.mark("image", actions);
        Delivered.mark("build", actions);
        assertThat(marked(actions)).isEmpty();
        assertThat(actions).allSatisfy(a -> assertThat((Map<?, ?>) a).hasSize(1));
    }
}
