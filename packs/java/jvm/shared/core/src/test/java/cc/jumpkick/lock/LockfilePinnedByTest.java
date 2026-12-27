// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Scope;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

/**
 * Round-trip the optional {@code pinned-by} field on {@link Lockfile.Artifact}.
 *
 * <p>{@code pinned-by} records the BOM coord ({@code group:artifact:version}) that constrained a
 * package to its locked version. It's optional — packages that resolved through normal at-least
 * propagation have a {@code null} {@code pinnedBy} and emit no {@code pinned-by} line.
 */
class LockfilePinnedByTest {

    /** {@code platformPins()} is the lock's memory of which BOM version it resolved. */
    @Test
    void platform_pins_are_read_off_the_managed_rows() {
        Lockfile lock = new Lockfile(List.of(
                artifact(
                        "org.springframework.boot:spring-boot",
                        "4.1.1",
                        "org.springframework.boot:spring-boot-dependencies:4.1.1"),
                artifact("org.slf4j:slf4j-api", "2.0.18", "org.springframework.boot:spring-boot-dependencies:4.1.1"),
                artifact("com.fasterxml.jackson.core:jackson-annotations", "2.21", "tools.jackson:jackson-bom:3.1.3"),
                artifact("com.example:widget", "1.0.0", null)));

        assertThat(lock.platformPins())
                .containsExactly(
                        Map.entry("org.springframework.boot:spring-boot-dependencies", "4.1.1"),
                        Map.entry("tools.jackson:jackson-bom", "3.1.3"));
    }

    /**
     * Two members a BOM of two versions pinned one artifact for each read their own out of the
     * section they share: what a plugin's {@code ${config.<key>}} tool coordinate is filled in with.
     */
    @Test
    void a_members_platform_pin_is_the_one_its_own_row_carries() {
        Lockfile root = new Lockfile(List.of(artifact("com.foo:widget:jar:", "1.0", "org.example:the-bom:1.0")));
        Lockfile lib = new Lockfile(List.of(artifact("com.foo:widget:jar:", "2.0", "org.example:the-bom:2.0")));

        Map<String, Lockfile> read = LockSection.members(LockSection.of(Map.of(".", root, "lib", lib)));

        assertThat(read).hasSize(2);
        assertThat(read.get("."))
                .isNotNull()
                .satisfies(l -> assertThat(l.platformPins()).isEqualTo(Map.of("org.example:the-bom", "1.0")));
        assertThat(read.get("lib"))
                .isNotNull()
                .satisfies(l -> assertThat(l.platformPins()).isEqualTo(Map.of("org.example:the-bom", "2.0")));
    }

    private static Lockfile.Artifact artifact(String name, String version, @Nullable String pinnedBy) {
        return new Lockfile.Artifact(
                name,
                version,
                "central+https://repo.maven.apache.org/maven2/",
                "sha256:" + "0".repeat(64),
                null,
                List.of(Scope.MAIN),
                List.of(),
                pinnedBy);
    }
}
