// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class UnzipTest {

    @TempDir
    Path tmp;

    @Test
    void what_is_kept_is_written_and_answered_in_order() throws Exception {
        Path zip = zip("b/", "b/two.proto", "a.class", "one.proto");
        Path dest = tmp.resolve("out");

        assertThat(Unzip.into(zip, dest, name -> name.endsWith(".proto")))
                .containsExactly(dest.resolve("b/two.proto"), dest.resolve("one.proto"));
        assertThat(dest.resolve("one.proto")).hasContent("one.proto");
        assertThat(dest.resolve("a.class")).doesNotExist();

        Unzip.into(zip, dest);
        assertThat(dest.resolve("a.class")).isRegularFile();
    }

    /** An entry that leaves the directory ends the unpacking: it is not passed over. */
    @Test
    void an_entry_that_escapes_is_refused() throws Exception {
        for (String name : new String[] {"../out.proto", "a/../../out.proto"}) {
            Path zip = zip("fine.proto", name);
            assertThatThrownBy(() -> Unzip.into(zip, tmp.resolve("dest"), n -> n.endsWith(".proto")))
                    .as(name)
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining("escapes")
                    .hasMessageContaining(name);
            assertThat(tmp.resolve("out.proto")).doesNotExist();
        }
    }

    /** What the caller does not keep is never placed, so where it points does not matter. */
    @Test
    void an_entry_that_is_not_kept_is_not_judged() throws Exception {
        assertThat(Unzip.into(zip("fine.proto", "../evil.txt"), tmp.resolve("dest"), n -> n.endsWith(".proto")))
                .hasSize(1);
    }

    /** A zip whose files each hold their own name. */
    private Path zip(String... names) throws IOException {
        Path zip = tmp.resolve("a.zip");
        try (OutputStream out = Files.newOutputStream(zip);
                ZipOutputStream zos = new ZipOutputStream(out)) {
            for (String name : names) {
                zos.putNextEntry(new ZipEntry(name));
                if (!name.endsWith("/")) zos.write(name.getBytes(StandardCharsets.UTF_8));
                zos.closeEntry();
            }
        }
        return zip;
    }
}
