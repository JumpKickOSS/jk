// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.util;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.LinkedHashMap;
import org.junit.jupiter.api.Test;

class MinimalTomlTest {

    @Test
    void wraps_a_plain_value_in_quotes() {
        assertThat(MinimalToml.quote("1.2.3")).isEqualTo("\"1.2.3\"");
    }

    @Test
    void escapes_backslash_and_double_quote() {
        // A Windows-style path and an embedded quote — the two chars the old two-replace quoters got.
        assertThat(MinimalToml.quote("C:\\Program Files\\jdk")).isEqualTo("\"C:\\\\Program Files\\\\jdk\"");
        assertThat(MinimalToml.quote("say \"hi\"")).isEqualTo("\"say \\\"hi\\\"\"");
    }

    @Test
    void escapes_newline_tab_and_carriage_return() {
        // The class of value the two-replace quoters silently emitted as invalid TOML.
        assertThat(MinimalToml.quote("a\nb\tc\rd")).isEqualTo("\"a\\nb\\tc\\rd\"");
    }

    @Test
    void escapes_other_control_chars_as_unicode() {
        String controls = "" + (char) 0x00 + (char) 0x07 + (char) 0x1f;
        assertThat(MinimalToml.quote(controls)).isEqualTo("\"\\u0000\\u0007\\u001f\"");
    }

    @Test
    void leaves_printable_unicode_untouched() {
        assertThat(MinimalToml.quote("café ☕")).isEqualTo("\"café ☕\"");
    }

    @Test
    void empty_string_is_two_quotes() {
        assertThat(MinimalToml.quote("")).isEqualTo("\"\"");
    }

    @Test
    void unquote_is_the_inverse_of_quote() {
        for (String value : new String[] {
            "C:\\Users\\dev\\jdk-25",
            "\\\\server\\share\\jdk",
            "he said \"hi\"",
            "tab\there\nand newline",
            "control:\u0001",
            "plain"
        }) {
            assertThat(MinimalToml.unquote(MinimalToml.quote(value))).isEqualTo(value);
        }
    }

    @Test
    void unquote_keeps_literal_strings_and_unquoted_scalars_verbatim() {
        assertThat(MinimalToml.unquote("'C:\\raw\\path'")).isEqualTo("C:\\raw\\path");
        assertThat(MinimalToml.unquote("bare # trailing comment")).isEqualTo("bare");
        assertThat(MinimalToml.unquote("\"unknown \\q escape\"")).isEqualTo("unknown \\q escape");
    }

    @Test
    void flat_records_round_trip_and_stop_at_the_first_table() {
        var values = new LinkedHashMap<String, String>();
        values.put("version", "0.17.0");
        values.put("path", "C:\\Users\\dev\\.jk");
        String text = MinimalToml.writeFlat(values) + "# note\n\n[later]\nversion = \"9\"\n";

        assertThat(MinimalToml.readFlat(text)).containsExactlyEntriesOf(values);
    }

    @Test
    void a_key_is_bare_only_in_the_bare_alphabet() {
        assertThat(MinimalToml.key("jk-core_2")).isEqualTo("jk-core_2");
        assertThat(MinimalToml.key("a.b")).isEqualTo("\"a.b\"");
        assertThat(MinimalToml.key("été")).isEqualTo("\"été\"");
        assertThat(MinimalToml.key("")).isEqualTo("\"\"");
    }
}
