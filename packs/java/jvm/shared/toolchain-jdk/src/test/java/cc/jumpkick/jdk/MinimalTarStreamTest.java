// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The tar reader's header walk: every entry kind lands on the handler and nothing desynchronises the next header. */
class MinimalTarStreamTest {

    /** GNU tar writes a long link's {@code K} record, then the long name's {@code L}, then the entry. */
    @Test
    void a_long_link_and_a_long_name_are_both_the_next_entry_s() throws Exception {
        String name = "jdk/" + "n".repeat(120);
        String target = "../" + "t".repeat(130);
        byte[] long1 = entry('K', "././@LongLink", "", (target + "\0").getBytes(StandardCharsets.UTF_8));
        byte[] long2 = entry('L', "././@LongLink", "", (name + "\0").getBytes(StandardCharsets.UTF_8));
        byte[] link = entry('2', name.substring(0, 99), target.substring(0, 99), new byte[0]);

        assertThat(names(long1, long2, link, file("after", ""))).containsExactly(name + " -> " + target, "after");
        assertThat(names(long2, long1, link, file("after", ""))).containsExactly(name + " -> " + target, "after");
        byte[] pax = entry('x', "./PaxHeaders/l", "", record("path", name).getBytes(StandardCharsets.UTF_8));
        assertThat(names(long1, pax, link)).containsExactly(name + " -> " + target);
    }

    /** A PAX value may hold a newline: a record ends where its length says. */
    @Test
    void a_pax_record_is_read_by_its_length() throws Exception {
        String pax = record("comment", "one\n17 path=elsewhere") + record("path", "jdk/a b\u00e9");

        assertThat(names(entry('x', "./PaxHeaders/f", "", pax.getBytes(StandardCharsets.UTF_8)), file("short", "")))
                .containsExactly("jdk/a b\u00e9");
    }

    @Test
    void a_global_header_names_no_entry() throws Exception {
        String pax = record("path", "elsewhere") + record("linkpath", "elsewhere");

        assertThat(names(entry('g', "g", "", pax.getBytes(StandardCharsets.UTF_8)), file("mine", "")))
                .containsExactly("mine");
    }

    @Test
    void an_archive_cut_short_or_damaged_is_refused() throws Exception {
        byte[] whole = tar(file("jdk/release", "x".repeat(600)));
        for (int end : new int[] {0, 300, 512, 1000, 1536}) {
            byte[] cut = Arrays.copyOf(whole, end);
            assertThatThrownBy(() -> MinimalTar.stream(new ByteArrayInputStream(cut), (n, l, m, k, d, s) -> {}))
                    .as("cut at %d", end)
                    .isInstanceOf(IOException.class);
        }
        byte[] damaged = whole.clone();
        damaged[4] ^= 1;
        assertThatThrownBy(() -> MinimalTar.stream(new ByteArrayInputStream(damaged), (n, l, m, k, d, s) -> {}))
                .hasMessageContaining("checksum");
    }

    /** Each entry's name, and its link after an arrow. */
    private static List<String> names(byte[]... entries) throws IOException {
        List<String> seen = new ArrayList<>();
        MinimalTar.stream(
                new ByteArrayInputStream(tar(entries)),
                (name, link, mode, kind, data, size) -> seen.add(link.isEmpty() ? name : name + " -> " + link));
        return seen;
    }

    /** One PAX record, its length counting itself. */
    private static String record(String key, String value) {
        int body = (" " + key + "=" + value + "\n").getBytes(StandardCharsets.UTF_8).length;
        int length = body + 1;
        while (length != body + String.valueOf(length).length()) length++;
        return length + " " + key + "=" + value + "\n";
    }

    @Test
    void a_hard_link_entry_names_the_entry_it_links(@TempDir Path tmp) throws Exception {
        byte[] tar = tar(file("jdk/lib/libjli.so", "bytes"), hardLink("jdk/bin/libjli.so", "jdk/lib/libjli.so"));
        List<String> seen = new ArrayList<>();

        MinimalTar.stream(new ByteArrayInputStream(tar), (name, linkName, mode, kind, data, size) -> {
            seen.add(kind + " " + name + (linkName.isEmpty() ? "" : " -> " + linkName));
            assertThat(data == null).isEqualTo(kind != MinimalTar.Kind.FILE);
        });

        assertThat(seen).containsExactly("FILE jdk/lib/libjli.so", "HARD_LINK jdk/bin/libjli.so -> jdk/lib/libjli.so");
    }

    @Test
    void a_hard_link_extracts_with_the_bytes_of_its_target(@TempDir Path tmp) throws Exception {
        Path archive = Files.write(
                tmp.resolve("jdk.tar"),
                tar(
                        dir("jdk/"),
                        dir("jdk/lib/"),
                        dir("jdk/bin/"),
                        file("jdk/lib/libjli.so", "the launcher library"),
                        hardLink("jdk/bin/libjli.so", "jdk/lib/libjli.so")));
        Path dest = Files.createDirectories(tmp.resolve("dest"));

        ArchiveExtractor.extract(archive, dest, "tar");

        assertThat(dest.resolve("jdk/bin/libjli.so")).isRegularFile().hasContent("the launcher library");
    }

    @Test
    void a_pax_record_over_the_cap_does_not_desynchronise_the_next_header() throws Exception {
        // One record of a little over 1 MiB, then an ordinary file: the file must still be read whole.
        String filler = "x".repeat((1 << 20) + 100);
        String record = "comment=" + filler + "\n";
        String pax = (record.length() + 8) + " " + record;
        byte[] tar = tar(
                entry('x', "./PaxHeaders/hello", "", pax.getBytes(StandardCharsets.UTF_8)), file("hello.txt", "hello"));
        List<String> seen = new ArrayList<>();

        MinimalTar.stream(new ByteArrayInputStream(tar), (name, linkName, mode, kind, data, size) -> {
            seen.add(kind + " " + name + " "
                    + new String(Objects.requireNonNull(data).readAllBytes(), StandardCharsets.UTF_8));
        });

        assertThat(seen).containsExactly("FILE hello.txt hello");
    }

    @Test
    void a_gnu_long_name_keeps_its_spaces() throws Exception {
        byte[] tar = tar(
                entry('L', "././@LongLink", "", " lead/trail \0".getBytes(StandardCharsets.UTF_8)),
                file("short", "body"));
        List<String> seen = new ArrayList<>();

        MinimalTar.stream(new ByteArrayInputStream(tar), (name, linkName, mode, kind, data, size) -> seen.add(name));

        assertThat(seen).containsExactly(" lead/trail ");
    }

    @Test
    void a_negative_or_overflowing_size_is_refused() throws Exception {
        byte[] negativeBinary = file("neg", "");
        Arrays.fill(negativeBinary, 124, 136, (byte) 0xFF);
        byte[] negativeOctal = file("neg", "");
        put(negativeOctal, 124, 12, "-0000000001");
        // Base-256: 0x80 then eleven big-endian bytes; a one in the third byte is 2^64.
        byte[] overflowing = file("big", "");
        Arrays.fill(overflowing, 124, 136, (byte) 0);
        overflowing[124] = (byte) 0x80;
        overflowing[127] = 1;
        for (byte[] header : List.of(negativeBinary, negativeOctal, overflowing)) sum(header);

        for (byte[] header : List.of(negativeBinary, negativeOctal, overflowing)) {
            byte[] tar = tar(header);
            assertThatThrownBy(() -> MinimalTar.stream(new ByteArrayInputStream(tar), (n, l, m, k, d, s) -> {}))
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining("size");
        }
    }

    @Test
    void a_base_256_size_is_read_whole() throws Exception {
        byte[] body = "x".repeat(300).getBytes(StandardCharsets.UTF_8);
        byte[] entry = entry('0', "f", "", body);
        Arrays.fill(entry, 124, 136, (byte) 0);
        entry[124] = (byte) 0x80;
        entry[134] = 1; // 256
        entry[135] = 44; // + 44 = 300
        sum(entry);
        List<Long> sizes = new ArrayList<>();

        MinimalTar.stream(new ByteArrayInputStream(tar(entry)), (n, l, m, k, d, s) -> sizes.add(s));

        assertThat(sizes).containsExactly(300L);
    }

    // ---- a hand-rolled ustar writer ---------------------------------------

    private static byte[] file(String name, String body) {
        return entry('0', name, "", body.getBytes(StandardCharsets.UTF_8));
    }

    private static byte[] dir(String name) {
        return entry('5', name, "", new byte[0]);
    }

    private static byte[] hardLink(String name, String target) {
        return entry('1', name, target, new byte[0]);
    }

    private static byte[] entry(char type, String name, String linkName, byte[] data) {
        byte[] header = new byte[512];
        put(header, 0, 100, name);
        putOctal(header, 100, 8, type == '5' ? 0755 : 0644);
        putOctal(header, 108, 8, 0);
        putOctal(header, 116, 8, 0);
        putOctal(header, 124, 12, data.length);
        putOctal(header, 136, 12, 0);
        header[156] = (byte) type;
        put(header, 157, 100, linkName);
        put(header, 257, 6, "ustar ");
        header[263] = ' ';
        sum(header);
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        out.writeBytes(header);
        out.writeBytes(data);
        int pad = (512 - data.length % 512) % 512;
        out.writeBytes(new byte[pad]);
        return out.toByteArray();
    }

    /** Writes the checksum of the header {@code entry} starts with. */
    private static void sum(byte[] entry) {
        Arrays.fill(entry, 148, 156, (byte) ' ');
        int sum = 0;
        for (int i = 0; i < 512; i++) sum += entry[i] & 0xFF;
        putOctal(entry, 148, 8, sum);
    }

    private static byte[] tar(byte[]... entries) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        for (byte[] e : entries) out.write(e);
        out.write(new byte[1024]);
        return out.toByteArray();
    }

    private static void put(byte[] buf, int off, int len, String text) {
        byte[] b = text.getBytes(StandardCharsets.US_ASCII);
        System.arraycopy(b, 0, buf, off, Math.min(b.length, len - 1));
    }

    private static void putOctal(byte[] buf, int off, int len, long value) {
        put(buf, off, len, String.format("%0" + (len - 1) + "o", value));
    }
}
