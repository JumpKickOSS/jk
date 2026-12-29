// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A member's folder below another's is left out of the outer one's globs, but for one that names it. */
class NestedMembersTest {

    @TempDir
    Path dir;

    @Test
    void a_member_below_a_compiled_or_served_folder_is_left_out() throws Exception {
        Path shop = Files.createDirectories(dir.resolve("shop"));
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"ws\"\n[workspace]\nmembers = [\"shop\", \"shop/src/core\", \"shop/lib/a\", \"shopping\"]\n");

        List<Object> inputs = J.list(
                J.obj("role", "source", "glob", "src/**/*.java", "exclude", J.list("src/x/**")),
                J.obj("role", "source", "glob", "src/core/src/shared/**/*.java"),
                J.obj("role", "source", "glob", "src/core/**/*.java"),
                J.obj("role", "resource", "glob", "resources/**"),
                J.obj("role", "source", "glob", "**"),
                J.obj("role", "source", "glob", "src/A.java"),
                J.obj("role", "source", "glob", "src/**", "base", "workspace"),
                J.obj("role", "reads", "glob", "src/**"));
        NestedMembers.leaveOut(shop, J.list(J.obj("inputs", inputs)));

        assertThat(excluded(inputs))
                .containsExactly(
                        List.of("src/x/**", "src/core/**"),
                        List.of(),
                        List.of(),
                        List.of(),
                        List.of("lib/a/**", "src/core/**"),
                        List.of(),
                        List.of(),
                        List.of());
    }

    @Test
    void the_layouts_own_test_folders_are_not_the_outer_members_where_they_are_a_member() throws Exception {
        Path shop = Files.createDirectories(dir.resolve("shop"));
        Files.writeString(dir.resolve("jk.toml"), "name = \"ws\"\n[workspace]\nmembers = [\"shop\", \"shop/test\"]\n");
        Files.writeString(shop.resolve("jk.toml"), "name = \"shop\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n");
        Files.createDirectories(shop.resolve("test/src"));
        Files.createDirectories(shop.resolve("test/resources"));
        Members.Member m = new Members(() -> "s").require("shop", shop);

        assertThat(m.simpleLayout()).isTrue();
        assertThat(Langs.roots(m, Part.TESTS)).isEmpty();
        assertThat(Planner.Layout.of(m).testJava()).isEmpty();
        List<Object> resources = new ArrayList<>();
        Resources.test(m, Planner.Layout.of(m)).addInputs(resources);
        assertThat(resources).isEmpty();
    }

    @SuppressWarnings("unchecked")
    private static List<List<String>> excluded(List<Object> inputs) {
        return inputs.stream()
                .map(in -> J.strs((Map<String, Object>) in, "exclude"))
                .toList();
    }
}
