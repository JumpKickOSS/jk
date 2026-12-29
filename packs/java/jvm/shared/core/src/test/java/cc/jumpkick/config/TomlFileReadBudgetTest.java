// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Settled;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A settled file is parsed once, however many keys and callers ask for it: a per-artifact path that
 * asks {@code ~/.jk/config.toml} one question costs a stat each time, not a parse.
 */
class TomlFileReadBudgetTest {

    /** Long enough after its writes that every file this test wrote reads as {@link Settled}. */
    private static final Duration SETTLED = Duration.ofSeconds(5);

    @AfterEach
    void realClock() {
        Settled.aheadForTests(null);
    }

    @BeforeEach
    void clear() {
        // The first manifest of a process loads the plugins' tables, which reads this repository's own manifest.
        JkBuildParser.parse("name = \"first\"\n[java]\ngroup = \"g\"\nversion = 25\n");
        TomlFile.clearCache();
    }

    @Test
    void one_file_asked_many_different_questions_is_read_once(@TempDir Path dir) throws IOException {
        Settled.aheadForTests(SETTLED);
        Path toml = aged(dir.resolve("config.toml"), """
                [engine]
                jobs = 4
                [cache]
                dir = "/tmp/c"
                [m2]
                local = "/tmp/m2"
                """);

        assertThat(TomlFile.read(toml).get("engine.jobs")).isEqualTo("4");
        assertThat(TomlFile.read(toml).get("cache.dir")).isEqualTo("/tmp/c");
        assertThat(TomlFile.read(toml).get("m2.local")).isEqualTo("/tmp/m2");
        for (int i = 0; i < 30; i++) {
            TomlFile.read(toml);
        }

        assertThat(TomlFile.asked()).isEqualTo(33);
        assertThat(TomlFile.parses())
                .as("33 scans of one settled file, across three different key sets, must cost one read")
                .isEqualTo(1);
    }

    @Test
    void an_edit_is_still_seen(@TempDir Path dir) throws IOException {
        Path toml = aged(dir.resolve("config.toml"), "[engine]\njobs = 4\n");
        assertThat(TomlFile.read(toml).get("engine.jobs")).isEqualTo("4");

        aged(toml, "[engine]\njobs = 16\n");

        assertThat(TomlFile.read(toml).get("engine.jobs")).isEqualTo("16");
    }

    @Test
    void a_freshly_written_file_is_not_served_from_the_memo(@TempDir Path dir) throws IOException {
        // Inside the settle window size+mtime cannot be trusted — a same-length edit in one coarse
        // tick is invisible — so the memo is bypassed and the file re-read.
        Path toml = dir.resolve("config.toml");
        Files.writeString(toml, "[engine]\njobs = 4\n");
        assertThat(TomlFile.read(toml).get("engine.jobs")).isEqualTo("4");

        Files.writeString(toml, "[engine]\njobs = 8\n"); // same length, likely same tick

        assertThat(TomlFile.read(toml).get("engine.jobs"))
                .as("an unsettled file must not be served from a size+mtime stamp")
                .isEqualTo("8");
    }

    @Test
    void an_absent_file_costs_no_read(@TempDir Path dir) {
        assertThat(TomlFile.read(dir.resolve("nope.toml")).hasKey("engine.jobs"))
                .isFalse();
        assertThat(TomlFile.parses()).isZero();
    }

    private static Path aged(Path file, String body) throws IOException {
        Files.writeString(file, body);
        Files.setLastModifiedTime(file, FileTime.from(Instant.now().minus(1, ChronoUnit.HOURS)));
        return file;
    }

    @Test
    void the_model_and_the_readers_of_single_keys_share_one_parse(@TempDir Path dir) throws IOException {
        Settled.aheadForTests(SETTLED);
        Path toml = aged(dir.resolve("jk.toml"), "name = \"m\"\n[java]\ngroup = \"g\"\nversion = 25\n");
        TomlFile.read(toml);
        JkBuildParser.parseLocal(toml);
        TomlFile.read(toml);
        assertThat(TomlFile.parses()).isEqualTo(1);
    }

    @Test
    void a_file_a_writer_forgets_is_parsed_again(@TempDir Path dir) throws IOException {
        Settled.aheadForTests(SETTLED);
        Path toml = aged(dir.resolve("config.toml"), "[engine]\njobs = 4\n");
        TomlFile.read(toml);
        TomlFile.forget(toml);
        TomlFile.read(toml);
        assertThat(TomlFile.parses()).isEqualTo(2);
    }
}
