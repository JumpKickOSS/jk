// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/** A directory pointer is replaced by a move, so whoever reads through it finds the old target or the new. */
class DirLinksTest {

    @Test
    void a_pointer_is_made_replaced_and_takes_the_place_of_an_empty_directory(@TempDir Path dir) throws Exception {
        Path a = Files.createDirectories(dir.resolve("a"));
        Path b = Files.createDirectories(dir.resolve("b"));
        Path link = dir.resolve("jdks/temurin-25");

        DirLinks.replace(link, a);
        assertThat(link.toRealPath()).isEqualTo(a.toRealPath());
        DirLinks.replace(link, b);
        assertThat(link.toRealPath()).isEqualTo(b.toRealPath());
        Path empty = Files.createDirectories(dir.resolve("jdks/temurin-21"));
        DirLinks.replace(empty, a);
        assertThat(empty.toRealPath()).isEqualTo(a.toRealPath());

        Path full = Files.createDirectories(dir.resolve("jdks/mine"));
        Files.writeString(full.resolve("release"), "x");
        assertThatThrownBy(() -> DirLinks.replace(full, a)).isInstanceOf(IOException.class);
        assertThat(full.resolve("release")).exists();
        try (Stream<Path> left = Files.list(dir.resolve("jdks"))) {
            assertThat(left.map(p -> p.getFileName().toString()))
                    .containsExactlyInAnyOrder("temurin-25", "temurin-21", "mine");
        }
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_reader_never_finds_the_pointer_gone(@TempDir Path dir) throws Exception {
        Path a = Files.createDirectories(dir.resolve("a"));
        Path b = Files.createDirectories(dir.resolve("b"));
        Path link = dir.resolve("temurin-25");
        DirLinks.replace(link, a);
        AtomicBoolean done = new AtomicBoolean();
        AtomicInteger gone = new AtomicInteger();
        Thread reader = Thread.ofPlatform().start(() -> {
            while (!done.get()) if (!Files.isDirectory(link)) gone.incrementAndGet();
        });
        for (int i = 0; i < 3_000; i++) DirLinks.replace(link, i % 2 == 0 ? b : a);
        done.set(true);
        reader.join();
        assertThat(gone).hasValue(0);
    }
}
