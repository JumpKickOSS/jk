// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.surface;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

class DynamicSurfaceIoTest {

    @Test
    void older_and_newer_format_versions_still_read() {
        // v1: untagged members (unknown kind) — must keep reading. Newer-than-current versions
        // read leniently too: unknown kinds are skipped, the rest is preserved.
        String v1 = """
                {"version": 1, "entries": [
                  {"kind":"REFLECTIVE_MEMBER","name":"com.example.A","origin":"t","members":["run"]}
                ]}
                """;
        DynamicSurface old = DynamicSurfaceIo.fromJson(v1);
        assertThat(old.entries()).singleElement().satisfies(e -> assertThat(e.members())
                .containsExactly("run"));

        String v9 = """
                {"version": 9, "entries": [
                  {"kind":"REFLECTIVE_TYPE","name":"com.example.B","origin":"t"},
                  {"kind":"KIND_FROM_THE_FUTURE","name":"com.example.C","origin":"t"}
                ]}
                """;
        DynamicSurface future = DynamicSurfaceIo.fromJson(v9);
        assertThat(future.entries()).singleElement().satisfies(e -> assertThat(e.name())
                .isEqualTo("com.example.B"));
    }
}
