// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.giter8;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.templates.OfficialTemplatesFreshen;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.stream.Stream;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ShippedTemplatesTest {

    /** The templates jk ships: these names, framework none, in every language the checkout has them. */
    static final List<String> SHIPPED = List.of("app", "library");

    @AfterEach
    void dropMemo() {
        Giter8TemplateIndex.invalidate();
    }

    @Test
    void every_shipped_template_is_a_picker_row_jk_ships() {
        assertThat(ShippedTemplates.list())
                .extracting(TemplateSpec::id)
                .contains("java/app", "java/library", "kotlin/app", "groovy/app");
        assertThat(ShippedTemplates.list())
                .allSatisfy(s -> assertThat(s.source()).isEqualTo(TemplateSpec.SOURCE_SHIPPED));
    }

    @Test
    void with_no_catalogue_app_resolves_to_the_shipped_one(@TempDir Path empty) {
        var hit = Giter8TemplateIndex.resolve("app", null, List.of(empty));

        assertThat(hit).hasValueSatisfying(s -> {
            assertThat(s.id()).isEqualTo("java/app");
            assertThat(s.source()).isEqualTo(TemplateSpec.SOURCE_SHIPPED);
        });
        assertThat(Giter8TemplateIndex.resolve("library", "kotlin", List.of(empty)))
                .hasValueSatisfying(s -> assertThat(s.id()).isEqualTo("kotlin/library"));
    }

    @Test
    void a_catalogue_copy_wins_over_the_shipped_one(@TempDir Path catalogue) throws IOException {
        Path app = Files.createDirectories(catalogue.resolve("java/app.g8"));
        Files.writeString(app.resolve(".jk-template.toml"), """
                language = "java"
                name = "app"
                description = "The catalogue's app"
                """);
        Files.writeString(app.resolve("default.properties"), "name=app\n");

        var hit = Giter8TemplateIndex.resolve("app", null, List.of(catalogue));

        assertThat(hit).hasValueSatisfying(s -> {
            assertThat(s.description()).isEqualTo("The catalogue's app");
            assertThat(s.source()).isNotEqualTo(TemplateSpec.SOURCE_SHIPPED);
        });
        // A template the clone lacks (an older catalogue) is still served from jk's copy.
        assertThat(Giter8TemplateIndex.resolve("library", null, List.of(catalogue)))
                .hasValueSatisfying(s -> assertThat(s.source()).isEqualTo(TemplateSpec.SOURCE_SHIPPED));
    }

    @Test
    void an_earlier_releases_clone_of_the_retired_catalogue_does_not_shadow_the_shipped_one(@TempDir Path store)
            throws IOException {
        Path app = Files.createDirectories(store.resolve(OfficialTemplatesFreshen.retiredCloneKey() + "/java/app.g8"));
        Files.writeString(app.resolve(".jk-template.toml"), """
                language = "java"
                name = "app"
                description = "A stale clone's app"
                """);
        Files.writeString(app.resolve("default.properties"), "name=app\n");

        assertThat(Giter8TemplateIndex.resolve("app", null, List.of(store)))
                .hasValueSatisfying(s -> assertThat(s.source()).isEqualTo(TemplateSpec.SOURCE_SHIPPED));
    }

    @Test
    void the_catalogue_jk_java_published_ships_whole() {
        // The templates the Java-only jk's catalogue (JumpKickOSS/jk-templates) held, now carried here.
        assertThat(ShippedTemplates.list())
                .extracting(TemplateSpec::id)
                .contains(
                        "java/cli",
                        "java/cli-native",
                        "java/plugin",
                        "java/spring-boot/mcp",
                        "java/spring-boot/webapp",
                        "kotlin/cli",
                        "kotlin/ktor-3",
                        "kotlin/spring-boot/webapp",
                        "scala/app",
                        "groovy/app");
    }

    @Test
    void materialize_extracts_the_whole_tree() throws IOException {
        TemplateSpec app = ShippedTemplates.list().stream()
                .filter(s -> s.id().equals("java/app"))
                .findFirst()
                .orElseThrow();
        Path dir = ShippedTemplates.materialize(app);
        try {
            Path src = Objects.requireNonNull(ShippedTemplates.root()).resolve("java/app.g8");
            assertThat(files(dir, dir).keySet())
                    .containsExactlyElementsOf(files(src, src).keySet());
            assertThat(dir.resolve(JkTemplateToml.FILE_NAME)).isRegularFile();
        } finally {
            PathUtil.deleteRecursivelyOrThrow(dir);
        }
    }

    /** Every regular file under {@code tree}, keyed by its {@code /}-separated path from {@code base}. */
    private static Map<String, byte[]> files(Path base, Path tree) throws IOException {
        Map<String, byte[]> out = new TreeMap<>();
        try (Stream<Path> walk = Files.walk(tree)) {
            for (Path f : walk.filter(Files::isRegularFile).toList()) {
                String rel = base.relativize(f).toString().replace('\\', '/');
                out.put(rel, Files.readAllBytes(f));
            }
        }
        return out;
    }
}
