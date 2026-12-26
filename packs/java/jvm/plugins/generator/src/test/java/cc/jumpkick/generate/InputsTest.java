// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.generate;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Glob bases are what the engine fingerprints; expansion is what the tool reads. */
class InputsTest {

    @Test
    void the_base_is_the_path_before_the_first_glob_segment() {
        assertThat(Inputs.globBase("api/openapi.yaml")).isEqualTo("api/openapi.yaml");
        assertThat(Inputs.globBase("src/main/avro/**/*.avsc")).isEqualTo("src/main/avro");
        assertThat(Inputs.globBase("api/*.yaml")).isEqualTo("api");
        assertThat(Inputs.globBase("*.g4")).isEqualTo(".");
    }

    @Test
    void expansion_is_sorted_absolute_and_deduplicated(@TempDir Path module) throws Exception {
        Path b = write(module.resolve("api/b.yaml"));
        Path a = write(module.resolve("api/a.yaml"));
        Path nested = write(module.resolve("api/v2/c.yaml"));
        write(module.resolve("api/README.md"));

        assertThat(Inputs.expand(module, List.of("api/*.yaml", "api/a.yaml", "api/**/*.yaml")))
                .containsExactly(a, b, nested);
    }

    @Test
    void a_registry_directory_adds_every_file_after_the_module_s_own(@TempDir Path tmp) throws Exception {
        Path own = write(tmp.resolve("module/src/main/avro/a.avsc"));
        Path money = write(tmp.resolve("registry/money.avsc"));
        Path order = write(tmp.resolve("registry/orders-value.avsc"));

        assertThat(Inputs.withAll(List.of(own), tmp.resolve("registry"))).containsExactly(own, money, order);
    }

    /** A double-star segment names a file right under its base as well as one nested deeper. */
    @Test
    void a_double_star_segment_matches_zero_directories(@TempDir Path module) throws Exception {
        Path flat = write(module.resolve("src/main/resources/schema/shows.graphqls"));
        Path nested = write(module.resolve("src/main/resources/schema/v2/actors.graphqls"));
        write(module.resolve("src/main/resources/schema/README.md"));

        assertThat(Inputs.expand(module, List.of("src/main/resources/schema/**/*.graphqls")))
                .containsExactly(flat, nested);
        assertThat(Inputs.expand(module, List.of("**/*.graphqls"))).containsExactly(flat, nested);
    }

    /** What a build copied or fetched is no input, unless the pattern leads there. */
    @Test
    void a_glob_leaves_build_output_fetched_packages_and_dot_directories_out(@TempDir Path module) throws Exception {
        Path schema = write(module.resolve("schema/order.avsc"));
        Path copy = write(module.resolve("target/classes/schema/order.avsc"));
        write(module.resolve("node_modules/orders/order.avsc"));
        write(module.resolve(".cache/order.avsc"));

        assertThat(Inputs.expand(module, List.of("**/*.avsc"))).containsExactly(schema);
        assertThat(Inputs.expand(module, List.of("target/classes/**/*.avsc"))).containsExactly(copy);
    }

    @Test
    void a_missing_plain_path_matches_nothing(@TempDir Path module) throws Exception {
        assertThat(Inputs.expand(module, List.of("api/none.yaml", "proto/*.proto")))
                .isEmpty();
    }

    private static Path write(Path file) throws Exception {
        Files.createDirectories(file.getParent());
        return Files.writeString(file, "x").toAbsolutePath().normalize();
    }
}
